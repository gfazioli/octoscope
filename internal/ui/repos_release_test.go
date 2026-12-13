package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/gfazioli/octoscope/internal/github"
)

func TestFormatLatestRelease(t *testing.T) {
	for _, tc := range []struct {
		name, tag, age string
		width          int
		want           string
	}{
		{"short", "v1", "2w ago", 14, "v1 · 2w ago"},
		{"long", "v1.2.3-beta", "2w ago", 14, "v1.2… · 2w ago"},
		{"longer age", "v1.2.3-beta", "11mo ago", 14, "v1… · 11mo ago"},
		{"wide tag", "版版本123", "2w ago", 14, "版版… · 2w ago"},
		{"missing tag", "", "2w ago", 14, "—"},
		{"missing age", "v1", "", 14, "—"},
		{"age takes priority", "v1", "123456789y ago", 14, "123456789y ago"},
		{"age exceeds width", "v1", "1234567890y ago", 14, "1234567890y a…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := formatLatestRelease(tc.tag, tc.age, tc.width)
			if got != tc.want || cellWidth(got) > tc.width {
				t.Errorf("formatLatestRelease() = %q (%d cells), want %q within %d", got, cellWidth(got), tc.want, tc.width)
			}
		})
	}
}

func TestReposReleaseColumnWidth(t *testing.T) {
	r := mkRepo("alice", "alpha", 1)
	r.LatestReleaseTag = "v1.2.3-beta.123"
	r.LatestReleasePublishedAt = time.Now().Add(-14 * 24 * time.Hour)
	for _, commits := range []bool{false, true} {
		t.Run(map[bool]string{false: "without commits", true: "with commits"}[commits], func(t *testing.T) {
			render := func(width int) []string {
				return strings.Split(ansi.Strip(renderReposTable([]github.Repo{r}, 0, ReposSortRelease, 0, 0, commits, width)), "\n")
			}
			baseline := render(1)
			baseWidth := cellWidth(baseline[0])
			if !strings.Contains(baseline[2], "v1.2… · 2w ago") {
				t.Fatalf("baseline release: %q", baseline[2])
			}
			for _, tc := range []struct {
				name                 string
				available, wantWidth int
				want                 string
			}{
				{"narrow", 20, baseWidth, "v1.2… · 2w ago"},
				{"partial", baseWidth + 3, baseWidth + 3, "v1.2.3-… · 2w ago"},
				{"exact", baseWidth + 10, baseWidth + 10, "v1.2.3-beta.123 · 2w ago"},
				{"ample", baseWidth + 40, baseWidth + 10, "v1.2.3-beta.123 · 2w ago"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					lines := render(tc.available)
					if !strings.Contains(lines[2], tc.want) {
						t.Errorf("row %q lacks %q", lines[2], tc.want)
					}
					for _, line := range lines {
						if got := cellWidth(line); got != tc.wantWidth {
							t.Errorf("line width = %d, want %d: %q", got, tc.wantWidth, line)
						}
					}
				})
			}
		})
	}
}

func TestReposReleaseColumnDoesNotExpandForShortOrMissingReleases(t *testing.T) {
	short := mkRepo("alice", "a", 1)
	short.LatestReleaseTag = "v1"
	short.LatestReleasePublishedAt = time.Now().Add(-14 * 24 * time.Hour)
	missingDate := mkRepo("alice", "b", 1)
	missingDate.LatestReleaseTag = strings.Repeat("x", 100)
	missingTag := mkRepo("alice", "c", 1)
	missingTag.LatestReleasePublishedAt = short.LatestReleasePublishedAt
	repos := []github.Repo{short, missingDate, missingTag}
	render := func(width int) []string {
		return strings.Split(ansi.Strip(renderReposTable(repos, 0, ReposSortName, 0, 0, false, width)), "\n")
	}
	narrow, wide := render(1), render(200)
	if cellWidth(narrow[0]) != cellWidth(wide[0]) {
		t.Errorf("short or missing releases expanded the table: %d to %d", cellWidth(narrow[0]), cellWidth(wide[0]))
	}
	if !strings.Contains(wide[2], "v1 · 2w ago") || !strings.HasSuffix(strings.TrimSpace(wide[3]), "—") || !strings.HasSuffix(strings.TrimSpace(wide[4]), "—") {
		t.Errorf("unexpected release cells: %q", wide[2:])
	}
}

