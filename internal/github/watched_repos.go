package github

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/shurcooL/githubv4"
)

// singleRepoQuery mirrors the fields populated for owned repos in
// repoFields + repoCIFields, but for a single repository looked
// up by (owner, name). Used to power the Watched section under
// the Repos tab (v0.14.0): one targeted query per entry in
// `watch_repos`, run in parallel so the dashboard refresh stays
// close to the slowest sibling rather than their sum.
//
// Kept as a separate struct (rather than re-using repoFields'
// nested types) so future changes to the bulk repository list
// can evolve without dragging the watched-repo fetch with them.
type singleRepoQuery struct {
	Repository struct {
		Name            githubv4.String
		NameWithOwner   githubv4.String
		URL             githubv4.String `graphql:"url"`
		IsPrivate       githubv4.Boolean
		IsArchived      githubv4.Boolean
		PushedAt        githubv4.DateTime
		PrimaryLanguage struct {
			Name  githubv4.String
			Color githubv4.String
		}
		StargazerCount githubv4.Int
		ForkCount      githubv4.Int
		Issues         struct {
			TotalCount githubv4.Int
		} `graphql:"issues(states: OPEN)"`
		PullRequests struct {
			TotalCount githubv4.Int
		} `graphql:"pullRequests(states: OPEN)"`
		DefaultBranchRef struct {
			Target struct {
				Commit struct {
					StatusCheckRollup struct {
						State githubv4.StatusState
					}
				} `graphql:"... on Commit"`
			}
		}
		Releases struct {
			Nodes []struct {
				TagName     githubv4.String
				PublishedAt githubv4.DateTime
			}
		} `graphql:"releases(first: 1, orderBy: {field: CREATED_AT, direction: DESC})"`
	} `graphql:"repository(owner: $owner, name: $name)"`
}

// FetchWatchedRepo runs one singleRepoQuery and reshapes the
// payload into a Repo, ready to drop into Stats.WatchedRepos.
// All user-controlled strings are scrubbed at the boundary via
// Sanitize — same defence-in-depth pattern as extractStats.
//
// A repo that no longer resolves (removed, renamed, made private)
// is reported as a FetchError with ReasonNotFound; FetchWatchedRepos
// uses that to tell "stale config entry" (surfaced, #37) apart from
// a transient failure (dropped for this refresh) without ever
// failing the whole dashboard.
func (c *Client) FetchWatchedRepo(ctx context.Context, owner, name string) (Repo, error) {
	var q singleRepoQuery
	vars := map[string]interface{}{
		"owner": githubv4.String(owner),
		"name":  githubv4.String(name),
	}
	if err := c.gql.Query(ctx, &q, vars); err != nil {
		return Repo{}, &FetchError{Reason: classifyErr(ctx, err), Err: err}
	}
	r := q.Repository
	var (
		relTag string
		relAt  time.Time
	)
	if len(r.Releases.Nodes) > 0 {
		relTag = Sanitize(string(r.Releases.Nodes[0].TagName))
		relAt = r.Releases.Nodes[0].PublishedAt.Time
	}
	return Repo{
		Name:                     Sanitize(string(r.Name)),
		URL:                      Sanitize(string(r.URL)),
		PrimaryLanguage:          Sanitize(string(r.PrimaryLanguage.Name)),
		LanguageColor:            Sanitize(string(r.PrimaryLanguage.Color)),
		Stars:                    int(r.StargazerCount),
		Forks:                    int(r.ForkCount),
		OpenIssues:               int(r.Issues.TotalCount),
		OpenPRs:                  int(r.PullRequests.TotalCount),
		PushedAt:                 r.PushedAt.Time,
		IsPrivate:                bool(r.IsPrivate),
		IsArchived:               bool(r.IsArchived),
		CIState:                  Sanitize(string(r.DefaultBranchRef.Target.Commit.StatusCheckRollup.State)),
		LatestReleaseTag:         relTag,
		LatestReleasePublishedAt: relAt,
	}, nil
}

// watchedRepoConcurrency caps how many singleRepoQuery
// round-trips run in parallel inside FetchWatchedRepos. Picked
// at "enough to amortise serial latency but small enough that
// a 200-entry watch_repos list can't burst-flood GitHub or
// blow the goroutine count". Same shape any well-behaved
// fan-out client uses (kubectl, gh CLI, …).
const watchedRepoConcurrency = 10

// FetchWatchedRepos resolves a list of "owner/name" identifiers
// into Repo structs by running FetchWatchedRepo for each entry
// in parallel, bounded by watchedRepoConcurrency. The second
// return value lists the refs that are unresolvable — malformed
// entries and NOT_FOUND responses (renamed / deleted / now-private
// repos) — so the UI can surface them instead of letting a stale
// config line vanish silently (#37). Transient failures (network,
// 5xx, rate limit) are dropped for this refresh without being
// flagged: a flaky round-trip is not config rot.
//
// The whole list gets the time a single request does. It loads in batches,
// and on a network that answers nothing each batch would otherwise wait
// out its own requestTimeout, holding the dashboard's error back for
// repositories that only decorate it.
//
// Order is preserved in both slices: each matches the input
// order, so the Watched section and the skipped notice render in
// the order the user wrote in their config file.
func (c *Client) FetchWatchedRepos(ctx context.Context, refs []string) ([]Repo, []string) {
	if len(refs) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	out := make([]Repo, len(refs))
	ok := make([]bool, len(refs))
	skipped := make([]bool, len(refs))

	// Buffered channel as a semaphore — each goroutine takes
	// a slot before issuing the query and releases it on exit.
	// Cap at watchedRepoConcurrency so a huge watch_repos list
	// doesn't flood GitHub with parallel requests.
	sem := make(chan struct{}, watchedRepoConcurrency)
	var wg sync.WaitGroup
	for i, ref := range refs {
		owner, name := splitOwnerNameKey(ref)
		if owner == "" || name == "" {
			skipped[i] = true // malformed entry — can never resolve
			continue
		}
		wg.Add(1)
		go func(idx int, owner, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r, err := c.FetchWatchedRepo(ctx, owner, name)
			if err != nil {
				var fe *FetchError
				if errors.As(err, &fe) && fe.Reason == ReasonNotFound {
					skipped[idx] = true
				}
				return
			}
			out[idx] = r
			ok[idx] = true
		}(i, owner, name)
	}
	wg.Wait()
	// Compact both results in input order.
	compact := out[:0]
	var skippedRefs []string
	for i := range refs {
		switch {
		case skipped[i]:
			// The ref comes from the user's config file, which
			// shape-checks owner/name but doesn't strip ANSI/control
			// bytes — and the UI renders skipped refs verbatim.
			// Sanitize here, at the single point where they enter
			// Stats, so every consumer gets clean strings.
			skippedRefs = append(skippedRefs, Sanitize(refs[i]))
		case ok[i]:
			compact = append(compact, out[i])
		}
	}
	return compact, skippedRefs
}

// splitOwnerNameKey parses an "owner/name" config string. Mirror
// of the more strict SanitizeRepoList in internal/config; kept
// local so the github package doesn't import config.
func splitOwnerNameKey(s string) (string, string) {
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if i == 0 || i == len(s)-1 {
				return "", ""
			}
			// Reject "a/b/c" style entries — must be exactly one slash.
			rest := s[i+1:]
			for j := 0; j < len(rest); j++ {
				if rest[j] == '/' {
					return "", ""
				}
			}
			return s[:i], rest
		}
	}
	return "", ""
}
