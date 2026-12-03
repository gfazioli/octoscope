package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/gfazioli/octoscope/internal/config"
	"github.com/gfazioli/octoscope/internal/github"
	"github.com/gfazioli/octoscope/internal/notify"
	"github.com/gfazioli/octoscope/internal/update"
)

// Tab identifies one of the top-level views. Values map to the key
// bindings ("1".."7") by position.
//
// Gists landed at position 6 in v0.29.0 rather than at the end, which
// moved What's new from "6" to "7". That was the deliberate half of the
// choice: Gists is a *content* tab and belongs beside the others, while
// What's new is a meta tab whose meaningful stable position is last —
// keeping it there costs one digit of muscle memory and keeps the row
// readable. Nothing persists the active tab, so no stored value breaks.
type Tab int

const (
	TabOverview Tab = iota
	TabRepos
	TabPRs
	TabIssues
	TabActivity
	TabGists
	TabInbox
	TabWhatsNew
)

// tabCount is the number of tabs. Keep in sync with the Tab constants.
const tabCount = 8

// tabLabels is the visible name for each tab, indexed by Tab value.
var tabLabels = [tabCount]string{
	"Overview",
	"Repos",
	"PRs",
	"Issues",
	"Activity",
	"Gists",
	"Inbox",
	"What's new",
}

// Model is the top-level BubbleTea state. For the v0.1.0 MVP it's a
// single-screen dashboard; later phases add tabs / panels by nesting
// sub-models here rather than replacing this one.
type Model struct {
	client *github.Client
	stats  *github.Stats
	err    error

	// errReason classifies the last fetch failure (auth / network /
	// rate-limit / server / unknown) so the footer can render an
	// actionable line instead of a generic "errored". Set alongside
	// err; zero-valued (ReasonUnknown) when err is nil.
	errReason github.FetchErrorReason

	// lastRateLimit is the most recent GraphQL budget snapshot seen.
	// Carried separately from stats so a failed refresh doesn't blank
	// the footer's rate readout — and so rate-limit errors have a
	// resetAt to back off against even when the failing fetch
	// returned no body.
	lastRateLimit *github.RateLimit

	loading bool
	// lastFetch is when the stats on screen were fetched: the live
	// answer's time, or the snapshot's when they came from the cache. A
	// failed refresh leaves it alone, because the data on screen did not
	// get any newer.
	lastFetch time.Time

	// cacheDir is where the dashboard snapshot is read and written
	// (#65); empty means the cache is off. fromCache is true from a
	// cached first paint until the first live answer replaces it, and is
	// what the footer reads to say "cached".
	cacheDir  string
	fromCache bool

	width, height int

	interval time.Duration

	// refreshGen identifies the live auto-refresh tick. Every arming —
	// each fetch's answer, an interval change — increments it, so the
	// tick pending before is recognised as stale and dropped, leaving
	// exactly one live at any time. See armRefresh and tickMsg.
	refreshGen int

	// refetchPending is set when the settings panel changed something
	// that only a fresh fetch can show (the commit column, #70) while a
	// fetch was already in flight. The fetchMsg handler consumes it:
	// the in-flight fetch may have read the old flag, so its result is
	// replaced by one more fetch rather than trusted.
	refetchPending bool

	// compact toggles a denser card layout in the Overview tab:
	// smaller card width, abbreviated labels. Mutable via the
	// in-app settings panel (',' to open) — change applies on save
	// without restarting octoscope.
	compact bool

	// configPath is the file the in-app settings panel writes back
	// to on save. Empty when octoscope was launched with no usable
	// HOME / XDG_CONFIG_HOME — in that case the settings panel is
	// still usable but the changes don't persist past the session.
	configPath string

	// theme is the stored theme choice (e.g. "octoscope",
	// "stranger-things"). Mutable via the in-app settings panel. It is
	// what the config file holds, which is not always what is on
	// screen: a seasonal theme can stand in for the default one (see
	// themeNow in seasonal.go). paintTheme applies whichever it is.
	theme string

	// seasonal mirrors the config's seasonal_theme knob: let a seasonal
	// theme stand in for the default one while it is in season.
	// Editable in the settings panel and persisted.
	seasonal bool

	// themePinned records that this run's theme came from --theme. A
	// theme asked for by name is the one to draw, the default included,
	// so no seasonal theme replaces it. A fact about this run, not a
	// stored preference.
	themePinned bool

	// fromFlags names the settings this run still holds as the command
	// line set them. A flag is for the run: persistConfig leaves those
	// keys as the file has them. Changing one in the app (the settings
	// panel, the `p` toggle) is a choice, clears it here, and is saved.
	fromFlags FromFlags

	// paintedTheme and paintedAccent are the theme and accent override
	// the styles were last built from, so paintTheme rebuilds them only
	// when one changes.
	paintedTheme  string
	paintedAccent string

	// clock is the date the seasonal theme is judged against: the launch
	// instant, then the time of each one-second clock tick.
	clock time.Time

	// accentColor optionally overrides only the accent slot of the
	// active theme. Empty = no override. Persisted to config alongside
	// theme so launch-time and runtime sources stay in sync.
	accentColor string

	// showSponsor mirrors the config's show_sponsor knob so the settings
	// panel can edit and persist it (#61). It gates the launch-time
	// splash only — flipping it mid-run just changes the next start.
	showSponsor bool

	// noColor records that this run was forced to the monochrome
	// palette by the NO_COLOR env convention or the --no-color flag
	// (resolved in main.go). It's an environment directive for the
	// current session, NOT a stored preference: persistConfig leaves
	// the file's theme / accent_color keys untouched while it's set,
	// so the user's real theme survives unsetting NO_COLOR.
	noColor bool

	// pinned is the live list of "owner/name" pinned repositories
	// for the Repos tab (v0.13.0). Mutable via P on a row or via
	// the action menu; on every change we write back to config so
	// the next launch picks the same set up. The slice is treated
	// as ordered — first entry renders first in the pinned
	// section — to preserve the user's intent.
	pinned []string

	// pinnedIssues is the live list of "owner/name#N" pinned issues
	// for the Issues tab (v0.21.0). Same lifecycle as pinned: mutable
	// via P on a row or via the action menu, written back to config on
	// every change, and treated as ordered so config order is the
	// section order.
	pinnedIssues []string

	// settings holds the in-app settings form's transient state
	// (focused row, edit buffer, staged toggles). The panel is open
	// iff settings.IsOpen().
	settings SettingsModel

	// version string shown in the banner and footer. Set by the
	// caller — keeps the UI package ignorant of the main package's
	// build-time constant.
	version string

	// spinner rotates one frame every ~100ms while a fetch is in
	// flight, so the footer gives visible feedback that we're not
	// stuck. Owned by the model so subsequent Updates can tick it.
	spinner spinner.Model

	// mascotTicks counts the spinner ticks accepted while a fetch is in
	// flight; it is the clock both mascots run on (see mascotPoseNow):
	// the launch one during the first fetch, the mini one in the
	// dashboard's header during every refresh. Never reset: an
	// animation picks up where the previous fetch left it.
	mascotTicks int

	// pulseMap tracks when each card's value last changed, keyed by
	// the card's stable id. The view uses it to apply the accent
	// border for pulseDuration seconds after a change.
	pulseMap map[string]time.Time

	// activeTab is the currently visible tab (0 = Overview). Switched
	// via number keys "1".."7" or Tab/Shift+Tab.
	activeTab Tab

	// repos, prs, issues hold per-tab state (cursor / sort / search).
	// Sub-models keep tab-specific state from bloating this root
	// struct — each tab owns its own idioms (PRs has mergeable state,
	// Issues has no state column, Repos has language colours) and
	// Update dispatches to the sub-model of the active tab.
	repos  ReposModel
	prs    PRsModel
	issues IssuesModel
	gists  GistsModel

	// activitySub selects the Activity tab's half — heatmap or feed
	// (#71) — switched with ←/→ while that tab is active.
	activitySub ActivitySub

	// inbox is the GitHub notification tab's state (#74). Like the feed
	// it is NOT fed from Stats: the endpoint is REST-only, viewer-scoped,
	// and asks for a 60s poll interval, so it loads the first time the tab
	// is opened. See internal/ui/inbox.go.
	inbox InboxModel

	// feed is the events sub-view's state. Unlike every other list in
	// the app it is NOT fed from Stats: it loads on demand the first
	// time the sub-tab is opened, because the endpoint is REST-only,
	// needs a login the profile query has to resolve first, and asks
	// callers for a 60s poll interval that a 5s --refresh would blow
	// straight through. See internal/ui/feed.go.
	feed FeedModel

	// starModeDefault seeds RepoDetailModel.starMode on every
	// drill-in Open (config key default_star_history, #35). The
	// in-detail `v` cycle changes the open detail only; the next
	// Open starts from this default again.
	starModeDefault StarHistoryMode

	// overviewVP / activityVP scroll the static-content tabs
	// vertically when the terminal is shorter than the rendered body.
	// Repos / PRs / Issues already paginate their own row lists, so
	// they don't need a viewport. The viewports are kept on the model
	// so YOffset persists across re-renders; width/height/SetContent
	// are refreshed before each scroll keystroke (see scroll.go).
	overviewVP viewport.Model
	activityVP viewport.Model
	// whatsNewVP scrolls the What's new tab. It was the only long
	// static surface without one, and the omission was invisible until
	// an entry grew past the terminal: renderWhatsNewTab took a width
	// and no height, so it could neither clip nor scroll, and the body
	// pushed the banner, profile card and tab bar off the top with no
	// way to get them back. Shipped that way in 0.30.0.
	whatsNewVP viewport.Model

	// actionMenu is the modal action picker shown when the user
	// presses Ctrl+Enter on a list-tab row. While open it absorbs
	// every keystroke (except ctrl+c) — same dispatch idiom as the
	// settings panel. Closed by esc, or by selecting an action; the
	// chosen Action's Cmd is returned to the BubbleTea runtime so
	// the side-effect (open browser, copy URL, request detail view)
	// happens on the next tick.
	actionMenu ActionMenuModel

	// repoDetail is the drill-in view shown when the user picks
	// "View details" from a Repos action menu (or presses `d`
	// directly on a row). When IsOpen() the Repos tab body is
	// replaced by the detail's render — banner, profile, tab bar
	// and footer stay pinned. Esc closes and returns to the list
	// with cursor preserved.
	repoDetail RepoDetailModel

	// prDetail mirrors repoDetail for the PRs tab — same drill-in
	// pattern (sticky title + viewport-wrapped body, stale-fetch
	// protection by URL, esc back / r refetch / o open). Only one
	// of repoDetail / prDetail / issueDetail is ever open at a time
	// (opening a new one closes the previous via the action-menu
	// dispatch flow).
	prDetail PRDetailModel

	// issueDetail mirrors prDetail for the Issues tab. Simpler
	// shape (no checks, no diff size, no head/base) — see
	// internal/ui/issue_detail.go and AGENTS.md's drill-in
	// pattern note.
	issueDetail IssueDetailModel
	gistDetail  GistDetailModel

	// scan is the supply-chain integrity-scan drill-in opened from
	// the Repos action menu ("Security scan", `s`). Same drill-in
	// idiom and mutual-exclusion contract as repoDetail / prDetail /
	// issueDetail — only one of the four is ever open at a time. See
	// internal/ui/scan.go and docs/design/supply-chain-scan.md.
	scan ScanModel

	// help is the keyboard-shortcut overlay opened with `?`. Like the
	// other modals it absorbs keys while open (any key dismisses) and
	// renders at the top of the modal priority chain.
	help HelpModel

	// rateLimits is the per-resource API budget panel opened with `%`
	// (v0.18.0). The footer chip stays the ambient indicator; this is
	// the drill-down for "why is octoscope slow / 403-ing". Unlike
	// help it routes keys explicitly (r refetches) instead of
	// dismissing on any key.
	rateLimits RateLimitModel

	// sponsor is the splash inviting the user to sponsor octoscope
	// (v0.16.0). Opened at every startup when show_sponsor is on and
	// we're not in --public-only mode. While open it absorbs keys
	// (o open · c copy · any key dismiss), same modal idiom as the
	// settings panel / action menu. Dismissal is session-only — there's
	// no persisted "seen" flag, so it reappears next launch by design.
	sponsor SponsorModel

	// toastMsg is a transient one-line status shown in place of the
	// footer freshness for `toastDuration` after an event. Used today
	// for "URL copied" and the "View details — coming soon" stub;
	// any future inline notification can pipe through here too.
	toastMsg   string
	toastUntil time.Time

	// checkForUpdates gates the in-app update check (v0.19.0). When
	// false (config check_for_updates=false) Init fires neither the
	// startup check nor the hourly tick, and no notice ever renders.
	checkForUpdates bool

	// updateLatest is the latest octoscope release tag seen by the
	// update check (e.g. "v0.19.0"); updateAvailable is true when it's
	// strictly newer than the running version. updateChannel is how
	// this binary was installed, so the notice can suggest the right
	// upgrade command (octoscope never self-updates). See internal/update.
	updateLatest    string
	updateAvailable bool
	updateChannel   update.Channel

	// checkServiceStatus gates the GitHub service-status check (#119).
	// serviceStatus is the last useful answer, or nil — nil is also what
	// a failed fetch stores, because a stale "GitHub is down" becomes a
	// lie of its own once the incident is over. serviceStatusAt is when
	// it arrived, and it is what keeps this from polling. See
	// service_status.go.
	checkServiceStatus bool
	serviceStatus      *github.ServiceStatus
	serviceStatusAt    time.Time
	// serviceStatusAskedAt is when the answer on hand was asked for. Only
	// own traffic reads it (#140): see serviceStatusMsg.
	serviceStatusAskedAt time.Time

	// serviceStatusInFlight is the guard serviceStatusAt cannot be: that
	// clock records when an answer arrived, so it says nothing about a
	// request already on the wire. Pre-set by NewModel for the one-shot
	// Init issues, exactly as loading is. See requestServiceStatus.
	serviceStatusInFlight bool

	// ownTraffic reads what the session's own requests have met (#140).
	// The client's method in production; a field so a test can stand in
	// a recorder's answer without a network. See own_traffic.go.
	ownTraffic func(now time.Time) github.OwnTraffic
}

