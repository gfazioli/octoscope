// Package report renders a fetched dashboard snapshot to non-interactive
// output — a machine-readable JSON document (--json) and a human-readable
// text summary (--plain). It exists so the JSON wire format is a stable
// contract defined in exactly one place, decoupled from the internal
// github.Stats struct: Stats can be refactored freely without breaking a
// script that parses octoscope's output.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/gfazioli/octoscope/internal/github"
)

// SchemaVersion is the version of the --json output contract, surfaced as
// the top-level "schema_version" field. Bump it only on a *breaking*
// change to the document shape (a renamed / removed / retyped field);
// purely additive fields (new keys) do not require a bump, so consumers
// keying on schema_version keep working across additive releases.
const SchemaVersion = 1

// plainListCap bounds how many rows each list prints in --plain mode so a
// busy account doesn't flood a status-line or terminal. --json is
// uncapped (subject only to the server-side list caps already applied by
// the fetch).
const plainListCap = 15

// Report is the versioned, JSON-tagged snapshot emitted by --json. It is
// the public wire contract — see SchemaVersion. Every list field is
// always a (possibly empty) array, never null, so consumers can iterate
// unconditionally.
type Report struct {
	SchemaVersion    int           `json:"schema_version"`
	OctoscopeVersion string        `json:"octoscope_version"`
	GeneratedAt      time.Time     `json:"generated_at"`
	Authenticated    bool          `json:"authenticated"`
	IsViewer         bool          `json:"is_viewer"`
	PublicOnly       bool          `json:"public_only"`
	Profile          Profile       `json:"profile"`
	Social           Social        `json:"social"`
	Activity         Activity      `json:"activity"`
	Operational      Operational   `json:"operational"`
	Languages        []Language    `json:"languages"`
	Repositories     []Repo        `json:"repositories"`
	OpenPullRequests []PullRequest `json:"open_pull_requests"`
	OpenIssuesList   []Issue       `json:"open_issues_list"`
	ReviewRequests   []PullRequest `json:"review_requests"`
	Organizations    []Org         `json:"organizations"`
	Gists            []Gist        `json:"gists"`

	// ReviewRequestsUnavailable is present, and true, only when the
	// review-request search failed this run; see
	// github.Stats.ReviewRequestsUnavailable. Additive, so no
	// SchemaVersion bump.
	ReviewRequestsUnavailable bool `json:"review_requests_unavailable,omitempty"`

	// Sponsorship (#72). Additive, so no SchemaVersion bump.
	//
	// The totals are separate from the lists on purpose: both lists are
	// capped at github.SponsorsPageSize, so a script that compared
	// len(sponsors) against "how many sponsors do I have" would quietly be
	// wrong on a busy account. MonthlySponsorsIncomeCents is only ever
	// non-zero for the account the token belongs to — GitHub answers 0 for
	// anybody else, which is why it is omitted rather than printed as a
	// zero somebody could mistake for a measurement.
	Sponsors                   []Sponsor  `json:"sponsors"`
	SponsorsTotal              int        `json:"sponsors_total"`
	Sponsoring                 []Sponsor  `json:"sponsoring"`
	SponsoringTotal            int        `json:"sponsoring_total"`
	HasSponsorsListing         bool       `json:"has_sponsors_listing"`
	MonthlySponsorsIncomeCents int        `json:"monthly_sponsors_income_cents,omitempty"`
	WatchedRepos               []Repo     `json:"watched_repos"`
	WatchedSkipped             []string   `json:"watched_skipped"`
	RateLimit                  *RateLimit `json:"rate_limit,omitempty"`

	// OwnTraffic is what this run's own requests to api.github.com met
	// (#140), so a scheduled run can tell a clean answer from one that
	// needed retries to get there. Always present: every run makes
	// requests, and all zeros is a measurement, not an absence.
	//
	// Additive, so no SchemaVersion bump.
	OwnTraffic OwnTraffic `json:"own_traffic"`
	// ownTraffic is the same counts as the github package holds them, so
	// --plain says its line with TrafficCounts.Sentence rather than
	// rebuilding the counts from the wire DTO above.
	ownTraffic github.TrafficCounts

	// RecentActivity is the event feed the TUI's Activity tab shows,
	// present only when --activity asked for it (#125). Distinct from the
	// Activity field above, which holds year-scale counters: this is the
	// list of individual things that happened, newest first.
	//
	// A *pointer* to the slice, for the same reason Repo.CommitsLastYear
	// is a *int (#70): the feed costs an extra REST request that most
	// --json runs do not want, so "not fetched" and "fetched, nothing
	// there" have to stay distinguishable. A plain []Event with omitempty
	// would collapse both into an absent key. Absent means nobody asked;
	// present-and-empty means the account has no recent events.
	//
	// Additive, so no SchemaVersion bump.
	RecentActivity *[]Event `json:"recent_activity,omitempty"`

	// Inbox is the unread notification inbox the TUI's Inbox tab shows,
	// present only when --inbox asked for it (#185). A pointer for exactly
	// the reason RecentActivity is one: absent means nobody asked, and an
	// empty array means the inbox is empty — an answer, which must not read
	// as a missing feature.
	//
	// One page, newest first, capped at github.NotificationsPageSize: the
	// same page the tab loads. Under --public-only, threads from private
	// repositories are left out.
	//
	// Additive, so no SchemaVersion bump.
	Inbox *[]Notification `json:"inbox,omitempty"`
}

