package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A scrolled tab reaches its last line whatever stands between the banner
// and the profile card. The keys scroll against computeTabHeight and View
// paints its own sum; when the first left out the status and update lines,
// a banner three rows tall hid the last rows of every scrolled view.
func TestScrollReachesTheEndUnderEveryBanner(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Model)
	}{
		{"no banner", func(*Model) {}},
		{"update notice", func(m *Model) {
			m.updateAvailable, m.updateLatest = true, "9.9.9"
		}},
		{"incident, own traffic and update notice", func(m *Model) {
			answered(m, impairedStatus(), time.Now())
			m.ownTraffic = trafficWith(41, 3, time.Minute)
			m.updateAvailable, m.updateLatest = true, "9.9.9"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStatusTestModel(t)
			m.version = "0.42.0"
			m.activeTab = TabWhatsNew
			m.clock = time.Now()
			m.width, m.height = 70, 34
			tc.setup(&m)

			content := ansi.Strip(renderWhatsNewTab(m.version, computeAvailable(m.width), m.clock))
			lines := strings.Split(strings.TrimRight(content, "\n "), "\n")
			last := strings.TrimSpace(lines[len(lines)-1])
			if len(lines) <= computeTabHeight(m) {
				t.Fatalf("the fixture fits in %d rows; it must scroll", computeTabHeight(m))
			}

			var model tea.Model = m
			for i := 0; i < 20; i++ {
				model, _ = model.Update(tea.KeyMsg{Type: tea.KeyPgDown})
			}
			out := ansi.Strip(model.View())
			if !strings.Contains(out, last) {
				t.Errorf("scrolled to the end, the last line %q is not on screen:\n%s", last, out)
			}
		})
	}
}