// toastDuration is how long a transient footer toast stays visible
// after a user-triggered event before reverting to the freshness
// label. Long enough to read, short enough not to outstay its
// welcome.
const toastDuration = 2 * time.Second

// diffIDs maps a Stats field to the card id used by the view. Only
// the integer fields that appear as cards are tracked; profile-text
// fields (bio, location, …) are outside this feature for now.
var diffIDs = []struct {
	id  string
	get func(*github.Stats) int
}{
	{"followers", func(s *github.Stats) int { return s.Followers }},
	{"following", func(s *github.Stats) int { return s.Following }},
	{"stars", func(s *github.Stats) int { return s.TotalStars }},
	{"prs_authored", func(s *github.Stats) int { return s.PRsTotal }},
	{"prs_merged", func(s *github.Stats) int { return s.PRsMerged }},
	{"issues_authored", func(s *github.Stats) int { return s.IssuesAuthored }},
	{"commits_year", func(s *github.Stats) int { return s.CommitsLastYear }},
	{"public_repos", func(s *github.Stats) int { return s.PublicRepos }},
	{"forks_received", func(s *github.Stats) int { return s.ForksReceived }},
	{"open_issues", func(s *github.Stats) int { return s.OpenIssues }},
	{"open_prs", func(s *github.Stats) int { return s.OpenPRs }},
	{"sponsors", func(s *github.Stats) int { return s.SponsorsTotal }},
	{"sponsoring", func(s *github.Stats) int { return s.SponsoringTotal }},
}

// changedCards returns the subset of card ids whose numeric value
// differs between old and new. Nil-safe on both sides — a first
// fetch (old == nil) returns nothing because nothing has "changed",
// it's establishing a baseline.
func changedCards(old, new *github.Stats) []string {
	if old == nil || new == nil {
		return nil
	}
	var out []string
	for _, d := range diffIDs {
		if d.get(old) != d.get(new) {
			out = append(out, d.id)
		}
	}
	return out
}

// notifyDeltas sends a system notification + beep summarising how
// Stars and/or Followers changed between old and new. No-op when
// neither of those two fields changed.
//
// Click-through routes by which signal fired: Followers deltas open
// the user's profile page, Stars deltas open their starred-repos tab
// (we don't know which specific repo got starred — that would need a
// per-repo diff over time). When both fire in the same refresh, the
// profile page is the safer landing.
func notifyDeltas(old, new *github.Stats) tea.Cmd {
	if old == nil || new == nil {
		return nil
	}
	var parts []string
	starsChanged := old.TotalStars != new.TotalStars
	followersChanged := old.Followers != new.Followers
	if starsChanged {
		parts = append(parts, formatDelta("star", new.TotalStars-old.TotalStars))
	}
	if followersChanged {
		parts = append(parts, formatDelta("follower", new.Followers-old.Followers))
	}
	if len(parts) == 0 {
		return nil
	}
	msg := strings.Join(parts, " · ")
	who := new.Login
	if new.Name != "" {
		who = new.Name
	}

	clickURL := ""
	// subtitle is the semantic category — "Stars" / "Followers"
	// / "Stars & Followers" when both moved at once. Gives the
	// macOS Notification Center a second line that keeps the
	// per-entry timestamp visible even when terminal-notifier
	// notifications group (see notify.Send doc for the
	// rationale). When only one bucket moved it doubles as the
	// natural click-target hint.
	subtitle := ""
	if new.Login != "" {
		switch {
		case followersChanged && starsChanged:
			subtitle = "Stars & Followers"
			clickURL = "https://github.com/" + new.Login
		case followersChanged:
			subtitle = "Followers"
			clickURL = "https://github.com/" + new.Login
		case starsChanged:
			subtitle = "Stars"
			clickURL = "https://github.com/" + new.Login + "?tab=stars"
		}
	}

	return func() tea.Msg {
		_ = notify.Send("octoscope — "+who, subtitle, msg, clickURL)
		_ = notify.Beep()
		return nil
	}
}

// formatDelta returns a human-readable "+2 stars" / "-1 follower"
// fragment. Singular/plural picked from the magnitude.
func formatDelta(noun string, delta int) string {
	if delta == 0 {
		return ""
	}
	abs := delta
	sign := "+"
	if delta < 0 {
		abs = -delta
		sign = "-"
	}
	if abs != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%s%d %s", sign, abs, noun)
}

// FromFlags names the settings a run took from the command line rather
// than from the config file. A flag is for the run it is given to, so
// these are what the model must not write back as stored preferences.
type FromFlags struct {
	Interval    bool // --refresh
	Compact     bool // --compact
	PublicOnly  bool // --public-only
	Theme       bool // --theme
	ShowSponsor bool // --no-sponsor
}

// Options carries the user-configurable knobs that shape a Model.
// Wired from main.go after merging the config file with CLI flags;
// the ui package itself stays oblivious to where the values came from.
type Options struct {
	// Interval is the auto-refresh period. Anything <= 0 is treated
	// as "use the package default" (60s) so callers can pass a zero
	// Options{} during tests.
	Interval time.Duration

	// Compact enables the dense card layout in the Overview tab.
	Compact bool

	// ConfigPath is the file the in-app settings panel writes back
	// to. Empty path = panel is still functional but changes won't
	// persist beyond the current session.
	ConfigPath string

	// Theme picks one of the built-in palettes (octoscope by default).
	// main.go has already validated the name against ui.IsValidTheme
	// before reaching here, so an unknown value is a programmer error.
	Theme string

	// AccentColor optionally overrides the active theme's Accent slot
	// only. Empty = no override.
	AccentColor string

	// SeasonalTheme mirrors config seasonal_theme: while a seasonal
	// theme is in season it stands in for the default theme, and only
	// for that one. Nothing about it is written back as the theme.
	SeasonalTheme bool

	// FromFlags names the settings above that came from the command
	// line rather than the config file. None of them is written back to
	// the file unless it is changed in the app during the run; and a
	// theme asked for by name (FromFlags.Theme) is drawn as asked, so the
	// seasonal theme stays out of this run.
	FromFlags FromFlags

	// Now is the launch instant the seasonal theme is judged against,
	// until the first clock tick brings a later one. The zero value
	// means time.Now(); tests pin it.
	Now time.Time

	// NoColor records that main.go forced the monochrome palette for
	// this run via the NO_COLOR env convention or the --no-color flag.
	// main.go has already set Theme to "monochrome" and cleared
	// AccentColor; this flag only tells the Model to keep the file's
	// theme / accent_color keys untouched on persist (the directive is
	// environmental, not a stored preference).
	NoColor bool

	// DefaultSort / DefaultWorkFilter / DefaultStarHistory seed the
	// initial view state (config keys default_sort /
	// default_work_filter / default_star_history, #35): the list
	// tabs' sort cycles, the Repos work filter, and the star-history
	// sparkline mode. Already validated by main.go against the
	// ui.IsValid*Key helpers; empty strings keep the built-in
	// defaults.
	DefaultSort        string
	DefaultWorkFilter  string
	DefaultStarHistory string

	// CommitCounts mirrors config commit_counts (#70): the Repos tab's
	// sort cycle offers "commits" only when set. The column itself
	// appears per refresh, when Stats.CommitsLastYearApplied says the
	// opt-in branch actually delivered.
	CommitCounts bool

	// PinnedRepos is the persisted list of "owner/name" identifiers
	// that the Repos tab renders in a sticky section at the top.
	// Already sanitised (see config.SanitizeRepoList) by the
	// caller — NewModel trusts the slice as-is.
	PinnedRepos []string

	// PinnedIssues is the persisted list of "owner/name#N" identifiers
	// that the Issues tab renders in a sticky section at the top.
	// Already sanitised (see config.SanitizeIssueList) by the
	// caller — NewModel trusts the slice as-is.
	PinnedIssues []string

	// ShowSponsor gates the sponsor splash (v0.16.0). When true (and
	// not in public-only mode) the splash opens on every launch. False
	// opts out — set via config show_sponsor or the --no-sponsor flag,
	// already resolved by main.go before reaching here.
	ShowSponsor bool

	// CheckForUpdates gates the v0.19.0 in-app update check (config
	// check_for_updates). When true, NewModel records the install
	// channel and Init starts the check + hourly poll.
	CheckForUpdates bool

	// CheckServiceStatus gates the GitHub service-status check (#119,
	// config check_service_status). It is the opt-out for anyone who
	// wants octoscope talking to exactly one host: this is the only
	// feature that contacts anything other than api.github.com.
	CheckServiceStatus bool

	// DashboardCacheDir is where the dashboard snapshot is read from at
	// launch and written to after every successful fetch (#65, config
	// dashboard_cache). Empty turns the cache off: main.go leaves it
	// empty when the config does, and tests leave it empty so they never
	// touch the user's cache directory.
	DashboardCacheDir string
}