// Event is one row of the recent-activity feed. It mirrors github.Event
// verbatim rather than folding the fields into a rendered sentence: the
// TUI's phrasing is a presentation choice and would be a poor wire
// contract, while a consumer that wants "opened PR #12" can compose it
// from Type, Action and Number, and one that wants to filter on Type
// cannot recover it from prose.
//
// Action carries the review state ("approved", "changes_requested",
// "commented") for PullRequestReviewEvent and the payload action
// everywhere else — see github.Event, which documents why.
type Event struct {
	ID            string    `json:"id"`
	Type          string    `json:"type"`
	Repo          string    `json:"repo"`
	CreatedAt     time.Time `json:"created_at"`
	Public        bool      `json:"public"`
	Action        string    `json:"action"`
	Ref           string    `json:"ref"`
	RefType       string    `json:"ref_type"`
	Number        int       `json:"number"`
	IsPullRequest bool      `json:"is_pull_request"`
	Title         string    `json:"title"`
	URL           string    `json:"url"`
}

// Notification is one unread thread in the inbox, mirroring
// github.Notification. Reason and Type are GitHub's own words and open
// sets ("review_requested", "ci_activity"…; "PullRequest", "CheckSuite"…),
// so they pass through verbatim rather than being narrowed to an enum a
// new value would fall outside of. Unread is true for every row today —
// the fetch asks for unread threads only — and is carried anyway, so the
// day that changes no consumer has to infer it.
type Notification struct {
	ID        string    `json:"id"`
	Reason    string    `json:"reason"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Repo      string    `json:"repo"`
	URL       string    `json:"url"`
	Unread    bool      `json:"unread"`
	UpdatedAt time.Time `json:"updated_at"`
	Private   bool      `json:"private"`
}

// Gist is one gist. Label is what the TUI shows on the row — the
// description, or the first filename when there is none — so a script and
// the dashboard agree on what a gist is *called*; Description stays exactly
// as GitHub returned it, empty included, so a consumer can tell a titled
// gist from an untitled one.
//
// FilesCapped reports that the file list hit the fetch limit, because
// GitHub's Gist.files is a plain list with no totalCount: without this flag
// a consumer reading len(files) would take a truncated count for a complete
// one, which is the same trap the TUI answers with "20+".
type Gist struct {
	Name        string    `json:"name"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	URL         string    `json:"url"`
	Public      bool      `json:"public"`
	Fork        bool      `json:"fork"`
	Stars       int       `json:"stars"`
	Files       []string  `json:"files"`
	FilesCapped bool      `json:"files_capped"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Profile is the identity block: who the account belongs to.
type Profile struct {
	Login     string    `json:"login"`
	Name      string    `json:"name"`
	Bio       string    `json:"bio"`
	Company   string    `json:"company"`
	Location  string    `json:"location"`
	CreatedAt time.Time `json:"created_at"`
}

// Social holds the follower / star counters.
type Social struct {
	Followers           int `json:"followers"`
	Following           int `json:"following"`
	TotalStars          int `json:"total_stars"`
	TotalStarsWithForks int `json:"total_stars_with_forks"`
}

// Activity holds the lifetime + last-year contribution counters.
type Activity struct {
	PRsTotal                 int `json:"prs_total"`
	PRsMerged                int `json:"prs_merged"`
	IssuesAuthored           int `json:"issues_authored"`
	OpenPRsAuthored          int `json:"open_prs_authored"`
	CommitsLastYear          int `json:"commits_last_year"`
	ContributedReposLastYear int `json:"contributed_repos_last_year"`
}

// Operational holds the current-state counts across owned non-fork repos.
type Operational struct {
	PublicRepos   int `json:"public_repos"`
	ForksReceived int `json:"forks_received"`
	OpenIssues    int `json:"open_issues"`
	OpenPRs       int `json:"open_prs"`
}

// Language is one programming language with its share of the top-language
// byte total. Percent is rounded to one decimal and computed over the
// languages present in this list (matching the Overview bar).
type Language struct {
	Name    string  `json:"name"`
	Bytes   int     `json:"bytes"`
	Percent float64 `json:"percent"`
}

// Repo is one repository row (owned or watched).
type Repo struct {
	Name          string       `json:"name"`
	URL           string       `json:"url"`
	Language      string       `json:"language"`
	Stars         int          `json:"stars"`
	Forks         int          `json:"forks"`
	OpenIssues    int          `json:"open_issues"`
	OpenPRs       int          `json:"open_prs"`
	PushedAt      time.Time    `json:"pushed_at"`
	Private       bool         `json:"private"`
	CIState       string       `json:"ci_state,omitempty"`
	LatestRelease *ReleaseInfo `json:"latest_release,omitempty"`
	// CommitsLastYear is present only when the opt-in commit_counts
	// branch ran (#70): a pointer, so "0 commits" and "not fetched" stay
	// distinguishable in the JSON rather than both reading as 0.
	CommitsLastYear *int `json:"commits_last_year,omitempty"`
	// Archived says which rows Operational's open issue/PR totals leave
	// out. Additive, so no SchemaVersion bump.
	Archived bool `json:"archived"`
}

// ReleaseInfo is the most recent release on a repo. Nil when the repo has
// cut none.
type ReleaseInfo struct {
	Tag         string    `json:"tag"`
	PublishedAt time.Time `json:"published_at"`
}

// PullRequest is one open PR — either authored by the user
// (OpenPullRequests) or awaiting the user's review (ReviewRequests).
type PullRequest struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Repo      string    `json:"repo"`
	URL       string    `json:"url"`
	Draft     bool      `json:"draft"`
	Mergeable string    `json:"mergeable"`
	Author    string    `json:"author,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	Private   bool      `json:"private"`
}