func TestReposReleaseColumnFitsLongestVisibleRow(t *testing.T) {
	short := mkRepo("alice", "a", 1)
	short.LatestReleaseTag = "v1"
	short.LatestReleasePublishedAt = time.Now().Add(-14 * 24 * time.Hour)
	long := mkRepo("alice", "b", 1)
	long.LatestReleaseTag = "v1.2.3-beta.123"
	long.LatestReleasePublishedAt = short.LatestReleasePublishedAt
	for _, tc := range []struct {
		name  string
		repos []github.Repo
	}{{"long last", []github.Repo{short, long}}, {"long first", []github.Repo{long, short}}} {
		t.Run(tc.name, func(t *testing.T) {
			lines := strings.Split(ansi.Strip(renderReposTable(tc.repos, 0, ReposSortPushed, 0, 0, false, 200)), "\n")
			if !strings.Contains(strings.Join(lines, "\n"), "v1.2.3-beta.123 · 2w ago") {
				t.Errorf("longest release was truncated:\n%s", strings.Join(lines, "\n"))
			}
			for _, line := range lines {
				if got := cellWidth(line); got != cellWidth(lines[0]) {
					t.Errorf("line width = %d, header %d: %q", got, cellWidth(lines[0]), line)
				}
			}
		})
	}
}

func TestReposReleaseSectionsAndResize(t *testing.T) {
	m := behaviourModel(t)
	m.activeTab = TabRepos
	m.pinned = []string{"alice/pinned"}
	makeRepo := func(owner, name string) github.Repo {
		r := mkRepo(owner, name, 1)
		r.LatestReleaseTag = "版本-release-123"
		r.LatestReleasePublishedAt = time.Now().Add(-14 * 24 * time.Hour)
		return r
	}
	m.stats = &github.Stats{
		Repositories: []github.Repo{makeRepo("alice", "pinned"), makeRepo("alice", "owned")},
		WatchedRepos: []github.Repo{makeRepo("org", "watched")},
	}
	headerWidth := func(available int) int {
		for _, line := range strings.Split(ansi.Strip(m.repos.renderReposTab(m.stats, available, 40, m.pinned)), "\n") {
			if strings.Contains(line, "Release") && strings.Contains(line, "Pushed") {
				return cellWidth(line)
			}
		}
		return 0
	}
	// The table widens past its baseline only as far as the content width
	// View leaves and the complete label needs; 88 columns leave less than
	// the complete label, so the column stops at the content width.
	baseWidth := headerWidth(1)
	fullWidth := baseWidth + cellWidth("版本-release-123 · 2w ago") - reposReleaseW
	for _, tc := range []struct {
		width int
		full  bool
	}{{200, true}, {80, false}, {88, false}, {200, true}} {
		u, _ := m.Update(tea.WindowSizeMsg{Width: tc.width, Height: 60})
		m = u.(Model)
		out := ansi.Strip(m.View())
		fullCount := strings.Count(out, "版本-release-123 · 2w ago")
		if tc.full && fullCount != 3 || !tc.full && fullCount != 0 {
			t.Errorf("width %d: full release count = %d, view:\n%s", tc.width, fullCount, out)
		}
		// Inspect the table independently of the surrounding dashboard and hints.
		lines := strings.Split(ansi.Strip(m.repos.renderReposTab(m.stats, computeAvailable(m.width), 40, m.pinned)), "\n")
		var tableWidth, rowCount, ruleCount int
		for _, line := range lines {
			if strings.Contains(line, "Release") && strings.Contains(line, "Pushed") {
				tableWidth = cellWidth(line)
				continue
			}
			if tableWidth == 0 {
				continue
			}
			if strings.Contains(line, "─") {
				ruleCount++
			} else if strings.Contains(line, " · 2w ago") {
				rowCount++
			} else {
				continue
			}
			if got := cellWidth(line); got != tableWidth {
				t.Errorf("width %d: table line is %d cells, header %d: %q", tc.width, got, tableWidth, line)
			}
		}
		if rowCount != 3 || ruleCount != 3 {
			t.Errorf("width %d: got %d rows and %d rules", tc.width, rowCount, ruleCount)
		}
		if want := min(max(baseWidth, computeAvailable(tc.width)), fullWidth); tableWidth != want {
			t.Errorf("width %d: table is %d cells, want %d", tc.width, tableWidth, want)
		}
	}
}