// NewModel returns a Model ready for tea.NewProgram. The first fetch
// is kicked off as an Init command so the UI renders a loading state
// immediately rather than waiting for the network.
func NewModel(client *github.Client, version string, opts Options) Model {
	interval := config.NormalizeInterval(opts.Interval)
	themeName := opts.Theme
	if themeName == "" {
		themeName = defaultTheme
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	// The spinner's Foreground is set by paintTheme below, with the
	// rest of the palette, and again on every later theme switch.
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	// Sponsor splash: open on every launch unless the user opted out
	// (show_sponsor=false / --no-sponsor) or we're in --public-only
	// mode (so screenshots / screencasts stay clean).
	var sponsor SponsorModel
	if opts.ShowSponsor && !client.PublicOnly() {
		sponsor = sponsor.Open(sponsorURL)
	}

	// Detect the install channel once at startup (cheap, but only
	// meaningful when the update check is on) so the update notice can
	// suggest the right upgrade command without re-probing each render.
	var updateChannel update.Channel
	if opts.CheckForUpdates {
		updateChannel = update.DetectChannel()
	}

	m := Model{
		client:       client,
		ownTraffic:   client.OwnTraffic,
		loading:      true,
		interval:     interval,
		compact:      opts.Compact,
		configPath:   opts.ConfigPath,
		theme:        themeName,
		accentColor:  opts.AccentColor,
		seasonal:     opts.SeasonalTheme,
		themePinned:  opts.FromFlags.Theme,
		fromFlags:    opts.FromFlags,
		clock:        now,
		showSponsor:  opts.ShowSponsor,
		noColor:      opts.NoColor,
		pinned:       append([]string(nil), opts.PinnedRepos...),
		pinnedIssues: append([]string(nil), opts.PinnedIssues...),
		// Per-tab view state seeded from the default_* config keys
		// (#35). A missing/empty key hits the maps' zero values —
		// i.e. each tab's built-in default; main.go already rejected
		// invalid non-empty values.
		repos:           ReposModel{sort: reposSortKeys[opts.DefaultSort], work: workFilterKeys[opts.DefaultWorkFilter], commitCounts: opts.CommitCounts},
		prs:             PRsModel{sort: listSortKeys[opts.DefaultSort].prs},
		issues:          IssuesModel{sort: listSortKeys[opts.DefaultSort].issues},
		starModeDefault: starHistoryKeys[opts.DefaultStarHistory],
		version:         version,
		spinner:         sp,
		pulseMap:        make(map[string]time.Time),
		overviewVP:      viewport.New(0, 0),
		activityVP:      viewport.New(0, 0),
		whatsNewVP:      viewport.New(0, 0),
		sponsor:         sponsor,
		checkForUpdates: opts.CheckForUpdates,

		checkServiceStatus: opts.CheckServiceStatus,
		// Init issues the status one-shot, so the model starts with it
		// already in flight — the same reason loading starts true.
		serviceStatusInFlight: opts.CheckServiceStatus && !client.PublicOnly(),
		updateChannel:         updateChannel,
		cacheDir:              opts.DashboardCacheDir,
	}
	// Apply the theme before anything is drawn: the stored choice, or
	// the seasonal theme standing in for the default one.
	m.paintTheme()
	// The first screen comes from the last snapshot when there is a
	// usable one (#65). loading stays true: Init's fetch is still the
	// first thing that happens, and its answer replaces this.
	m.paintFromCache(time.Now())
	return m
}

// Init starts the first fetch, starts the 1-second clock that keeps
// the footer freshness label live, and kicks off the spinner
// animation — we're in the loading state on first paint so the
// spinner is already visible.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		// No tick yet: the first fetch's answer arms the automatic
		// refresh, like every answer after it (armRefresh), so the
		// first automatic refresh counts from the data on screen.
		fetchCmd(m.client),
		clockTickCmd(),
		m.spinner.Tick,
	}
	// Update check (v0.19.0): an immediate cache-aware check plus the
	// hourly poll. Gated on the config knob AND --public-only — a
	// public-only / screenshot session does no release polling and
	// writes no cache, so tape runs stay hermetic (the notice is also
	// hidden in the render path; this stops the work at the source).
	// Independent of the dashboard refresh chain.
	if m.checkForUpdates && !m.client.PublicOnly() {
		cmds = append(cmds, updateCheckCmd(m.client), updateTickCmd())
	}
	// GitHub's own status (#119). One shot at startup and never on a
	// timer — the other trigger points are a manual refresh and a failed
	// fetch, which is when the answer actually changes a decision.
	// Issued directly rather than through requestServiceStatus, whose
	// in-flight flag NewModel has already set for this very command.
	if m.wantsServiceStatus() {
		cmds = append(cmds, serviceStatusCmd())
	}
	return tea.Batch(cmds...)
}