// Issue is one open issue authored by the user.
type Issue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Repo      string    `json:"repo"`
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updated_at"`
	Private   bool      `json:"private"`
}

// Org is one organization the user belongs to.
type Org struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

// RateLimit is the GraphQL rate-limit envelope from the fetch.
type RateLimit struct {
	Cost      int       `json:"cost"`
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	ResetAt   time.Time `json:"reset_at"`
}

// OwnTraffic counts this run's requests by what they met. GitHubSide is
// the sum of the three that are GitHub failing a request it received:
// server_errors (a 5xx returned before the gateway's 10-second clock),
// resets (an HTTP/2 stream or connection dropped by GitHub) and throttled
// (a secondary rate limit). The other three are kept apart because each
// is at least as likely to be something else: gateway_timeouts (a 5xx at
// the clock, usually the query's own weight), rate_limited (the hourly
// budget, the account's own use) and no_answer (DNS, TCP, TLS or a
// deadline: the local side as much as GitHub's). Retried requests count
// once per attempt.
type OwnTraffic struct {
	Requests        int `json:"requests"`
	GitHubSide      int `json:"github_side"`
	ServerErrors    int `json:"server_errors"`
	Resets          int `json:"resets"`
	Throttled       int `json:"throttled"`
	GatewayTimeouts int `json:"gateway_timeouts"`
	RateLimited     int `json:"rate_limited"`
	NoAnswer        int `json:"no_answer"`
}

