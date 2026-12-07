package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/gfazioli/octoscope/internal/github"
)

// computeAvailable returns the usable horizontal width for tab body
// content: terminal width minus outerStyle's horizontal padding (2 on
// each side). Falls back to 80 when the first WindowSizeMsg hasn't
// arrived yet, and clamps to 20 so a deliberately narrow window still
// gets a sane minimum.
func computeAvailable(width int) int {
	if width <= 0 {
		return 80
	}
	a := width - 4
	if a < 20 {
		a = 20
	}
	return a
}

// renderTop is everything View paints above the tab body, each block
// ending in a newline. computeTabHeight measures this same string, so
// the height a key scrolls against is the height View paints: when it
// counted the blocks on its own it missed the status and update lines
// and a banner three rows tall hid the bottom of every scrolled view.
func (m Model) renderTop(s *github.Stats, available int) string {
	var b strings.Builder
	b.WriteString(m.renderHeader(available))
	b.WriteString("\n")
	// GitHub's own status (#119), above the update hint because "GitHub
	// is down" outranks "a newer octoscope exists". Renders nothing at
	// all while everything octoscope depends on is operational. Own
	// traffic (#140) shares the slot: see renderStatusGroup.
	if line := m.statusGroup(available); line != "" {
		b.WriteString(line)
		b.WriteString("\n")
	}
	// Update-available notice (v0.19.0): a quiet line under the banner.
	// Suppressed in --public-only so the fixed tape/screenshot geometry
	// never shifts, same discipline as the sponsor splash.
	if m.updateAvailable && !m.client.PublicOnly() {
		b.WriteString(renderUpdateNotice(m.updateLatest, m.updateChannel))
		b.WriteString("\n")
	}
	if s != nil {
		b.WriteString(renderProfileCard(s, available, m.client.PublicOnly()))
		b.WriteString("\n")
	}
	b.WriteString(renderTabBar(m.activeTab, available))
	b.WriteString("\n")
	return b.String()
}

// computeTabHeight returns the vertical room for tab body content,
// after subtracting the always-visible chrome (renderTop, footer) and
// the outerStyle's vertical padding plus a 1-line gap: the same sum
// View makes. Returns 0 when m.height is unknown (signal: no clamp /
// let the terminal scroll fallback). Floors at 6 so even on very short
// terminals we still hand a usable budget to list tabs that paginate.
func computeTabHeight(m Model) int {
	if m.height <= 0 {
		return 0
	}
	available := computeAvailable(m.width)
	topLines := lipgloss.Height(m.renderTop(m.effectiveStats(), available))
	footerLines := lipgloss.Height(renderFooterBar(m))
	h := m.height - topLines - footerLines - 3 // 2 outer padding + 1 gap
	if h < 6 {
		h = 6
	}
	return h
}

// effectiveStats returns m.stats with the public-only filter applied
// when the toggle is on, matching what View renders. Centralised so
// scroll-sync paths and View stay in sync without duplicating the
// branching.
func (m Model) effectiveStats() *github.Stats {
	s := m.stats
	if s != nil && m.client.PublicOnly() {
		s = s.Public()
	}
	return s
}

// syncOverviewViewport rebuilds the Overview viewport's content,
// width, and height from the current model state. Called before
// delegating a key to the viewport in Update so its scroll logic
// (maxYOffset, line clamping) sees the same content the next View
// call will render. The viewport's YOffset is preserved across the
// SetContent so the user's scroll position survives refreshes /
// resizes (clamped automatically by the viewport when the new
// content is shorter than the previous offset).
func syncOverviewViewport(m *Model) {
	if m.stats == nil {
		return
	}
	available := computeAvailable(m.width)
	tabHeight := computeTabHeight(*m)
	if tabHeight <= 0 {
		// No height clamp known yet — render once at a reasonable
		// default so the viewport still has dimensions to scroll
		// against. View() will overwrite this once a WindowSizeMsg
		// arrives.
		tabHeight = 20
	}
	content := m.renderOverviewTab(m.effectiveStats(), available)
	m.overviewVP.Width = available
	m.overviewVP.Height = tabHeight
	m.overviewVP.SetContent(content)
}

// syncActivityViewport mirrors syncOverviewViewport for the Activity
// tab (52-week heatmap + summary). Same shape, different renderer.
// syncWhatsNewViewport mirrors syncOverviewViewport for the What's new
// tab. It needs no stats, so unlike the other two it is safe to call
// before the first fetch returns.
func syncWhatsNewViewport(m *Model) {
	available := computeAvailable(m.width)
	tabHeight := computeTabHeight(*m)
	if tabHeight <= 0 {
		tabHeight = 20
	}
	m.whatsNewVP.Width = available
	m.whatsNewVP.Height = tabHeight
	m.whatsNewVP.SetContent(renderWhatsNewTab(m.version, available, m.clock))
}

func syncActivityViewport(m *Model) {
	if m.stats == nil {
		return
	}
	available := computeAvailable(m.width)
	tabHeight := computeTabHeight(*m)
	if tabHeight <= 0 {
		tabHeight = 20
	}
	content := renderActivityTab(m.effectiveStats(), available)
	m.activityVP.Width = available
	// The Activity tab spends two rows on its sub-tab bar (#71). Subtract
	// them here as well as in the renderer, or the viewport believes it
	// owns two rows it does not and stops two lines short of the end —
	// a bug that looks exactly like "the heatmap has no more content".
	m.activityVP.Height = activityBodyHeight(tabHeight)
	m.activityVP.SetContent(content)
}