// Update routes keyboard, resize, and network messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		// Re-sync the scroll viewports so the footer's "↑/↓ scroll"
		// hint and the viewport's overflow detection track the new
		// dimensions on the very next paint, not after the next
		// keystroke. No-op when stats haven't arrived yet.
		syncOverviewViewport(&m)
		syncActivityViewport(&m)
		syncWhatsNewViewport(&m)
		// Same reason for the gist drill-in: its viewport is sized in
		// Update, and View works on a copy, so without this a resized
		// terminal renders the file at the old dimensions until the next
		// scroll key.
		if m.gistDetail.IsOpen() {
			m.gistDetail = m.gistDetail.SyncSize(computeAvailable(m.width), computeTabHeight(m)-4)
		}
		return m, nil

	case tea.KeyMsg:
		// Sponsor splash has the highest priority: while open it absorbs
		// every key except ctrl+c. `o` opens the GitHub Sponsors page,
		// `b` opens the one-off "buy me a coffee" link, `c` copies the
		// Sponsors URL, and ANY other key dismisses. Dismissal is
		// session-only (no persisted flag) — by design the splash
		// reappears on the next launch unless the user opted out.
		if msg.String() != "ctrl+c" && m.sponsor.IsOpen() {
			var cmd tea.Cmd
			switch msg.String() {
			case "o":
				cmd = openURLCmd(m.sponsor.url)
			case "b":
				cmd = openURLCmd(coffeeURL)
			case "c":
				cmd = copyURLCmd(m.sponsor.url)
			}
			m.sponsor = m.sponsor.Close()
			return m, cmd
		}

		// Help overlay is the next-highest surface: while open, any key
		// except ctrl+c dismisses it. Read-only, so there's nothing to
		// apply — just close.
		if msg.String() != "ctrl+c" && m.help.IsOpen() {
			m.help = m.help.Close()
			return m, nil
		}

		// Rate-limit panel routes keys explicitly while open (esc
		// close, r refetch, q quit) — it can't be any-key-dismiss like
		// help because `r` must reach the panel, not fall through to
		// the dashboard refresh.
		if msg.String() != "ctrl+c" && m.rateLimits.IsOpen() {
			var cmd tea.Cmd
			m.rateLimits, cmd = m.rateLimits.Update(msg, m.client)
			return m, cmd
		}

		// A fetch failed with nothing to keep on screen: View draws the
		// error screen, and of everything that takes the keyboard only
		// the three overlays above are drawn over it. The rest — the
		// settings panel, the action menu, the drill-ins, the scan, a
		// filter box — draws on the dashboard, so here it is invisible:
		// left open when a rejected token took the dashboard down, it
		// used to take the `r` and the `q` the screen advertises, and
		// `,` or `/` pressed here opened one more (#239). So this screen
		// takes exactly the keys it shows, plus the two that open
		// something it can show; whatever was open underneath waits,
		// untouched, for the dashboard to come back. The same holds
		// while the retry runs and the launch screen stands in.
		if m.failedWithoutDashboard() && msg.String() != "ctrl+c" {
			switch msg.String() {
			case "r":
				return m.refreshNow()
			case "q":
				return m, tea.Quit
			case "?":
				m.help = m.help.Open()
			case "%":
				m.rateLimits = m.rateLimits.Open()
				return m, fetchRateLimitsCmd(m.client)
			}
			return m, nil
		}

		// Before the first dashboard it is the launch screen that View
		// draws, and the one key it shows is `q quit`. The same holds
		// for what it cannot draw: `,` opened the settings panel behind
		// it and `/`, on a list tab, a filter box, which took that q and
		// whatever came after, and `p` switched public-only and wrote
		// the config with nothing on screen to say so (#261). So until
		// there is a dashboard this screen takes its key, the two
		// overlays it can draw, and a tab chosen ahead, which is where
		// the dashboard opens; nothing else. A filter typed ahead of the
		// first dashboard is no longer kept: it cannot be, with q
		// quitting. The condition is View's own for the launch screen.
		if m.loading && m.stats == nil && msg.String() != "ctrl+c" {
			switch msg.String() {
			case "q":
				return m, tea.Quit
			case "?":
				m.help = m.help.Open()
				return m, nil
			case "%":
				m.rateLimits = m.rateLimits.Open()
				return m, fetchRateLimitsCmd(m.client)
			case "tab", "shift+tab", "1", "2", "3", "4", "5", "6", "7", "8":
				// On to the tab keys below.
			default:
				return m, nil
			}
		}

		// Settings modal absorbs every key while open, except ctrl+c
		// which always quits. We route here BEFORE the search-box
		// branch so the modal can sit on top of any tab.
		if msg.String() != "ctrl+c" && m.settings.IsOpen() {
			var action settingsAction
			m.settings, action = m.settings.Update(msg)
			switch action {
			case actionCancel:
				m.settings = m.settings.Close()
			case actionSaveAndExit:
				cmd := m.applySettingsAndClose()
				return m, cmd
			}
			return m, nil
		}

		// Action menu has the same priority as the settings modal:
		// while open, it absorbs every key except ctrl+c. Routed
		// before the per-tab dispatch so the menu can be opened from
		// any list tab and stay focused until dismissed.
		if msg.String() != "ctrl+c" && m.actionMenu.IsOpen() {
			newMenu, cmd := m.actionMenu.Update(msg)
			m.actionMenu = newMenu
			return m, cmd
		}

		// Repo-detail drill-in absorbs keystrokes when open: esc
		// dismisses, r refetches, o opens the underlying URL in the
		// browser, everything else falls through to its internal
		// viewport for body scrolling (↑/↓/pgup/pgdn/space/u/d).
		// Width / height are the same budget View uses so the
		// viewport's maxYOffset stays correct across resizes.
		if msg.String() != "ctrl+c" && m.repoDetail.IsOpen() {
			width := computeAvailable(m.width)
			height := computeTabHeight(m)
			newDetail, cmd := m.repoDetail.Update(msg, m.client, width, height)
			m.repoDetail = newDetail
			return m, cmd
		}

		// PR-detail drill-in — same dispatch shape as repoDetail.
		if msg.String() != "ctrl+c" && m.prDetail.IsOpen() {
			width := computeAvailable(m.width)
			height := computeTabHeight(m)
			newDetail, cmd := m.prDetail.Update(msg, m.client, width, height)
			m.prDetail = newDetail
			return m, cmd
		}

		// Placed before the Issue drill-in so this order matches
		// View()'s modal switch exactly. They diverged once: View
		// painted the gist while Update fed the issue, so keys went
		// to a view nobody could see.
		// Gists drill-in — same dispatch shape. Its Update reports
		// whether it consumed the key so a close can fall through in one
		// pass rather than swallowing the keystroke that closed it.
		if msg.String() != "ctrl+c" && m.gistDetail.IsOpen() {
			width := computeAvailable(m.width)
			height := computeTabHeight(m)
			newDetail, cmd, consumed := m.gistDetail.Update(msg, m.client, width, height-4)
			m.gistDetail = newDetail
			if consumed {
				return m, cmd
			}
		}

		// Issue-detail drill-in — same dispatch shape.
		if msg.String() != "ctrl+c" && m.issueDetail.IsOpen() {
			width := computeAvailable(m.width)
			height := computeTabHeight(m)
			newDetail, cmd := m.issueDetail.Update(msg, m.client, width, height)
			m.issueDetail = newDetail
			return m, cmd
		}

		// Integrity-scan drill-in — same dispatch shape as the detail
		// views. Routed before the per-tab dispatch so its keys
		// (esc / r / o / y / scroll) win while open.
		if msg.String() != "ctrl+c" && m.scan.IsOpen() {
			width := computeAvailable(m.width)
			height := computeTabHeight(m)
			newScan, cmd := m.scan.Update(msg, m.client, width, height)
			m.scan = newScan
			return m, cmd
		}

		// When a sub-model is capturing text input (e.g. a search
		// box), give it the keystroke first so "q", "1"–"5", "tab"
		// etc. become literal characters instead of triggering the
		// global hotkeys. ctrl+c still quits regardless.
		//
		// IMPORTANT: pass effectiveStats() (not m.stats) so the
		// sub-model sees exactly the rows the render path showed.
		// In public-only mode m.stats includes private items that
		// are filtered out at render time; if we passed m.stats
		// here, the sub-model's row[cursor] would be different
		// from the row the user is looking at, and Enter would
		// open a drill-in for the wrong PR/issue/repo. See the
		// matching note in the default-branch dispatch below.
		eff := m.effectiveStats()
		if msg.String() != "ctrl+c" {
			switch {
			case m.activeTab == TabRepos && m.repos.IsInputMode():
				var cmd tea.Cmd
				m.repos, cmd = m.repos.Update(msg, eff, m.pinned)
				return m, cmd
			case m.activeTab == TabPRs && m.prs.IsInputMode():
				var cmd tea.Cmd
				m.prs, cmd = m.prs.Update(msg, eff)
				return m, cmd
			case m.activeTab == TabGists && m.gists.IsInputMode():
				var cmd tea.Cmd
				m.gists, cmd = m.gists.Update(msg, eff)
				return m, cmd
			case m.activeTab == TabIssues && m.issues.IsInputMode():
				var cmd tea.Cmd
				m.issues, cmd = m.issues.Update(msg, eff, m.pinnedIssues)
				return m, cmd
			case m.activeTab == TabActivity && m.activitySub == ActivitySubFeed && m.feed.IsInputMode():
				var cmd tea.Cmd
				m.feed, cmd = m.feed.Update(msg, m.client.PublicOnly())
				return m, cmd
			case m.activeTab == TabInbox && m.inbox.IsInputMode():
				var cmd tea.Cmd
				m.inbox, cmd = m.inbox.Update(msg, m.client.PublicOnly())
				return m, cmd
			}
		}

		// Open action menu on a list-tab row. Handled here (before
		// the global key switch) and ONLY for Repos / PRs / Issues /
		// Gists / Inbox, so on Overview / Activity the same key falls through
		// to the default branch and pages down — through the viewport
		// on Overview and the Activity heatmap, and through the feed's
		// own cursor on the Activity feed. Without this guard the
		// action-menu case would unconditionally `return m, nil` on
		// every tab and silently regress the documented page-down
		// binding.
		//
		// Ctrl+Enter is also accepted for emulators that deliver
		// the modifier (kitty, alacritty + xterm modifyOtherKeys,
		// vte ≥ 0.74); most VT100-derived terminals (iTerm, stock
		// macOS Terminal) silently drop ctrl on enter and the
		// keystroke arrives as plain "enter" — which since v0.11.0
		// the row's "View details" handler picks up (drill-in by
		// convention, mirroring lazygit / k9s / ranger). Space stays
		// as the out-of-the-box action-menu gesture, ctrl+enter as a
		// power-user alternative for terminals that pass the modifier.
		if (msg.String() == " " || msg.String() == "ctrl+@" || msg.String() == "ctrl+enter") &&
			(m.activeTab == TabRepos || m.activeTab == TabPRs || m.activeTab == TabIssues ||
				m.activeTab == TabGists || m.activeTab == TabInbox) {
			s := m.stats
			if s != nil && m.client.PublicOnly() {
				s = s.Public()
			}
			var (
				title   string
				actions []Action
			)
			switch m.activeTab {
			case TabRepos:
				if r, ok := m.repos.selectedRepo(s, m.pinned); ok {
					title = "Actions for " + r.Name
					pinLabel := "Pin"
					pinNext := true
					if isPinned(r.URL, m.pinned) {
						pinLabel = "Unpin"
						pinNext = false
					}
					actions = []Action{
						{Label: "Open in GitHub", Shortcut: 'o', Cmd: openURLCmd(r.URL)},
						{Label: "View details", Shortcut: 'd', Cmd: viewRepoDetailCmd(r)},
						{Label: "Security scan", Shortcut: 's', Cmd: viewRepoScanCmd(r)},
						{Label: pinLabel, Shortcut: 'P', Cmd: togglePinCmd(r.URL, pinNext)},
						{Label: "Copy URL", Shortcut: 'c', Cmd: copyURLCmd(r.URL)},
					}
				}
			case TabPRs:
				if p, ok := m.prs.selectedPR(s); ok {
					title = fmt.Sprintf("Actions for PR #%d", p.Number)
					actions = []Action{
						{Label: "Open in GitHub", Shortcut: 'o', Cmd: openURLCmd(p.URL)},
						{Label: "View details", Shortcut: 'd', Cmd: viewPRDetailCmd(p)},
						{Label: "Copy URL", Shortcut: 'c', Cmd: copyURLCmd(p.URL)},
					}
				}
			case TabIssues:
				if it, ok := m.issues.selectedIssue(s, m.pinnedIssues); ok {
					title = fmt.Sprintf("Actions for issue #%d", it.Number)
					pinLabel := "Pin"
					pinNext := true
					if isPinnedIssue(it, m.pinnedIssues) {
						pinLabel = "Unpin"
						pinNext = false
					}
					actions = []Action{
						{Label: "Open in GitHub", Shortcut: 'o', Cmd: openURLCmd(it.URL)},
						{Label: "View details", Shortcut: 'd', Cmd: viewIssueDetailCmd(it)},
						{Label: pinLabel, Shortcut: 'P', Cmd: togglePinIssueCmd(issueID(it), pinNext)},
						{Label: "Copy URL", Shortcut: 'c', Cmd: copyURLCmd(it.URL)},
					}
				}
			case TabGists:
				if g, ok := m.gists.selectedGist(s); ok {
					title = "Actions for " + gistLabel(g)
					actions = []Action{
						{Label: "Open in GitHub", Shortcut: 'o', Cmd: openURLCmd(g.URL)},
						{Label: "View details", Shortcut: 'd', Cmd: viewGistDetailCmd(g)},
						{Label: "Copy URL", Shortcut: 'c', Cmd: copyURLCmd(g.URL)},
					}
				}
			case TabInbox:
				// Two actions rather than three: there is no drill-in,
				// because a notification has nothing to show that the
				// thread itself does not. Thin, but a list tab where
				// space does something *else* is the surprise worth
				// avoiding — every other list tab opens this menu.
				if n, ok := m.inbox.selected(m.client.PublicOnly()); ok {
					// The *subject* names the row, not the repository. An
					// inbox routinely holds several threads from one repo —
					// two from the same one were on screen when this was
					// first tried — so "Actions for gfazioli/warp" could not
					// say which of them the menu was about. Every other
					// tab's title identifies the item; this one has to as
					// well. Found by opening it, not by a test.
					title = "Actions for " + truncate(n.Title, 56)
					if strings.TrimSpace(n.Title) == "" {
						title = "Actions for " + n.Repo
					}
					actions = []Action{
						{Label: "Open in GitHub", Shortcut: 'o', Cmd: openURLCmd(n.URL)},
						{Label: "Copy URL", Shortcut: 'c', Cmd: copyURLCmd(n.URL)},
					}
				}
			}
			if len(actions) > 0 {
				m.actionMenu = m.actionMenu.Open(title, actions)
			}
			return m, nil
		}

		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case ",":
			// Open the in-app settings panel, seeded with the current
			// live values so the form reflects what the user is
			// actually running. Subsequent keystrokes are absorbed by
			// the modal until it returns actionCancel / actionSaveAndExit.
			m.settings = m.settings.Open(m.interval, m.compact, m.client.PublicOnly(), m.theme, m.seasonal, m.accentColor, m.showSponsor, m.repos.commitCounts)
			return m, nil
		case "?":
			// Open the keyboard-shortcut overlay. Reached only outside
			// input mode (the search-box guard above returns first), so
			// `?` never opens help while the user is typing a filter.
			m.help = m.help.Open()
			return m, nil
		case "%":
			// Open the rate-limit detail panel (v0.18.0) and fire the
			// /rate_limit fetch. Same input-mode protection as `?` —
			// while a filter is being typed, % is a literal character.
			m.rateLimits = m.rateLimits.Open()
			return m, fetchRateLimitsCmd(m.client)
		case "p":
			// Quick toggle for public-only mode without going through
			// the settings panel — the most "screenshot-relevant"
			// switch deserves a one-key shortcut. Filter is applied
			// at render time (see Stats.Public) so flipping it shows
			// up immediately on the next paint, no refetch needed.
			newVal := !m.client.PublicOnly()
			m.client.SetPublicOnly(newVal)
			// Toggled here, it is no longer what --public-only said.
			m.fromFlags.PublicOnly = false
			// Toggling public-only changes which repos / PRs / issues
			// the Overview body lists, so the rendered length shifts —
			// refresh the scroll viewports so the footer hint and
			// overflow detection stay in step.
			syncOverviewViewport(&m)
			syncActivityViewport(&m)
			// Best-effort writeback through the shared read-modify-write
			// helper so toggling public-only can't clobber pinned_repos
			// / watch_repos. m.client already holds the new value.
			_ = m.persistConfig()
			return m, nil
		case "r":
			return m.refreshNow()
		case "tab", "shift+tab":
			if msg.String() == "tab" {
				m.activeTab = (m.activeTab + 1) % tabCount
			} else {
				m.activeTab = (m.activeTab - 1 + tabCount) % tabCount
			}
			// Landing on a tab that loads on demand has to fire that load,
			// exactly as switching sub-tabs does — the user cannot tell
			// which route brought them here, so both behave the same.
			return m.afterTabSwitch()
		case "1", "2", "3", "4", "5", "6", "7", "8":
			// Digit → zero-based tab index. Safe because len("1"..."8") == 1
			// and the range is bounded by tabCount via the case list.
			m.activeTab = Tab(msg.String()[0] - '1')
			return m.afterTabSwitch()
		default:
			// Any other key is forwarded to the active tab's sub-model.
			// Global keys above have already matched by this point.
			//
			// effectiveStats() (with the public-only filter
			// applied) is the same payload the render path passes
			// to renderXTab — the sub-model's row[cursor]
			// arithmetic must agree with what the user is looking
			// at, otherwise Enter on the highlighted row drills
			// into a different item (e.g. a private PR that's
			// filtered out of the view but still in m.stats).
			eff := m.effectiveStats()
			switch m.activeTab {
			case TabRepos:
				var cmd tea.Cmd
				m.repos, cmd = m.repos.Update(msg, eff, m.pinned)
				return m, cmd
			case TabPRs:
				var cmd tea.Cmd
				m.prs, cmd = m.prs.Update(msg, eff)
				return m, cmd
			case TabIssues:
				var cmd tea.Cmd
				m.issues, cmd = m.issues.Update(msg, eff, m.pinnedIssues)
				return m, cmd
			case TabGists:
				var cmd tea.Cmd
				m.gists, cmd = m.gists.Update(msg, eff)
				return m, cmd
			case TabInbox:
				var cmd tea.Cmd
				m.inbox, cmd = m.inbox.Update(msg, m.client.PublicOnly())
				return m, cmd
			case TabOverview:
				// Static tab content — let the viewport handle scroll
				// keys (up/down/pgup/pgdn/space/u/d/f/b). Sync content
				// + size to the current model state before delegating
				// so the viewport's internal maxYOffset is correct.
				syncOverviewViewport(&m)
				var cmd tea.Cmd
				m.overviewVP, cmd = m.overviewVP.Update(msg)
				return m, cmd
			case TabActivity:
				// ←/→ (and h/l) switch between the heatmap and the feed.
				// Neither the viewport nor the feed binds them, so this
				// steals nothing.
				switch msg.String() {
				case "right", "l":
					return m.switchActivitySub(m.activitySub.next(1))
				case "left", "h":
					return m.switchActivitySub(m.activitySub.next(-1))
				}
				if m.activitySub == ActivitySubFeed {
					var cmd tea.Cmd
					m.feed, cmd = m.feed.Update(msg, m.client.PublicOnly())
					return m, cmd
				}
				syncActivityViewport(&m)
				var cmd tea.Cmd
				m.activityVP, cmd = m.activityVP.Update(msg)
				return m, cmd
			case TabWhatsNew:
				// Static tab. The only actions are on the embedded
				// support links: o opens GitHub Sponsors, b opens the
				// one-off "buy me a coffee" link, c copies the Sponsors
				// URL.
				switch msg.String() {
				case "o":
					return m, openURLCmd(sponsorURL)
				case "b":
					return m, openURLCmd(coffeeURL)
				case "c":
					return m, copyURLCmd(sponsorURL)
				}
				// Everything else is a scroll key. Sync content and size
				// before delegating so the viewport's own maxYOffset is
				// computed against what is on screen — exactly what the
				// Overview tab does above.
				syncWhatsNewViewport(&m)
				var cmd tea.Cmd
				m.whatsNewVP, cmd = m.whatsNewVP.Update(msg)
				return m, cmd
			}
		}

	case fetchMsg:
		m.loading = false
		// A settings change landed while this fetch was running; its
		// stats may predate the change. One more fetch, now.
		var deferred tea.Cmd
		if m.refetchPending {
			m.refetchPending = false
			m.loading = true
			deferred = tea.Batch(fetchCmd(m.client), m.spinner.Tick)
		}
		previous := m.stats
		m.err = msg.err
		m.errReason = github.ReasonUnknown
		// Pull a typed reason off the error envelope so the footer
		// can specialise its message without sniffing the string.
		if msg.err != nil {
			var fe *github.FetchError
			if errors.As(msg.err, &fe) {
				m.errReason = fe.Reason
			}
		}
		// A failed fetch keeps whatever is on screen — the last live
		// answer, or the cached first paint — and the footer says it is
		// stale. Until #65 it replaced the stats with the failure's nil,
		// so any failed refresh took the whole dashboard down to the
		// error screen and the footer's "offline · retrying" could never
		// be seen. The error screen remains for when there is nothing to
		// show, and for a rejected credential (below).
		switch {
		case msg.err == nil:
			// A cached first paint is not a "before" the live answer can
			// be diffed against: pulses and star/follower notifications
			// mean "this changed while you were watching", and a launch
			// would otherwise announce everything since the last session.
			if m.fromCache {
				previous = nil
			}
			m.stats = msg.stats
			m.lastFetch = msg.at
			m.fromCache = false
		case m.errReason == github.ReasonAuth || m.errReason == github.ReasonAuthScope:
			// Not a moment's trouble but a token GitHub no longer
			// accepts for this data: keeping what it fetched would show a
			// private dashboard, badged "authenticated", that the token
			// can no longer read. The error screen names the fix. (Codex
			// on #238.)
			m.stats = nil
			m.fromCache = false
		}
		cacheCmd := m.cacheWriteCmd(msg)

		// Refresh the scroll viewports against the new stats so the
		// overflow / hint state matches reality immediately. Stats
		// changes can shrink or grow the rendered content (Top
		// repositories appearing once a third starred repo arrives,
		// the Stars+Forks card disappearing when forks lose stars,
		// etc.), and the viewport's YOffset clamps itself if the new
		// content is shorter than the previous offset.
		syncOverviewViewport(&m)
		syncActivityViewport(&m)
		syncWhatsNewViewport(&m)

		// GitHub's own status (#119). Asked in exactly two situations,
		// neither of which is a timer in the happy path: a fetch just
		// failed, which is when "is this me or is this GitHub?" is worth
		// answering; or a banner is already up, in which case following
		// the user's own refresh cadence is what lets it *disappear*
		// when GitHub recovers. A healthy session on a healthy GitHub
		// re-asks nothing. The TTL inside collapses bursts.
		var statusCmd tea.Cmd
		if msg.err != nil || m.serviceStatus.Impaired() {
			statusCmd = m.requestServiceStatus(time.Now())
		}

		// Refresh the rate-limit snapshot from whichever side carries
		// it: successful fetches include it in stats; failed ones
		// leave lastRateLimit alone so we can still back off against
		// its resetAt if the failure was a rate-limit.
		if msg.stats != nil && msg.stats.RateLimit != nil {
			m.lastRateLimit = msg.stats.RateLimit
		}

		// The first successful fetch is what resolves the login, and the
		// feed cannot be loaded without one. A user who opened the feed
		// sub-tab during the startup paint got a load that silently
		// declined; fire it now that the name exists, or the sub-view
		// sits on "loading…" until they navigate away and back.
		var feedCmd tea.Cmd
		m, feedCmd = m.afterTabSwitch()

		// Arm the next automatic refresh here rather than inside tickMsg
		// so we can stretch the cadence when GitHub tells us we're out of
		// budget — and from every answer, whatever started the fetch. A
		// refresh you started moves the timer too: after a rate-limited
		// `r`, the tick still due at the old cadence is superseded rather
		// than left to spend one more request against the limit.
		nextTick := m.armRefresh()

		// On a successful fetch that's not the first one, diff the
		// new stats against the previous snapshot. Fields that moved
		// get a pulse timestamp so the view highlights them, and
		// Stars/Followers additionally fire a system notification.
		cmds := []tea.Cmd{nextTick, feedCmd, statusCmd, deferred, cacheCmd}
		if msg.err == nil && msg.stats != nil {
			changes := changedCards(previous, msg.stats)
			if len(changes) > 0 {
				now := time.Now()
				for _, id := range changes {
					m.pulseMap[id] = now
				}
				cmds = append(cmds, tea.Tick(pulseDuration, func(t time.Time) tea.Msg {
					return pulseExpireMsg{}
				}))
				if notify := notifyDeltas(previous, msg.stats); notify != nil {
					cmds = append(cmds, notify)
				}
			}
		}
		return m, tea.Batch(cmds...)

	case tickMsg:
		// Drop ticks a newer arming superseded (an answer or an interval
		// change bumped refreshGen): not fetching and not rescheduling
		// lets the stale tick self-terminate, so exactly one stays live.
		if msg.gen != m.refreshGen {
			return m, nil
		}
		// A fetch is already in flight: a manual refresh or a settings
		// refetch this tick caught up with. A second one would race it —
		// whichever answered first cleared the loading state while the
		// other was still out, stopping the spinner and the header
		// mascot mid-refresh, and an older answer landing last replaced
		// newer stats. Leave the timer to the fetch in flight instead:
		// its answer arms the next tick, from what that answer says.
		if m.loading {
			return m, nil
		}
		// Re-fetch. The next tick is armed by the fetchMsg handler, from
		// this fetch's answer, so we can back off when rate-limited
		// without hammering every 60s. Flip loading=true so the footer
		// spinner shows.
		m.loading = true
		return m, tea.Batch(fetchCmd(m.client), m.spinner.Tick)

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		// Only keep the animation running while a fetch is in
		// flight — otherwise the idle loop wastes CPU on redraws.
		if !m.loading {
			return m, nil
		}
		// The mascots advance with the spinner. The spinner answers a
		// stale tick (a duplicate chain, started by a second Tick while
		// one was running) with a nil command and does not advance, so
		// counting only non-nil answers keeps the mascots at the
		// spinner's pace however many chains were started.
		if cmd != nil {
			m.mascotTicks++
		}
		return m, cmd

	case pulseExpireMsg:
		// Returning (m, nil) forces a re-render; the view itself
		// checks time.Since(pulseMap[id]) so expired entries are
		// naturally ignored. We clean the map opportunistically
		// to keep it bounded.
		now := time.Now()
		for k, v := range m.pulseMap {
			if now.Sub(v) >= pulseDuration {
				delete(m.pulseMap, k)
			}
		}
		return m, nil

	case clockTickMsg:
		// Heartbeat that keeps the footer's "Updated Xs ago" label
		// current. Schedule the next tick and let the framework
		// re-render the view against the fresh time.Now(). It is also
		// what moves a running session into and out of a seasonal
		// theme on the day (a no-op on every other tick), and with it
		// the What's new tab, which reads differently in season.
		before := seasonalTheme(m.clock)
		m.clock = time.Time(msg)
		m.paintTheme()
		if seasonalTheme(m.clock) != before {
			// Another entry, read from its top: the offset the old one
			// was scrolled to can lie past the end of a shorter one.
			syncWhatsNewViewport(&m)
			m.whatsNewVP.GotoTop()
		}
		// Own traffic speaks first and the status page attributes it
		// (#140): the moment GitHub starts failing this session's own
		// requests, ask the page whose problem it is, rather than wait
		// for a dashboard fetch to fail outright — a retried 502 never
		// does. requestServiceStatus's TTL and in-flight flag keep this
		// from polling while the signal lasts.
		if _, on := m.visibleOwnTraffic(m.clock); on {
			return m, tea.Batch(clockTickCmd(), m.requestServiceStatus(m.clock))
		}
		return m, clockTickCmd()

	case serviceStatusMsg:
		// A failed fetch stores nil, which renders nothing: octoscope
		// would rather say nothing than keep asserting a state it can no
		// longer verify. serviceStatusAt is stamped either way, so a
		// string of failures cannot turn into a poll.
		m.serviceStatus = msg.st
		m.serviceStatusAt = time.Now()
		m.serviceStatusAskedAt = msg.askedAt
		m.serviceStatusInFlight = false
		return m, nil

	case updateCheckMsg:
		// Store the latest release and flag whether it's newer than the
		// running build. Gated on checkForUpdates as belt-and-braces
		// (Init wouldn't have fired the check otherwise). A failed/empty
		// check leaves updateAvailable false — silent by design.
		m.updateLatest = msg.latest
		m.updateAvailable = m.checkForUpdates && update.IsNewer(m.version, msg.latest)
		return m, nil

	case updateTickMsg:
		// Hourly re-check. Re-arm the (single, fixed-interval) chain and
		// fire another cache-aware check. Self-terminates if the feature
		// is off or public-only is on (e.g. toggled on at runtime) so a
		// public-only session stops polling and writing the cache.
		if !m.checkForUpdates || m.client.PublicOnly() {
			return m, nil
		}
		return m, tea.Batch(updateCheckCmd(m.client), updateTickCmd())

	case showToastMsg:
		m.toastMsg = msg.text
		m.toastUntil = time.Now().Add(toastDuration)
		// Schedule a redraw at expiry so the toast disappears
		// without waiting for the next refresh / keystroke.
		return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
			return clockTickMsg(time.Now())
		})

	case viewRepoDetailMsg:
		// Open the drill-in view in the loading state and fire a
		// targeted GraphQL fetch for that one repo. The detail's
		// own Update handles the response when it lands.
		owner, name := github.SplitOwnerName(msg.repo.URL)
		if owner == "" || name == "" {
			// Defensive: shouldn't happen — Repo.URL is always a
			// canonical github.com URL on rows that came from
			// FetchStats. Surface a toast so a future regression is
			// visible rather than silent.
			m.toastMsg = "Could not parse repo URL"
			m.toastUntil = time.Now().Add(toastDuration)
			return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
				return clockTickMsg(time.Now())
			})
		}
		// Close any other drill-in first. BubbleTea cmds are async
		// so a user who triggers space→d on a Repos row, switches
		// tab, and triggers space→d on a PRs row before the first
		// fetch lands could otherwise have two detail models open
		// simultaneously — the View priority switch would render
		// one while late fetched data populates the other,
		// confusing back-navigation. One-detail-at-a-time is the
		// invariant the View priority assumes.
		m.prDetail = m.prDetail.Close()
		m.issueDetail = m.issueDetail.Close()
		m.scan = m.scan.Close()
		m.gistDetail = m.gistDetail.Close()
		// Every fresh drill-in starts from the configured star-history
		// default (#35); the `v` cycle inside the detail stays a
		// per-visit choice.
		m.repoDetail = m.repoDetail.Open(msg.repo, m.starModeDefault)
		return m, fetchRepoDetailCmd(m.client, owner, name, msg.repo.URL)

	case repoDetailFetchedMsg:
		// Apply the fetched payload only when the user is still
		// looking at the same repo — they may have closed the
		// detail or opened a different one before the network came
		// back. URL identity is the cheap correlation key.
		if !m.repoDetail.IsOpen() || m.repoDetail.repo.URL != msg.url {
			return m, nil
		}
		m.repoDetail = m.repoDetail.applyFetched(msg.detail, msg.err)
		return m, nil

	case rateLimitsFetchedMsg:
		// Stale-fetch protection by open-state alone: the panel has
		// no per-item identity (there's exactly one /rate_limit), so
		// "still open" is the only correlation that matters. A reply
		// landing after esc is silently dropped.
		if !m.rateLimits.IsOpen() {
			return m, nil
		}
		m.rateLimits = m.rateLimits.applyFetched(msg.limits, msg.err)
		return m, nil

	case feedLoadedMsg:
		// Drop a reply from a superseded load. `r` can be pressed twice
		// before the first request answers, and without this the slower
		// of the two wins whichever order they land in.
		if msg.gen != m.feed.gen {
			return m, nil
		}
		// No open-state guard, unlike the rate-limit panel: the feed is a
		// sub-view rather than a modal, so a reply that lands after the
		// user navigated away is still the right data for the next time
		// they look. Installing it costs nothing and saves a round trip.
		if msg.err != nil {
			m.feed = m.feed.failed(msg.err, msg.reason)
			return m, nil
		}
		m.feed = m.feed.loaded(msg.events, msg.at)
		return m, nil

	case inboxLoadedMsg:
		// Drop a reply from a superseded load, same as the feed: `r` can be
		// pressed twice before the first request answers.
		if msg.gen != m.inbox.gen {
			return m, nil
		}
		if msg.err != nil {
			m.inbox = m.inbox.failed(msg.err, msg.reason)
			return m, nil
		}
		m.inbox = m.inbox.loaded(msg.items, msg.at)
		return m, nil

	case viewPRDetailMsg:
		// PRs drill-in mirror of viewRepoDetailMsg. Open the
		// detail in loading state and fire the targeted fetch.
		owner, name, num := github.SplitOwnerNameNumber(msg.pr.URL)
		if owner == "" || name == "" || num == 0 {
			m.toastMsg = "Could not parse PR URL"
			m.toastUntil = time.Now().Add(toastDuration)
			return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
				return clockTickMsg(time.Now())
			})
		}
		// Mutual exclusion — see the matching note on
		// viewRepoDetailMsg.
		m.repoDetail = m.repoDetail.Close()
		m.issueDetail = m.issueDetail.Close()
		m.scan = m.scan.Close()
		m.gistDetail = m.gistDetail.Close()
		m.prDetail = m.prDetail.Open(msg.pr)
		return m, fetchPRDetailCmd(m.client, owner, name, num, msg.pr.URL)

	case prDetailFetchedMsg:
		// Stale-fetch protection by URL — same idiom as
		// repoDetailFetchedMsg.
		if !m.prDetail.IsOpen() || m.prDetail.pr.URL != msg.url {
			return m, nil
		}
		m.prDetail = m.prDetail.applyFetched(msg.detail, msg.err)
		return m, nil

	case viewIssueDetailMsg:
		owner, name, num := github.SplitOwnerNameNumber(msg.issue.URL)
		if owner == "" || name == "" || num == 0 {
			m.toastMsg = "Could not parse issue URL"
			m.toastUntil = time.Now().Add(toastDuration)
			return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
				return clockTickMsg(time.Now())
			})
		}
		// Mutual exclusion — see viewRepoDetailMsg note.
		m.repoDetail = m.repoDetail.Close()
		m.prDetail = m.prDetail.Close()
		m.scan = m.scan.Close()
		m.gistDetail = m.gistDetail.Close()
		m.issueDetail = m.issueDetail.Open(msg.issue)
		return m, fetchIssueDetailCmd(m.client, owner, name, num, msg.issue.URL)

	case issueDetailFetchedMsg:
		if !m.issueDetail.IsOpen() || m.issueDetail.issue.URL != msg.url {
			return m, nil
		}
		m.issueDetail = m.issueDetail.applyFetched(msg.detail, msg.err)
		return m, nil

	case viewGistDetailMsg:
		// Mutual exclusion — one drill-in at a time, same as the others.
		m.repoDetail = m.repoDetail.Close()
		m.prDetail = m.prDetail.Close()
		m.issueDetail = m.issueDetail.Close()
		m.scan = m.scan.Close()
		m.gistDetail = m.gistDetail.Open(msg.gist)
		return m, fetchGistDetailCmd(m.client, msg.gist.Name)

	case gistDetailFetchedMsg:
		// The gist hash is the correlation key: a response for one the user
		// has already navigated away from is dropped, not painted.
		if !m.gistDetail.IsOpen() || m.gistDetail.gist.Name != msg.name {
			return m, nil
		}
		m.gistDetail = m.gistDetail.applyFetched(msg.detail, msg.err)
		return m, nil

	case viewRepoScanMsg:
		// Integrity-scan drill-in (mirror of viewRepoDetailMsg). Parse
		// owner/name from the row URL, enforce one-drill-in-at-a-time,
		// open in loading state and fire the targeted scan.
		owner, name := github.SplitOwnerName(msg.repo.URL)
		if owner == "" || name == "" {
			m.toastMsg = "Could not parse repo URL"
			m.toastUntil = time.Now().Add(toastDuration)
			return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
				return clockTickMsg(time.Now())
			})
		}
		m.repoDetail = m.repoDetail.Close()
		m.prDetail = m.prDetail.Close()
		m.issueDetail = m.issueDetail.Close()
		m.gistDetail = m.gistDetail.Close()
		// Hand the scan the repo list for its push-burst context, via
		// effectiveStats() rather than m.stats: public-only mode is
		// documented as screenshot-safe, and a burst derived from
		// private repos would disclose private push activity in the
		// report — as a count, but a disclosure either way. Running
		// without --public-only is how you opt into full coverage.
		var burstRepos []github.Repo
		if eff := m.effectiveStats(); eff != nil {
			burstRepos = eff.Repositories
		}
		// The baseline store sits beside whichever config file is in
		// use, so --config keeps its state together with it.
		blPath := config.BaselinePathFor(m.configPath)
		m.scan = m.scan.Open(msg.repo, burstRepos, blPath)
		return m, fetchRepoScanCmd(m.client, owner, name, msg.repo.URL, burstRepos, blPath)

	case repoScanFetchedMsg:
		// Stale-fetch protection by URL — same idiom as
		// repoDetailFetchedMsg.
		if !m.scan.IsOpen() || m.scan.repo.URL != msg.url {
			return m, nil
		}
		m.scan = m.scan.applyFetched(msg.scan, msg.err)
		return m, nil

	case pinToggledMsg:
		// Mutate the canonical pinned list, then persist back to
		// the config file if one was given at launch. Toast feedback
		// so the user knows the press registered even when the
		// row's visual position doesn't move (e.g. unpinning a
		// row that was already last in the pinned section).
		owner, name := github.SplitOwnerName(msg.url)
		if owner == "" || name == "" {
			// Defensive: the only way to land here with an
			// unparseable URL is a bug in the producer. Swallow
			// without changing state.
			return m, nil
		}
		key := owner + "/" + name
		nextPinned := togglePinList(m.pinned, key, msg.pin)
		// No-op when the requested state already matches — avoid
		// pointless disk writes and a misleading toast.
		if pinnedEqual(m.pinned, nextPinned) {
			return m, nil
		}
		m.pinned = nextPinned

		// Best-effort writeback through the shared read-modify-write
		// helper (persistConfig). A config-less launch (no path) keeps
		// the pin in-memory only — same trade-off the settings panel
		// makes for other keys. On any failure the on-disk file is left
		// untouched and the pin stays in memory only; surface that as a
		// toast. m.pinned was already updated above, so persistConfig
		// snapshots the new pin set.
		saveErr := ""
		if err := m.persistConfig(); err != nil {
			// Include the underlying error so the user can tell an
			// unreadable file (fix the TOML — hand-edits intact) from a
			// write failure (perms / disk). persistConfig returns the
			// distinguishing error from either config.Load or config.Save.
			saveErr = "config not saved (" + err.Error() + "), pin kept in memory only"
		}

		switch {
		case saveErr != "":
			m.toastMsg = saveErr
		case msg.pin:
			m.toastMsg = key + " pinned"
		default:
			m.toastMsg = key + " unpinned"
		}
		m.toastUntil = time.Now().Add(toastDuration)
		return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
			return clockTickMsg(time.Now())
		})

	case pinIssueToggledMsg:
		// Issues counterpart of pinToggledMsg. The id is already the
		// canonical "owner/name#N" identity (built by issueID), so
		// there's no URL parse here — the only difference from the repo
		// handler. Everything else mirrors it: mutate the canonical
		// list, no-op when unchanged, best-effort writeback, toast.
		next := togglePinList(m.pinnedIssues, msg.id, msg.pin)
		if pinnedEqual(m.pinnedIssues, next) {
			return m, nil
		}
		m.pinnedIssues = next

		saveErr := ""
		if err := m.persistConfig(); err != nil {
			saveErr = "config not saved (" + err.Error() + "), pin kept in memory only"
		}

		switch {
		case saveErr != "":
			m.toastMsg = saveErr
		case msg.pin:
			m.toastMsg = msg.id + " pinned"
		default:
			m.toastMsg = msg.id + " unpinned"
		}
		m.toastUntil = time.Now().Add(toastDuration)
		return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
			return clockTickMsg(time.Now())
		})

	case urlCopiedMsg:
		// Set the toast based on the outcome. The clipboard helper
		// failure path is rare in practice (macOS / Windows always
		// have one; Linux without xclip/xsel/wl-copy is an edge
		// case) but we surface a real reason rather than a generic
		// "failed" so the user knows what to install.
		noun := msg.noun
		if noun == "" {
			noun = "URL"
		}
		if msg.err != nil {
			m.toastMsg = "Copy " + noun + " failed: " + msg.err.Error()
		} else {
			m.toastMsg = noun + " copied"
		}
		m.toastUntil = time.Now().Add(toastDuration)
		return m, tea.Tick(toastDuration, func(time.Time) tea.Msg {
			return clockTickMsg(time.Now())
		})
	}

	return m, nil
}