// AttachOwnTraffic records the run's request counts. Called last, after
// every fetch the run makes, so the counts cover all of them.
func AttachOwnTraffic(r *Report, t github.TrafficCounts) {
	r.ownTraffic = t
	r.OwnTraffic = OwnTraffic{
		Requests:        t.Requests,
		GitHubSide:      t.GitHubSide(),
		ServerErrors:    t.ServerErrors,
		Resets:          t.Resets,
		Throttled:       t.Throttled,
		GatewayTimeouts: t.GatewayTimeouts,
		RateLimited:     t.RateLimited,
		NoAnswer:        t.NoAnswer,
	}
}

// FromStats maps a fetched github.Stats into the versioned Report DTO.
// octoscopeVersion is the running binary's version, generatedAt stamps
// the snapshot, and publicOnly records whether the caller had already
// stripped private entries via Stats.Public() — it is metadata only, not
// a filter FromStats applies. Strings arrive already sanitized at the
// github extractor boundary, so no re-sanitization happens here.
func FromStats(s *github.Stats, octoscopeVersion string, generatedAt time.Time, publicOnly bool) Report {
	r := Report{
		SchemaVersion:    SchemaVersion,
		OctoscopeVersion: octoscopeVersion,
		GeneratedAt:      generatedAt,
		Authenticated:    s.Authenticated,
		IsViewer:         s.IsViewer,
		PublicOnly:       publicOnly,
		Profile: Profile{
			Login:     s.Login,
			Name:      s.Name,
			Bio:       s.Bio,
			Company:   s.Company,
			Location:  s.Location,
			CreatedAt: s.CreatedAt,
		},
		Social: Social{
			Followers:           s.Followers,
			Following:           s.Following,
			TotalStars:          s.TotalStars,
			TotalStarsWithForks: s.TotalStarsWithForks,
		},
		Activity: Activity{
			PRsTotal:                 s.PRsTotal,
			PRsMerged:                s.PRsMerged,
			IssuesAuthored:           s.IssuesAuthored,
			OpenPRsAuthored:          s.OpenPRsAuthored,
			CommitsLastYear:          s.CommitsLastYear,
			ContributedReposLastYear: s.ContributedReposLastYear,
		},
		Operational: Operational{
			PublicRepos:   s.PublicRepos,
			ForksReceived: s.ForksReceived,
			OpenIssues:    s.OpenIssues,
			OpenPRs:       s.OpenPRs,
		},
		Languages:        toLanguages(s.Languages),
		Repositories:     toRepos(s.Repositories, s.CommitsLastYearApplied),
		OpenPullRequests: toPRs(s.OpenPullRequests),
		OpenIssuesList:   toIssues(s.OpenIssuesList),
		ReviewRequests:   toPRs(s.ReviewRequests),
		Organizations:    toOrgs(s.Organizations),
		Gists:            toGists(s.Gists),

		ReviewRequestsUnavailable: s.ReviewRequestsUnavailable,

		Sponsors:                   toSponsors(s.Sponsors),
		SponsorsTotal:              s.SponsorsTotal,
		Sponsoring:                 toSponsors(s.Sponsoring),
		SponsoringTotal:            s.SponsoringTotal,
		HasSponsorsListing:         s.HasSponsorsListing,
		MonthlySponsorsIncomeCents: s.MonthlySponsorsIncomeCents,
		WatchedRepos:               toRepos(s.WatchedRepos, false),
		WatchedSkipped:             nonNilStrings(s.WatchedSkipped),
	}
	if s.RateLimit != nil {
		r.RateLimit = &RateLimit{
			Cost:      s.RateLimit.Cost,
			Limit:     s.RateLimit.Limit,
			Remaining: s.RateLimit.Remaining,
			ResetAt:   s.RateLimit.ResetAt,
		}
	}
	return r
}

