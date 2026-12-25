package github

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shurcooL/githubv4"
)

// pagedRepos serves an account of `owned` repositories through the
// `repositories` connection, as many a page as the query asks for, and
// remembers every page size and cursor it was asked for.
type pagedRepos struct {
	owned int
	mu    sync.Mutex
	sizes map[string][]int // by cursor variable
}

var firstPattern = regexp.MustCompile(`repositories\(first: (\d+), after: \$(\w+)`)

func (p *pagedRepos) route(body string) (int, string) {
	var in struct {
		Query     string
		Variables map[string]any
	}
	_ = json.Unmarshal([]byte(body), &in)
	m := firstPattern.FindStringSubmatch(in.Query)
	if m == nil {
		return 500, `{"errors":[{"message":"unrouted query"}]}`
	}
	first, _ := strconv.Atoi(m[1])
	p.mu.Lock()
	p.sizes[m[2]] = append(p.sizes[m[2]], first)
	p.mu.Unlock()

	start := 0
	if cur, ok := in.Variables[m[2]].(string); ok {
		start, _ = strconv.Atoi(cur)
	}
	end := min(start+first, p.owned)
	var nodes []string
	for i := start; i < end; i++ {
		nodes = append(nodes, fmt.Sprintf(`{"nameWithOwner":"octocat/r%d"}`, i))
	}
	return 200, fmt.Sprintf(`{"data":{"viewer":{"repositories":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":"%d"}}},"rateLimit":{"cost":1,"limit":5000,"remaining":4000}}}`,
		strings.Join(nodes, ","), end < p.owned, end)
}

// The whole walk fits in the time one attempt is given: ten pages at the
// slowest page measured, 4.3 s on a public account with more than 500
// repositories (#283). With 30 s an account with 500
// repositories never loaded.
func TestTheFetchTimeoutCoversTheWalk(t *testing.T) {
	const slowestPage = 4300 * time.Millisecond
	if walk := maxRepoPages * slowestPage; FetchStatsTimeout < walk {
		t.Errorf("FetchStatsTimeout = %v, and walking %d pages takes up to %v", FetchStatsTimeout, maxRepoPages, walk)
	}
	if requestTimeout >= FetchStatsTimeout {
		t.Errorf("requestTimeout = %v, no shorter than the whole fetch's %v", requestTimeout, FetchStatsTimeout)
	}
}

// The two mandatory repository walks ask for at most 50 repositories a
// request, because a page's time is the number of repositories on it and
// GitHub's gateway stops at 10 seconds (#283), and still reach every
// repository up to 500.
func TestRepositoryWalksPageAtFifty(t *testing.T) {
	for _, tc := range []struct{ owned, want, pages int }{
		{owned: 0, want: 0, pages: 1},
		{owned: 50, want: 50, pages: 1},
		{owned: 101, want: 101, pages: 3},
		{owned: 500, want: 500, pages: 10},
		{owned: 720, want: 500, pages: 10},
	} {
		t.Run(fmt.Sprintf("%d repositories", tc.owned), func(t *testing.T) {
			p := &pagedRepos{owned: tc.owned, sizes: map[string][]int{}}
			c := newRoutingGQLClient(t, p.route)

			repos, rl, err := c.fetchRepoFieldsPaged(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			ci, _, err := c.fetchRepoCIFieldsPaged(context.Background())
			if err != nil {
				t.Fatal(err)
			}

			walked := map[string][]githubv4.String{}
			for _, n := range repos.Repositories.Nodes {
				walked["reposCursor"] = append(walked["reposCursor"], n.NameWithOwner)
			}
			for _, n := range ci.Repositories.Nodes {
				walked["ciCursor"] = append(walked["ciCursor"], n.NameWithOwner)
			}
			if int(rl.Cost) != tc.pages {
				t.Errorf("cost = %d, want one point for each of %d pages", rl.Cost, tc.pages)
			}
			for _, cursor := range []string{"reposCursor", "ciCursor"} {
				names := walked[cursor]
				slices.Sort(names)
				if distinct := len(slices.Compact(slices.Clone(names))); len(names) != tc.want || distinct != tc.want {
					t.Errorf("$%s: %d repositories, %d distinct, want %d", cursor, len(names), distinct, tc.want)
				}
				if len(p.sizes[cursor]) != tc.pages {
					t.Errorf("$%s: %d requests, want %d", cursor, len(p.sizes[cursor]), tc.pages)
				}
				for _, n := range p.sizes[cursor] {
					if n > 50 {
						t.Errorf("$%s asked for %d repositories in one request, want 50 at most", cursor, n)
					}
				}
			}
		})
	}
}