// persistConfig writes the Model's current UI settings back to the
// config file using a read-modify-write cycle, and is the single
// writer every save path must route through. It re-Loads the on-disk
// config first so the one known key the Model doesn't track —
// watch_repos — survives the write; only the fields the in-app UI can
// change are overwritten.
//
// Scope of "preserved": config.Save rewrites the file from a fixed
// template, so this path preserves the KNOWN config keys (watch_repos
// in particular), NOT arbitrary unknown keys a user might add by hand.
// octoscope's config schema is closed — BurntSushi/toml ignores
// unknown keys on Load and they aren't re-emitted on Save — so there's
// nothing else to preserve.
//
// Returns nil when there is no config path (a config-less launch keeps
// settings in memory only) or on success. A non-nil error means the
// on-disk file was left UNTOUCHED: if the re-Load fails (malformed
// TOML, perms changed mid-session) we MUST NOT Save, or Save would
// overwrite the file with Defaults() plus our in-memory state,
// silently nuking the user's known keys (watch_repos / pinned_repos).
// Callers decide whether to surface the failure; the in-memory state
// is already updated either way.
//
// A *missing* file is NOT a re-Load failure — config.Load returns
// defaults with a nil error — so persistConfig will recreate the file
// from the current Model state. The only loss in that edge (config
// deleted mid-session) is a hand-edited watch_repos, which the removed
// file no longer carries; acceptable, since the user deleted it.
//
// Callers MUST update the live Model fields (m.interval, m.compact,
// m.client publicOnly, m.theme, m.accentColor, m.pinned) BEFORE calling
// this — it snapshots whatever the Model currently holds.
func (m *Model) persistConfig() error {
	if m.configPath == "" {
		return nil
	}
	cfgOnDisk, err := config.Load(m.configPath)
	if err != nil {
		return err
	}
	// A flag is for the run ("Flags override the config file for that
	// run"): a key this run still holds as the command line set it stays
	// as Load read it. Until 0.41.0 every write carried the flags with it,
	// so `--theme amber` and then pinning a repository left amber as the
	// stored theme (#260).
	if !m.fromFlags.Interval {
		cfgOnDisk.RefreshInterval = m.interval
	}
	if !m.fromFlags.PublicOnly {
		cfgOnDisk.PublicOnly = m.client.PublicOnly()
	}
	if !m.fromFlags.Compact {
		cfgOnDisk.Compact = m.compact
	}
	// NO_COLOR / --no-color force the monochrome palette for this run,
	// so m.theme is "monochrome" — but that's an environment directive,
	// not the user's stored choice. Leave the file's theme / accent_color
	// keys exactly as Load read them so they survive unsetting NO_COLOR.
	// (Same hands-off treatment as ShowSponsor / WatchRepos below.)
	if !m.noColor {
		if !m.fromFlags.Theme {
			cfgOnDisk.Theme = m.theme
		}
		cfgOnDisk.AccentColor = m.accentColor
	}
	// The knob, not its effect: m.theme above is the stored choice even
	// while a seasonal theme is the one on screen, so the season never
	// reaches the file as a theme.
	cfgOnDisk.SeasonalTheme = m.seasonal
	cfgOnDisk.PinnedRepos = m.pinned
	cfgOnDisk.PinnedIssues = m.pinnedIssues
	// ShowSponsor is editable from the settings panel (#61), so the Model
	// tracks it and writes it back — no longer hands-off. (Unlike
	// theme/accent it isn't gated on noColor: NO_COLOR doesn't touch it.)
	if !m.fromFlags.ShowSponsor {
		cfgOnDisk.ShowSponsor = m.showSponsor
	}
	// CommitCounts is editable from the settings panel too (0.32.0), so
	// it is written back like ShowSponsor; the ReposModel flag is the
	// one the panel seeds from and the sort cycle reads.
	cfgOnDisk.CommitCounts = m.repos.commitCounts
	// NOTE: WatchRepos is deliberately NOT touched — it's hand-edit
	// only (no runtime toggle), so cfgOnDisk keeps whatever Load read
	// from disk. Re-loading the known fields instead of building a
	// struct literal is the whole point: it's what stops watch_repos
	// from being silently dropped — the v0.x data-loss bug this helper
	// exists to prevent.
	return config.Save(m.configPath, cfgOnDisk)
}