// AttachEvents records the recent-activity feed on an already-built
// Report.
//
// Separate from FromStats because the events are not part of
// github.Stats and deliberately never will be: the endpoint is REST-only,
// needs a login the profile query resolves first, and asks callers for a
// 60s poll interval that the dashboard's 5s --refresh floor would blow
// through. Folding it into Stats to serve the report would impose that
// cost on every refresh of the TUI too (#125).
//
// Calling it is what marks the feed as requested — including with an
// empty slice, which records "we asked and the account had nothing"
// rather than "nobody asked". A caller that did not ask simply does not
// call it.
func AttachEvents(r *Report, in []github.Event) {
	out := make([]Event, 0, len(in))
	for _, e := range in {
		out = append(out, Event{
			ID:            e.ID,
			Type:          e.Type,
			Repo:          e.Repo,
			CreatedAt:     e.CreatedAt,
			Public:        e.IsPublic,
			Action:        e.Action,
			Ref:           e.Ref,
			RefType:       e.RefType,
			Number:        e.Number,
			IsPullRequest: e.IsPullRequest,
			Title:         e.Title,
			URL:           e.URL,
		})
	}
	r.RecentActivity = &out
}

// AttachInbox adds the unread notification inbox to an already-built
// Report. Like AttachEvents it lives outside FromStats because the inbox
// is not part of github.Stats — the TUI loads it on demand — and calling
// it is what marks the inbox as requested, an empty one included.
//
// It applies --public-only itself, reading r.PublicOnly. Everything else
// in the report was filtered by Stats.Public() before FromStats saw it,
// and that pass never reaches the inbox; a filter left to the caller is
// one a second caller forgets.
func AttachInbox(r *Report, in []github.Notification) {
	out := make([]Notification, 0, len(in))
	for _, n := range in {
		if r.PublicOnly && n.IsPrivate {
			continue
		}
		out = append(out, Notification{
			ID:        n.ID,
			Reason:    n.Reason,
			Type:      n.Type,
			Title:     n.Title,
			Repo:      n.Repo,
			URL:       n.URL,
			Unread:    n.Unread,
			UpdatedAt: n.UpdatedAt,
			Private:   n.IsPrivate,
		})
	}
	r.Inbox = &out
}

func toLanguages(in []github.Language) []Language {
	out := make([]Language, 0, len(in))
	var total int
	for _, l := range in {
		total += l.Bytes
	}
	for _, l := range in {
		var pct float64
		if total > 0 {
			pct = math.Round(float64(l.Bytes)/float64(total)*1000) / 10
		}
		out = append(out, Language{Name: l.Name, Bytes: l.Bytes, Percent: pct})
	}
	return out
}

func toRepos(in []github.Repo, commitsApplied bool) []Repo {
	out := make([]Repo, 0, len(in))
	for _, r := range in {
		repo := Repo{
			Name:       r.Name,
			URL:        r.URL,
			Language:   r.PrimaryLanguage,
			Stars:      r.Stars,
			Forks:      r.Forks,
			OpenIssues: r.OpenIssues,
			OpenPRs:    r.OpenPRs,
			PushedAt:   r.PushedAt,
			Private:    r.IsPrivate,
			Archived:   r.IsArchived,
			CIState:    r.CIState,
		}
		if r.LatestReleaseTag != "" {
			repo.LatestRelease = &ReleaseInfo{
				Tag:         r.LatestReleaseTag,
				PublishedAt: r.LatestReleasePublishedAt,
			}
		}
		if commitsApplied {
			n := r.CommitsLastYear
			repo.CommitsLastYear = &n
		}
		out = append(out, repo)
	}
	return out
}

