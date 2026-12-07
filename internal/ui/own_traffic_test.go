package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/gfazioli/octoscope/internal/github"
)

// trafficWith stands in the recorder's answer: `failed` GitHub-side
// failures out of `requests`, the first of them `ago` before now.
func trafficWith(requests, failed int, ago time.Duration) func(time.Time) github.OwnTraffic {
	return func(now time.Time) github.OwnTraffic {
		t := github.OwnTraffic{
			Recent: github.TrafficCounts{Requests: requests, ServerErrors: failed},
		}
		t.Session = t.Recent
		if failed > 0 {
			t.FirstProblem = now.Add(-ago)
		}
		return t
	}
}

// answered stands in a status-page answer asked for and received at at.
func answered(m *Model, st *github.ServiceStatus, at time.Time) {
	m.serviceStatus, m.serviceStatusAt, m.serviceStatusAskedAt = st, at, at
}

// The wiring, not the function: the moment own traffic crosses the line,
// the clock tick asks the status page, through the same seam #119's
// tests count.
func TestOwnTrafficAsksTheStatusPage(t *testing.T) {
	var asked int
	restore := serviceStatusCmd
	serviceStatusCmd = func() tea.Cmd { asked++; return nil }
	t.Cleanup(func() { serviceStatusCmd = restore })

	tick := clockTickMsg(time.Now())
	for _, tc := range []struct {
		name   string
		failed int
		setup  func(*Model)
		want   int
	}{
		{"one failure is a blip the retry absorbed", 1, nil, 0},
		{"two failures ask", 2, nil, 1},
		{"an opted-out session never asks", 5, func(m *Model) { m.checkServiceStatus = false }, 0},
		{"public-only never asks", 5, func(m *Model) { m.client.SetPublicOnly(true) }, 0},
		{"an answer still fresh is not asked again", 5, func(m *Model) {
			m.serviceStatus = healthyStatus()
			m.serviceStatusAt = time.Now()
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			m.ownTraffic = trafficWith(40, tc.failed, time.Minute)
			if tc.setup != nil {
				tc.setup(&m)
			}
			asked = 0
			m.Update(tick)
			if asked != tc.want {
				t.Errorf("asked %d times, want %d", asked, tc.want)
			}
		})
	}

	// A burst of ticks while the signal lasts is one request, not one a
	// second: the in-flight flag holds until the answer lands.
	m := newStatusTestModel(t)
	m.ownTraffic = trafficWith(40, 3, time.Minute)
	asked = 0
	var model tea.Model = m
	for i := 0; i < 5; i++ {
		model, _ = model.Update(clockTickMsg(time.Now()))
	}
	if asked != 1 {
		t.Errorf("five ticks asked %d times, want 1", asked)
	}
}

func TestVisibleOwnTrafficGates(t *testing.T) {
	m := newStatusTestModel(t)
	now := time.Now()

	m.ownTraffic = trafficWith(40, ownTrafficThreshold-1, time.Minute)
	if _, on := m.visibleOwnTraffic(now); on {
		t.Error("below the threshold the line is on")
	}
	m.ownTraffic = trafficWith(40, ownTrafficThreshold, time.Minute)
	if _, on := m.visibleOwnTraffic(now); !on {
		t.Error("at the threshold the line is off")
	}
	m.client.SetPublicOnly(true)
	if _, on := m.visibleOwnTraffic(now); on {
		t.Error("public-only shows the line")
	}
}