// failedWithoutDashboard reports whether a fetch failed with nothing to
// keep on screen: View draws the error screen, or, while a retry of it
// is in flight, the launch screen. A cold launch is not this: nothing
// has failed yet, there is no `r` to offer, and a tab chosen ahead of
// the first dashboard is kept (the key handler's next branch).
func (m Model) failedWithoutDashboard() bool {
	return m.stats == nil && m.err != nil
}

// refreshNow is the `r` key: a dashboard fetch, unless one is already
// running, and with it a reload of the feed or the inbox when that is
// what is on screen.
func (m Model) refreshNow() (tea.Model, tea.Cmd) {
	// The feed does not ride the dashboard refresh (see feed.go),
	// so `r` has to reload it explicitly — otherwise the one key
	// documented as "refresh" leaves the visible sub-view stale,
	// which is worse than not offering it. Batched with the
	// dashboard fetch rather than replacing it: the user asked to
	// refresh, and the tab bar above is dashboard data too.
	var feedCmd tea.Cmd
	if m.activeTab == TabActivity && m.activitySub == ActivitySubFeed {
		if login := m.feedLogin(); login != "" {
			m.feed = m.feed.startLoading()
			feedCmd = fetchEventsCmd(m.client, login, m.feed.gen)
		}
	}
	if m.activeTab == TabInbox && m.inboxAvailable() {
		m.inbox = m.inbox.startLoading()
		feedCmd = tea.Batch(feedCmd, fetchNotificationsCmd(m.client, m.inbox.gen))
	}
	if !m.loading {
		m.loading = true
		// Restart the spinner tick alongside the fetch so the
		// animation begins immediately on user-triggered
		// refreshes too. Its answer re-arms the automatic
		// refresh, so the next one counts from this one.
		return m, tea.Batch(fetchCmd(m.client), m.spinner.Tick, feedCmd,
			m.requestServiceStatus(time.Now()))
	}
	return m, feedCmd
}