func toPRs(in []github.PullRequest) []PullRequest {
	out := make([]PullRequest, 0, len(in))
	for _, p := range in {
		out = append(out, PullRequest{
			Number:    p.Number,
			Title:     p.Title,
			Repo:      p.Repo,
			URL:       p.URL,
			Draft:     p.IsDraft,
			Mergeable: p.Mergeable,
			Author:    p.AuthorLogin,
			UpdatedAt: p.UpdatedAt,
			Private:   p.IsPrivate,
		})
	}
	return out
}

func toIssues(in []github.Issue) []Issue {
	out := make([]Issue, 0, len(in))
	for _, i := range in {
		out = append(out, Issue{
			Number:    i.Number,
			Title:     i.Title,
			Repo:      i.Repo,
			URL:       i.URL,
			UpdatedAt: i.UpdatedAt,
			Private:   i.IsPrivate,
		})
	}
	return out
}

// toGists mirrors the TUI's display label so a script and the dashboard
// call the same gist by the same name, while keeping the raw description
// alongside it.
func toGists(in []github.Gist) []Gist {
	out := make([]Gist, 0, len(in))
	for _, g := range in {
		files := make([]string, 0, len(g.Files))
		for _, f := range g.Files {
			files = append(files, f.Name)
		}
		label := strings.TrimSpace(g.Description)
		if label == "" && len(files) > 0 {
			label = files[0]
		}
		if label == "" {
			label = g.Name
		}
		out = append(out, Gist{
			Name:        g.Name,
			Label:       label,
			Description: g.Description,
			URL:         g.URL,
			Public:      g.IsPublic,
			Fork:        g.IsFork,
			Stars:       g.Stars,
			Files:       files,
			FilesCapped: len(g.Files) >= github.GistFilesLimit,
			UpdatedAt:   g.UpdatedAt,
		})
	}
	return out
}

func toOrgs(in []github.Organization) []Org {
	out := make([]Org, 0, len(in))
	for _, o := range in {
		out = append(out, Org{Login: o.Login, Name: o.Name})
	}
	return out
}