// Silent means the page was asked after the trouble began and reports
// nothing. An all-clear from before the first failure, a failed fetch
// and an opted-out session all mean nobody can say.
func TestStatusPageSilent(t *testing.T) {
	now := time.Now()
	ot := trafficWith(40, 3, 2*time.Minute)(now)
	for _, tc := range []struct {
		name  string
		setup func(*Model)
		want  bool
	}{
		{"never answered", func(m *Model) {}, false},
		{"answered clean after the first failure", func(m *Model) {
			answered(m, healthyStatus(), now.Add(-time.Minute))
		}, true},
		{"answered clean before the trouble began", func(m *Model) {
			answered(m, healthyStatus(), now.Add(-5*time.Minute))
		}, false},
		{"asked before the trouble, answered after it", func(m *Model) {
			answered(m, healthyStatus(), now.Add(-time.Minute))
			m.serviceStatusAskedAt = now.Add(-3 * time.Minute)
		}, false},
		{"an incident still open, its components operational again", func(m *Model) {
			st := healthyStatus()
			st.Incidents = []github.ServiceIncident{{Name: "Incident with API Requests", Status: "monitoring"}}
			answered(m, st, now.Add(-time.Minute))
		}, false},
		{"the fetch failed", func(m *Model) {
			answered(m, nil, now.Add(-time.Minute))
		}, false},
		{"opted out", func(m *Model) {
			m.checkServiceStatus = false
			answered(m, healthyStatus(), now.Add(-time.Minute))
		}, false},
		{"an incident", func(m *Model) {
			answered(m, impairedStatus(), now.Add(-time.Minute))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			tc.setup(&m)
			if got := m.statusPageSilent(ot, now); got != tc.want {
				t.Errorf("statusPageSilent = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOwnTrafficSpan(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago  time.Duration
		long bool
		want string
	}{
		{20 * time.Second, false, "in the last minute"},
		{time.Minute, false, "in the last minute"},
		{4*time.Minute + 10*time.Second, false, "in the last 5 min"},
		{4*time.Minute + 10*time.Second, true, "in the last 5 minutes"},
		{3 * time.Minute, true, "in the last 3 minutes"},
		{12 * time.Minute, false, "in the last 10 min"},
		{-time.Second, false, "in the last minute"}, // the model's clock a tick behind
	} {
		if got := ownTrafficSpan(now.Add(-tc.ago), now, tc.long); got != tc.want {
			t.Errorf("span(%v ago, long=%v) = %q, want %q", tc.ago, tc.long, got, tc.want)
		}
	}
}

// The dashboard through View, in each state the status page can be in:
// one ⚠ for the group, the sentence where the design puts it, and the
// note only when the page was asked and is silent.
func TestDashboardShowsOwnTrafficInEachState(t *testing.T) {
	const sentence = "GitHub answered 3 of your last 41 requests with a server error in the last 5 min"
	for _, tc := range []struct {
		name    string
		setup   func(*Model)
		inOrder []string
		absent  []string
	}{
		{"unknown: the page not answered", func(m *Model) {},
			[]string{"⚠ " + sentence},
			[]string{ownTrafficStatusNote, "GitHub reports"}},
		{"silent: asked after the trouble began", func(m *Model) {
			answered(m, healthyStatus(), m.clock)
		}, []string{"⚠ " + sentence, ownTrafficStatusNote},
			[]string{"GitHub reports"}},
		{"impaired: one group under the banner's glyph", func(m *Model) {
			answered(m, impairedStatus(), m.clock)
		}, []string{"⚠ GitHub reports Pull Requests partially down", sentence, "Incident with Actions and Pull Requests"},
			[]string{ownTrafficStatusNote}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			m.activeTab = TabOverview
			m.clock = time.Now()
			m.ownTraffic = trafficWith(41, 3, 4*time.Minute+10*time.Second)
			tc.setup(&m)
			out := ansi.Strip(m.View())
			at := 0
			for _, want := range tc.inOrder {
				i := strings.Index(out[at:], want)
				if i < 0 {
					t.Fatalf("missing, or out of order: %q\n%s", want, out)
				}
				at += i + len(want)
			}
			for _, not := range tc.absent {
				if strings.Contains(out, not) {
					t.Errorf("should not show %q:\n%s", not, out)
				}
			}
			// The Overview's "Issues Authored" card wears a ⚠ of its own,
			// so count the glyph where it opens a line about GitHub.
			if n := strings.Count(out, "⚠ GitHub"); n != 1 {
				t.Errorf("%d warning rows, want one for the group:\n%s", n, out)
			}
		})
	}

	// Under the threshold, the dashboard is exactly what it was.
	m := newStatusTestModel(t)
	m.activeTab = TabOverview
	m.clock = time.Now()
	m.ownTraffic = trafficWith(41, 1, time.Minute)
	if out := ansi.Strip(m.View()); strings.Contains(out, "GitHub answered") || strings.Contains(out, "⚠ GitHub") {
		t.Errorf("one failure put something on screen:\n%s", out)
	}
}

// Every row of the group stays inside the width, and every row after the
// first of each block hangs two columns in.
func TestStatusGroupHangsAndWraps(t *testing.T) {
	sentence := "GitHub failed 6 of your last 128 requests in the last 10 min (3 server errors, 2 resets, 1 throttled)"
	for _, width := range []int{20, 40, 60, 100} {
		for name, out := range map[string]string{
			"impaired": renderStatusGroup(impairedStatus(), sentence, false, width),
			"silent":   renderStatusGroup(nil, sentence, true, width),
		} {
			plain := ansi.Strip(out)
			rows := strings.Split(plain, "\n")
			if width <= 60 && len(rows) < 2 {
				t.Errorf("%s at %d: %d row, want the sentence wrapped", name, width, len(rows))
			}
			// Wrapping moves words, never drops them.
			flat := strings.Join(strings.Fields(plain), " ")
			if !strings.Contains(flat, sentence) {
				t.Errorf("%s at %d: the sentence lost in wrapping:\n%s", name, width, plain)
			}
			if name == "silent" && !strings.Contains(flat, ownTrafficStatusNote) {
				t.Errorf("silent at %d: the status note lost in wrapping:\n%s", width, plain)
			}
			for i, row := range rows {
				if w := ansi.StringWidth(row); w > width {
					t.Errorf("%s at %d: row %d is %d columns: %q", name, width, i, w, row)
				}
				if i > 0 && !strings.HasPrefix(row, "  ") {
					t.Errorf("%s at %d: row %d falls back to the left edge: %q", name, width, i, row)
				}
			}
		}
	}
	if got := renderStatusGroup(nil, "", true, 100); got != "" {
		t.Errorf("nothing to say rendered %q", got)
	}
}

// The error screen's one block, per status page and per failure.
func TestErrorScreenNote(t *testing.T) {
	const sentence = "GitHub answered 5 of your last 8 requests with a server error in the last minute"
	for _, tc := range []struct {
		name   string
		reason github.FetchErrorReason
		setup  func(*Model)
		want   string
	}{
		{"server error, page unknown", github.ReasonServer, func(m *Model) {},
			"⚠ Not your connection — " + sentence + "."},
		{"server error, page silent", github.ReasonServer, func(m *Model) {
			answered(m, healthyStatus(), m.clock)
		}, "⚠ Not your connection — " + sentence + ". " + ownTrafficStatusNote + "."},
		{"network error: no lead that contradicts the title", github.ReasonNetwork, func(m *Model) {},
			"⚠ " + sentence + "."},
		{"server error, but a request in the window got no answer", github.ReasonServer, func(m *Model) {
			base := m.ownTraffic
			m.ownTraffic = func(now time.Time) github.OwnTraffic {
				t := base(now)
				t.Recent.NoAnswer = 1
				return t
			}
		}, "⚠ " + sentence + "."},
		{"incident: the count goes in as evidence", github.ReasonServer, func(m *Model) {
			answered(m, impairedStatus(), m.clock)
		}, "⚠ Very likely not octoscope — GitHub reports Pull Requests partially down, API Requests degraded right now, which affects the PRs tab and everything octoscope shows. " +
			sentence + ". Incident with Actions and Pull Requests · investigating · https://stspg.io/abc123"},
		{"a rejected token gets no block", github.ReasonAuth, func(m *Model) {}, ""},
		{"a secondary limit gets no block", github.ReasonRateLimitSecondary, func(m *Model) {}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			m.clock = time.Now()
			m.errReason = tc.reason
			m.ownTraffic = trafficWith(8, 5, 30*time.Second)
			tc.setup(&m)
			if got := m.errorScreenNote(); got != tc.want {
				t.Errorf("errorScreenNote =\n  %q\nwant\n  %q", got, tc.want)
			}
		})
	}
}

// And through View: the error screen carries the block, once.
func TestErrorScreenCarriesOwnTraffic(t *testing.T) {
	m := newStatusTestModel(t)
	m.stats = nil
	m.loading = false
	m.clock = time.Now()
	m.err = &github.FetchError{Reason: github.ReasonServer, Err: errServerForTest}
	m.errReason = github.ReasonServer
	m.ownTraffic = trafficWith(3, 3, 20*time.Second)
	out := ansi.Strip(m.View())
	for _, want := range []string{"GitHub had a hiccup", "Not your connection", "GitHub answered 3 of your last 3 requests"} {
		if !strings.Contains(out, want) {
			t.Errorf("error screen is missing %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "⚠"); n != 1 {
		t.Errorf("%d warning glyphs on the error screen, want 1:\n%s", n, out)
	}
}

// The status command stamps when it asked before the request leaves, and
// Update keeps that stamp: an answer asked for before the first failure
// cannot make the page "silent" about it, however late it lands.
func TestStatusAnswerKeepsWhenItWasAsked(t *testing.T) {
	var calledAt time.Time
	msg := statusFetchCmd(func(context.Context) (*github.ServiceStatus, error) {
		calledAt = time.Now()
		time.Sleep(5 * time.Millisecond)
		return healthyStatus(), nil
	})().(serviceStatusMsg)
	if msg.askedAt.IsZero() || msg.askedAt.After(calledAt) {
		t.Fatalf("askedAt = %v, want a stamp at or before the fetch began (%v)", msg.askedAt, calledAt)
	}

	now := time.Now()
	ot := trafficWith(40, 3, time.Minute)(now)
	for _, tc := range []struct {
		name  string
		asked time.Time
		want  bool
	}{
		{"asked before the first failure", now.Add(-2 * time.Minute), false},
		{"asked after it", now.Add(-30 * time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			updated, _ := m.Update(serviceStatusMsg{st: healthyStatus(), askedAt: tc.asked})
			if got := updated.(Model).statusPageSilent(ot, now); got != tc.want {
				t.Errorf("statusPageSilent = %v, want %v", got, tc.want)
			}
		})
	}
}