// applySettingsAndClose commits the staged values from the settings
// modal: it mutates the live Model fields, persists to disk (if a
// config path was given on launch), closes the panel, and re-arms the
// automatic refresh when its interval changed.
//
// public-only and compact don't need a fetch round-trip to take
// effect — both are applied at render time (Stats.Public() and
// renderCardRow's compact branch respectively), so flipping them
// just requires the next Update→View cycle, which happens as soon
// as we return.
func (m *Model) applySettingsAndClose() tea.Cmd {
	parsed, _ := m.settings.Refresh() // already parse-validated
	// Floor it so a panel-entered "0s" / "-1m" / "1ms" can neither
	// busy-loop the tick nor persist a bad value to disk.
	newInterval := config.NormalizeInterval(parsed)
	newCompact := m.settings.Compact()
	newPublicOnly := m.settings.PublicOnly()
	newTheme := m.settings.Theme()
	newSeasonal := m.settings.Seasonal()
	newAccent := m.settings.AccentColor()
	newShowSponsor := m.settings.ShowSponsor()
	newCommitCounts := m.settings.CommitCounts()

	intervalChanged := newInterval != m.interval
	commitCountsChanged := newCommitCounts != m.repos.commitCounts

	// A row changed in the panel is a choice, and is saved. One left as
	// a flag set it is still the flag's: the file keeps its own value.
	if intervalChanged {
		m.fromFlags.Interval = false
	}
	if newCompact != m.compact {
		m.fromFlags.Compact = false
	}
	if newPublicOnly != m.client.PublicOnly() {
		m.fromFlags.PublicOnly = false
	}
	if newTheme != m.theme {
		m.fromFlags.Theme = false
	}
	if newShowSponsor != m.showSponsor {
		m.fromFlags.ShowSponsor = false
	}

	m.interval = newInterval
	m.compact = newCompact
	m.showSponsor = newShowSponsor
	m.client.SetPublicOnly(newPublicOnly)
	// Both halves, or the two disagree: the sort cycle reads the
	// ReposModel flag, the fetch reads the client's.
	m.repos.commitCounts = newCommitCounts
	m.client.SetCommitCounts(newCommitCounts)
	// Repaint so a new theme, accent override or seasonal switch takes
	// effect immediately; paintTheme does nothing when none of them
	// changed what is on screen.
	if newTheme != m.theme || newSeasonal != m.seasonal {
		// The panel is the latest word on the theme: a --theme given at
		// launch no longer holds the seasonal theme back.
		m.themePinned = false
	}
	m.theme = newTheme
	m.accentColor = newAccent
	m.seasonal = newSeasonal
	m.paintTheme()

	// Persist via the shared read-modify-write helper so saving from
	// the settings panel preserves the known keys the Model doesn't
	// track — watch_repos in particular (see persistConfig's contract;
	// arbitrary unknown keys are not preserved, the schema is closed).
	// If the path is empty (no HOME / XDG_CONFIG_HOME
	// resolved) or the write fails, just stay quiet — the in-memory
	// state is already updated, and surfacing a "save failed" toast
	// right now would be more noise than value. A future release can
	// add a footer indicator for this if it ever bites. (The live
	// Model fields were all set above, so persistConfig snapshots the
	// new values.)
	_ = m.persistConfig()

	m.settings = m.settings.Close()

	// Compact, public-only, and theme switches all change the
	// rendered length / width math of the Overview tab. Re-sync so
	// the scroll viewports + footer hint reflect the new layout
	// without waiting for the next keystroke.
	syncOverviewViewport(m)
	syncActivityViewport(m)

	var cmds []tea.Cmd
	if intervalChanged {
		// Supersede the pending tick with one at the new cadence —
		// immediate re-arm, no doubling. armRefresh reads m.interval,
		// already the new value, and keeps a back-off still in force:
		// a shorter interval must not buy one more request against a
		// rate limit that has not reset yet.
		cmds = append(cmds, m.armRefresh())
	}
	if commitCountsChanged {
		// The column is per fetch (Stats.CommitsLastYearApplied), so a
		// toggle in either direction shows nothing until the next one.
		// Refetch now rather than leave the user staring at a panel
		// that claims to have changed something. Same shape as the r
		// key: its answer re-arms the automatic refresh.
		// If a fetch is already running, do not race it with a second
		// one — its result may carry the OLD flag, so mark a refetch
		// for when it lands instead (see refetchPending).
		if m.loading {
			m.refetchPending = true
		} else {
			m.loading = true
			cmds = append(cmds, fetchCmd(m.client), m.spinner.Tick)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// armRefresh schedules the next automatic refresh and makes it the only
// live one: bumping refreshGen marks the tick pending before as stale,
// and the tickMsg guard drops it. It runs on every fetch's answer and on
// an interval change, so the delay always comes from the newest state —
// the interval, or the back-off nextRefreshDelay stretches it to after a
// rate limit.
func (m *Model) armRefresh() tea.Cmd {
	m.refreshGen++
	return tickCmd(m.nextRefreshDelay(), m.refreshGen)
}

// nextRefreshDelay decides when the next automatic refresh runs, from
// the newest answer. The default is the configured interval (60s); on
// a primary rate-limit error we stretch it to just past the ResetAt so
// the next attempt actually has budget to succeed. Secondary limits are
// short-lived — a single interval of backoff is enough. Other failures
// keep the default cadence so transient blips recover quickly.
func (m Model) nextRefreshDelay() time.Duration {
	switch m.errReason {
	case github.ReasonRateLimitPrimary:
		if m.lastRateLimit != nil && !m.lastRateLimit.ResetAt.IsZero() {
			d := time.Until(m.lastRateLimit.ResetAt) + 5*time.Second
			if d > m.interval {
				return d
			}
		}
	case github.ReasonRateLimitSecondary:
		// Secondary limits auto-clear in ~30–60s; one interval
		// pause is both polite and enough.
		if m.interval < 60*time.Second {
			return 60 * time.Second
		}
	}
	return m.interval
}

// fetchCmd runs FetchStats (via fetchStatsWithRetry — 30s timeout per
// attempt, transient-5xx retry) and packs the result in a fetchMsg.
// Returning a command rather than calling directly keeps the network off
// BubbleTea's synchronous update loop. A variable rather than a function
// for the tests: a batch is non-nil whenever the spinner tick is in it,
// so `cmd != nil` cannot tell a dispatched fetch from a dropped one, and
// they swap in a recorder. Every dashboard fetch is built here.
var fetchCmd = func(client *github.Client) tea.Cmd {
	return func() tea.Msg {
		stats, err := fetchStatsWithRetry(client)
		return fetchMsg{stats: stats, err: err, at: time.Now()}
	}
}

// fetchStatsTimeout bounds each attempt of the dashboard fetch. The
// query is content-heavy on busy accounts (~9s on a 74-repo profile),
// so the budget is generous; a 5xx comes back fast, so the retries add
// only their backoff, not a full timeout each.
const fetchStatsTimeout = 30 * time.Second

// fetchStatsWithRetry calls FetchStats under github.RetryTransient, the
// policy the non-interactive report shares: ONLY a transient server or
// gateway error (ReasonServer — 5xx, typically a 502) is retried, with
// backoff; auth / rate-limit / network errors surface immediately. The
// worst case, a 5xx that hangs to every deadline, also defers the next
// auto-refresh by that long — acceptable: don't pile refreshes onto a
// struggling gateway.
func fetchStatsWithRetry(client *github.Client) (*github.Stats, error) {
	return retryDashboardFetch(client.FetchStats)
}

// dashboardBackoff is github.TransientBackoff, as a variable so a test can
// drive the retry without sleeping through it.
var dashboardBackoff = github.TransientBackoff

// retryDashboardFetch is fetchStatsWithRetry minus the concrete client,
// which has no seam a test could point at a failing server.
func retryDashboardFetch(fetch func(context.Context) (*github.Stats, error)) (*github.Stats, error) {
	return github.RetryTransient(fetch, github.TransientAttempts, dashboardBackoff, fetchStatsTimeout)
}

// tickCmd is tea.Tick with a tickMsg envelope stamped with the
// generation `gen` so a superseded tick can be recognised and dropped
// (see tickMsg / Model.refreshGen). A variable rather than a function
// for the tests: a tea.Tick's delay is observable only by waiting it
// out, and a rate-limit back-off lasts minutes, so they swap in a
// recorder — which sees every tick the package arms, since all of them
// are built here.
var tickCmd = func(d time.Duration, gen int) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg {
		return tickMsg{gen: gen}
	})
}

// clockTickCmd fires every second and does nothing other than cause
// a re-render — the "Updated Xs ago" label is computed against
// `time.Now()` at render time, so a periodic heartbeat is all we need
// to keep it live. Cheap: one redraw per second, zero allocations in
// the steady state.
func clockTickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return clockTickMsg(t)
	})
}