// nonNilStrings guarantees a non-nil slice so the JSON field marshals as
// [] rather than null.
func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// RenderJSON writes the report as indented JSON followed by a newline.
// HTML escaping is disabled so URLs and titles read cleanly.
func RenderJSON(w io.Writer, r Report) error {
	// The contract has exactly two states for this field and a *[]Event
	// has three. AttachEvents never produces the third, but the type
	// admits it, and a DTO whose contract is held up by convention rather
	// than by construction is one refactor from emitting
	// "recent_activity": null — which means neither "nobody asked" nor
	// "asked, nothing there". r is a copy, so this normalises the document
	// without touching the caller's.
	if r.RecentActivity != nil && *r.RecentActivity == nil {
		empty := []Event{}
		r.RecentActivity = &empty
	}
	if r.Inbox != nil && *r.Inbox == nil {
		empty := []Notification{}
		r.Inbox = &empty
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}

// RenderPlain writes a human-readable, colourless summary: profile
// counters followed by the key lists. Unlike RenderJSON its exact layout
// is not a contract and may change between releases.
func RenderPlain(w io.Writer, r Report) error {
	var b strings.Builder

	name := r.Profile.Login
	if r.Profile.Name != "" {
		name = fmt.Sprintf("%s (%s)", r.Profile.Login, r.Profile.Name)
	}
	fmt.Fprintf(&b, "octoscope %s — %s\n", r.OctoscopeVersion, name)

	auth := "unauthenticated"
	if r.Authenticated {
		auth = "authenticated"
	}
	if r.PublicOnly {
		auth += " · public-only"
	}
	fmt.Fprintf(&b, "generated %s · %s\n\n", r.GeneratedAt.Format(time.RFC3339), auth)

	fmt.Fprintf(&b, "Social       followers %d · following %d · stars %d",
		r.Social.Followers, r.Social.Following, r.Social.TotalStars)
	if r.Social.TotalStarsWithForks != r.Social.TotalStars {
		fmt.Fprintf(&b, " (with forks %d)", r.Social.TotalStarsWithForks)
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "Activity     PRs %d (merged %d) · issues %d · open PRs %d · commits/yr %d\n",
		r.Activity.PRsTotal, r.Activity.PRsMerged, r.Activity.IssuesAuthored,
		r.Activity.OpenPRsAuthored, r.Activity.CommitsLastYear)
	fmt.Fprintf(&b, "Operational  repos %d · forks %d · open issues %d · open PRs %d\n",
		r.Operational.PublicRepos, r.Operational.ForksReceived,
		r.Operational.OpenIssues, r.Operational.OpenPRs)

	if len(r.Languages) > 0 {
		parts := make([]string, 0, len(r.Languages))
		for _, l := range r.Languages {
			parts = append(parts, fmt.Sprintf("%s %.1f%%", l.Name, l.Percent))
		}
		fmt.Fprintf(&b, "Languages    %s\n", strings.Join(parts, " · "))
	}

	writeRepoList(&b, "Repositories", r.Repositories)
	writePRList(&b, "Open pull requests", r.OpenPullRequests)
	writeIssueList(&b, "Open issues", r.OpenIssuesList)
	writePRList(&b, "Review requests", r.ReviewRequests)
	if r.ReviewRequestsUnavailable {
		b.WriteString("\nReview requests could not be loaded this run.\n")
	}
	writeGistList(&b, "Gists", r.Gists)
	writeSponsorList(&b, "Sponsors", r.Sponsors, r.SponsorsTotal)
	writeSponsorList(&b, "Sponsoring", r.Sponsoring, r.SponsoringTotal)
	writeEventList(&b, "Recent activity", r.RecentActivity)
	writeInboxList(&b, "Inbox", r.Inbox)
	writeRepoList(&b, "Watched", r.WatchedRepos)
	if len(r.WatchedSkipped) > 0 {
		fmt.Fprintf(&b, "\n%d watched %s skipped: %s\n",
			len(r.WatchedSkipped), plural(len(r.WatchedSkipped), "entry", "entries"),
			strings.Join(r.WatchedSkipped, ", "))
	}
	if line := ownTrafficLine(r); line != "" {
		b.WriteString("\n" + line + "\n")
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// ownTrafficLine is the --plain report's one line about the run's own
// requests, in the words the dashboard uses: nothing at all when GitHub
// failed none of them, and nothing under --public-only, which the TUI's
// line also stays out of.
func ownTrafficLine(r Report) string {
	s := r.ownTraffic.Sentence(github.ScopeRun, "")
	if r.PublicOnly || s == "" {
		return ""
	}
	return s + "."
}

func writeRepoList(b *strings.Builder, title string, repos []Repo) {
	if len(repos) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(repos))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, r := range capList(repos) {
		lang := r.Language
		if lang == "" {
			lang = "-"
		}
		fmt.Fprintf(tw, "  ★ %d\t⑂ %d\t%s\t%s\n", r.Stars, r.Forks, lang, r.Name)
	}
	tw.Flush()
	writeMore(b, len(repos))
}

// writeEventList renders the recent-activity feed. A nil pointer means
// --activity was not passed, and prints nothing at all — as opposed to an
// empty-but-present feed, which says so, because "you have no recent
// activity" is an answer and a silently missing section is not.
func writeEventList(b *strings.Builder, title string, events *[]Event) {
	if events == nil {
		return
	}
	list := *events
	if len(list) == 0 {
		fmt.Fprintf(b, "\n%s (0)\n  no recent events\n", title)
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(list))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, e := range capList(list) {
		subject := e.Title
		if subject == "" {
			subject = e.Ref
		}
		if e.Number > 0 {
			kind := "#"
			if e.IsPullRequest {
				kind = "PR #"
			}
			subject = strings.TrimSpace(fmt.Sprintf("%s%d %s", kind, e.Number, subject))
		}
		if subject == "" {
			subject = "-"
		}
		kind := e.Type
		if e.Action != "" {
			kind = e.Type + "/" + e.Action
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n",
			e.CreatedAt.Format("2006-01-02 15:04"), kind, e.Repo, subject)
	}
	tw.Flush()
	writeMore(b, len(list))
}

// writeInboxList renders the inbox under the same three states as the
// feed: nothing when --inbox was not passed, a line saying so when the
// inbox is empty, and the rows otherwise.
func writeInboxList(b *strings.Builder, title string, items *[]Notification) {
	if items == nil {
		return
	}
	list := *items
	if len(list) == 0 {
		fmt.Fprintf(b, "\n%s (0)\n  no unread notifications\n", title)
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(list))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, n := range capList(list) {
		subject := n.Title
		if subject == "" {
			subject = "-"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n",
			n.UpdatedAt.Format("2006-01-02 15:04"), n.Reason, n.Type, n.Repo, subject)
	}
	tw.Flush()
	writeMore(b, len(list))
}

func writeGistList(b *strings.Builder, title string, gists []Gist) {
	if len(gists) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(gists))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, g := range capList(gists) {
		vis := "public"
		if !g.Public {
			vis = "secret"
		}
		// "N+" when the file list hit the fetch cap, for the same reason
		// the TUI does it: Gist.files carries no total, so an exact count
		// there would be a guess.
		files := fmt.Sprintf("%d", len(g.Files))
		if g.FilesCapped {
			files += "+"
		}
		fmt.Fprintf(tw, "  %s\t%s files\t★ %d\t%s\n", vis, files, g.Stars, g.Label)
	}
	tw.Flush()
	writeMore(b, len(gists))
}

func writePRList(b *strings.Builder, title string, prs []PullRequest) {
	if len(prs) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(prs))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, p := range capList(prs) {
		meta := ""
		switch {
		case p.Draft:
			meta = "  [draft]"
		case p.Mergeable == "CONFLICTING":
			meta = "  [conflicts]"
		}
		if p.Author != "" {
			meta += "  by " + p.Author
		}
		fmt.Fprintf(tw, "  #%d\t%s\t%s%s\n", p.Number, p.Title, p.Repo, meta)
	}
	tw.Flush()
	writeMore(b, len(prs))
}

func writeIssueList(b *strings.Builder, title string, issues []Issue) {
	if len(issues) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(issues))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, i := range capList(issues) {
		fmt.Fprintf(tw, "  #%d\t%s\t%s\n", i.Number, i.Title, i.Repo)
	}
	tw.Flush()
	writeMore(b, len(issues))
}

// writeMore appends the "…and N more" line when a list was capped.
func writeMore(b *strings.Builder, total int) {
	if total > plainListCap {
		fmt.Fprintf(b, "  …and %d more\n", total-plainListCap)
	}
}

// capList returns at most plainListCap elements from in, so a busy
// account doesn't flood --plain output.
func capList[T any](in []T) []T {
	if len(in) > plainListCap {
		return in[:plainListCap]
	}
	return in
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Sponsor is one account on either side of a sponsorship.
//
// Thin because the query is: tier, start date, amount and public-versus-
// private all need the `read:user` scope octoscope does not ask for, so
// they are absent from the wire contract rather than present and empty.
type Sponsor struct {
	Login string `json:"login"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	IsOrg bool   `json:"is_org"`
}

func toSponsors(in []github.Sponsor) []Sponsor {
	out := make([]Sponsor, 0, len(in))
	for _, s := range in {
		out = append(out, Sponsor{
			Login: s.Login,
			Name:  s.Name,
			URL:   s.URL,
			IsOrg: s.IsOrg,
		})
	}
	return out
}

// writeSponsorList prints one side of the sponsorship. total is stated
// separately from the list because the list is capped — "showing 20 of
// 176" is the honest header, and a bare list of twenty is not.
func writeSponsorList(b *strings.Builder, title string, list []Sponsor, total int) {
	if total == 0 && len(list) == 0 {
		return
	}
	header := fmt.Sprintf("%d", total)
	if total > len(list) {
		header = fmt.Sprintf("showing %d of %d", len(list), total)
	}
	fmt.Fprintf(b, "\n%s (%s)\n", title, header)
	for _, s := range list {
		kind := "user"
		if s.IsOrg {
			kind = "org"
		}
		name := s.Name
		if name == "" {
			name = s.Login
		}
		fmt.Fprintf(b, "  %-24s %-5s %s\n", s.Login, kind, name)
	}
}