// updateCheckInterval is how often the in-app update check polls the
// Releases API in-session, and the freshness window for the on-disk
// cache. Hourly is plenty for a release that ships every few days, and
// keeps the (free, unauthenticated-capable) endpoint usage negligible.
const updateCheckInterval = time.Hour

// updateCheckCmd performs one cache-aware update check off the Update
// loop. A cache fresher than updateCheckInterval is reused without any
// network call (so repeated short sessions don't re-poll); otherwise it
// fetches the latest release, persists the result, and reports it. The
// check is deliberately silent on failure — it falls back to whatever
// was cached and never surfaces an error, because a flaky update check
// must not nag the user.
func updateCheckCmd(client *github.Client) tea.Cmd {
	return func() tea.Msg {
		cached := update.LoadCache()
		if cached.Fresh(updateCheckInterval) {
			return updateCheckMsg{latest: cached.LatestTag}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		latest, err := client.FetchLatestRelease(ctx)
		if err != nil || latest == "" {
			return updateCheckMsg{latest: cached.LatestTag}
		}
		_ = update.SaveCache(update.Cache{LastCheck: time.Now(), LatestTag: latest})
		return updateCheckMsg{latest: latest}
	}
}

// updateTickCmd schedules the next hourly update check. Fixed interval,
// single chain — no generation guard needed (see updateTickMsg).
func updateTickCmd() tea.Cmd {
	return tea.Tick(updateCheckInterval, func(t time.Time) tea.Msg {
		return updateTickMsg{}
	})
}
