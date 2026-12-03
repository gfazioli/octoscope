package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/gfazioli/octoscope/internal/auth"
	"github.com/gfazioli/octoscope/internal/github"
	"github.com/gfazioli/octoscope/internal/update"
)

// View renders the current model. Layout for v0.3.0:
//
//  1. Banner (app name + version, accent-bordered top-left)
//  2. Profile card (bordered box: name · login · bio · meta)
//  3. Tab bar (Overview · Repos · PRs · Issues · Activity)
//  4. Tab content — Overview shows the four stat sections, Activity
//     shows the contribution heatmap, the rest are placeholders.
//  5. Footer bar (hotkeys left, freshness + version right, anchored
//     to the bottom of the terminal when there's room)
//
// The whole output is wrapped in outerStyle so content has breathing
// room from the terminal edges.
func (m Model) View() string {
	// Sponsor splash is the topmost surface: while open, Update routes
	// every key (except ctrl+c) to it, so it MUST be painted whenever
	// open — including over the loading / error screens below, which
	// otherwise early-return before the modal switch and leave the
	// splash open-in-Update but invisible-in-View (keys vanish into
	// ghost UI). Once stats arrive the splash renders with the full
	// chrome via the modal switch instead (profile + tab bar pinned).
	//
	// Every screen before the first dashboard paint is headed by the
	// launch mascot (mascot.go) instead of the banner, and carries the
	// loading line beside it while the first fetch runs — including
	// under the splash, which opens on every launch by default and
	// would otherwise hide that anything is loading at all.
	if m.sponsor.IsOpen() && m.stats == nil {
		available := computeAvailable(m.width)
		return outerStyle.Render(
			m.renderLaunchHeader(available, m.launchStatus()) + "\n\n" + m.sponsor.View(available),
		)
	}
	if m.help.IsOpen() && m.stats == nil {
		available := computeAvailable(m.width)
		return outerStyle.Render(
			m.renderLaunchHeader(available, m.launchStatus()) + "\n\n" + m.help.View(available),
		)
	}
	// Same pre-stats guard for the rate-limit panel: `%` during the
	// first load must render the panel, not leave its keys routed
	// into an invisible modal under the loading screen.
	if m.rateLimits.IsOpen() && m.stats == nil {
		available := computeAvailable(m.width)
		return outerStyle.Render(
			m.renderLaunchHeader(available, m.launchStatus()) + "\n\n" + m.rateLimits.View(available),
		)
	}

	// Loading / error states are rendered without the full dashboard
	// chrome so the user isn't staring at an empty profile card.
	if m.loading && m.stats == nil {
		// Drive the spinner from the same Tick that the footer
		// already uses during refreshes — Init() kicked it off, so
		// it's animating through this branch too. Without this the
		// first-paint screen sits silent for ~1s while the GraphQL
		// fetch is in flight. The spinner line sits beside the mascot,
		// which advances on the same ticks.
		return outerStyle.Render(
			m.renderLaunchHeader(computeAvailable(m.width), m.launchStatus()) + "\n\n" +
				keyHints("q", "quit"),
		)
	}
	if m.failedWithoutDashboard() {
		title, detail := fetchErrorMessage(m.errReason, m.err, m.lastRateLimit, m.client.TokenSource())
		body := errorStyle.Render(title) + "\n" +
			mutedStyle.Width(computeAvailable(m.width)).Render(detail)
		// The higher-value half of #119, as its own warn-styled block
		// rather than a sentence tacked onto the generic advice: at the
		// moment the user is deciding whether octoscope is broken, "this
		// is not octoscope" is the line worth reading first. Adds
		// nothing at all when GitHub is healthy, so the existing message
		// is left exactly as it was.
		// Own traffic's count (#140) joins it in the same block.
		if note := m.errorScreenNote(); note != "" {
			body += "\n\n" + warnStyle.Width(computeAvailable(m.width)).Render(note)
		}
		return outerStyle.Render(
			m.renderLaunchHeader(computeAvailable(m.width), "") + "\n\n" + body + "\n\n" +
				keyHints("r", "retry", "q", "quit"),
		)
	}

	var b strings.Builder
	// Apply the public-only filter at render time so toggling the
	// flag in the settings panel reflects instantly across every tab,
	// counter and language bar — no refetch round trip required. The
	// underlying m.stats stays untouched so flipping the flag back
	// off just stops calling Public() and the full dataset is
	// available again immediately.
	s := m.stats
	if s != nil && m.client.PublicOnly() {
		s = s.Public()
	}

	// Usable content width = terminal minus outerStyle's horizontal
	// padding (2 chars on each side). Fall back to 80 only when the
	// first WindowSizeMsg hasn't arrived yet (m.width == 0); a genuinely
	// narrow terminal still gets its real width so content doesn't
	// overflow past the visible edge.
	available := m.width - 4
	if m.width <= 0 {
		available = 80
	} else if available < 20 {
		available = 20
	}

	b.WriteString(m.renderHeader(available))
	b.WriteString("\n")
	// Update-available notice (v0.19.0): a quiet line under the banner.
	// Suppressed in --public-only so the fixed tape/screenshot geometry
	// never shifts, same discipline as the sponsor splash.
	// GitHub's own status (#119), above the update hint because "GitHub
	// is down" outranks "a newer octoscope exists". Renders nothing at
	// all while everything octoscope depends on is operational. Own
	// traffic (#140) shares the slot: see renderStatusGroup.
	if line := m.statusGroup(available); line != "" {
		b.WriteString(line)
		b.WriteString("\n")
	}
	if m.updateAvailable && !m.client.PublicOnly() {
		b.WriteString(renderUpdateNotice(m.updateLatest, m.updateChannel))
		b.WriteString("\n")
	}
	b.WriteString(renderProfileCard(s, available, m.client.PublicOnly()))
	b.WriteString("\n")
	b.WriteString(renderTabBar(m.activeTab, available))
	b.WriteString("\n")

	// Vertical budget for the tab body. The banner, profile card and
	// tab bar stay pinned; anything that scrolls (only Repos today)
	// confines itself to this height so the header doesn't get pushed
	// off the top of the terminal. Falls back to 0 (signal: no limit)
	// when m.height isn't known yet.
	tabHeight := 0
	if m.height > 0 {
		footerLines := lipgloss.Height(renderFooterBar(m))
		topLines := lipgloss.Height(b.String())
		tabHeight = m.height - topLines - footerLines - 3 // 2 outer padding + 1 gap
		if tabHeight < 6 {
			tabHeight = 6
		}
	}

	// Modals + drill-in views all hijack the tab content area
	// while open. Banner, profile, tab bar and footer stay
	// visible — only the body swaps. Cleaner than a true overlay
	// (no Z-order in Lipgloss) and the user can still see what
	// tab they were on by glancing up.
	//
	// Priority order MUST match the Update dispatcher in model.go
	// (sponsor splash ▸ help overlay ▸ rate-limit panel ▸ settings ▸
	// action menu ▸ repo detail ▸ PR detail ▸ issue detail ▸ scan):
	// if Update routes a key to one modal but View renders a
	// different one, the user types into ghost UI. The "open one
	// closes the others" mutation in the *DetailMsg / *ScanMsg
	// handlers makes co-occurrence rare in practice, but the priority
	// is the load-bearing invariant — keep aligned.
	switch {
	case m.sponsor.IsOpen():
		b.WriteString(m.sponsor.View(available))
	case m.help.IsOpen():
		b.WriteString(m.help.View(available))
	case m.rateLimits.IsOpen():
		b.WriteString(m.rateLimits.View(available))
	case m.settings.IsOpen():
		b.WriteString(m.settings.View(available))
	case m.actionMenu.IsOpen():
		b.WriteString(m.actionMenu.View(available))
	case m.repoDetail.IsOpen():
		b.WriteString(m.repoDetail.View(available, tabHeight))
	case m.prDetail.IsOpen():
		b.WriteString(m.prDetail.View(available, tabHeight))
	case m.gistDetail.IsOpen():
		b.WriteString(m.gistDetail.View(available, tabHeight))
	case m.issueDetail.IsOpen():
		b.WriteString(m.issueDetail.View(available, tabHeight))
	case m.scan.IsOpen():
		b.WriteString(m.scan.View(available, tabHeight))
	default:
		switch m.activeTab {
		case TabOverview:
			b.WriteString(m.renderOverviewScrolled(s, available, tabHeight))
		case TabRepos:
			b.WriteString(m.repos.renderReposTab(s, available, tabHeight, m.pinned))
		case TabPRs:
			b.WriteString(m.prs.renderPRsTab(s, available, tabHeight))
		case TabIssues:
			b.WriteString(m.issues.renderIssuesTab(s, available, tabHeight, m.pinnedIssues))
		case TabGists:
			b.WriteString(m.gists.renderGistsTab(s, available, tabHeight))
		case TabInbox:
			b.WriteString(m.inbox.renderInboxTab(
				m.inboxAvailable(), m.client.PublicOnly(), available, tabHeight))
		case TabActivity:
			b.WriteString(m.renderActivityScrolled(s, available, tabHeight))
		case TabWhatsNew:
			b.WriteString(m.renderWhatsNewScrolled(available, tabHeight))
		default:
			b.WriteString(renderComingSoonTab(m.activeTab))
		}
	}

	body := b.String()
	footer := renderFooterBar(m)

	// Anchor the footer to the bottom of the terminal when we have
	// more vertical room than the content needs. Falls back to a
	// plain blank line if the window is too small (or height is
	// unknown — first paint before WindowSizeMsg arrives).
	return outerStyle.Render(stackWithBottomFooter(body, footer, m.height))
}

// renderOverviewScrolled wraps renderOverviewTab in the Overview
// viewport so vertical overflow becomes scrollable instead of clipped
// off the top of the terminal. The viewport's YOffset is preserved
// from the model (advanced by Update when the user presses
// up/down/pgup/pgdn/space/u/d); we just feed it the freshly-rendered
// content + current dimensions every paint, since either could have
// changed between the last keystroke and this View (resize, refresh,
// public-only toggle, theme switch).
func (m Model) renderOverviewScrolled(s *github.Stats, available, tabHeight int) string {
	content := m.renderOverviewTab(s, available)
	if tabHeight <= 0 {
		// Height unknown (first paint before WindowSizeMsg) — render
		// inline and let the terminal decide; matches the pre-scroll
		// behaviour so we never get worse on first frame.
		return content
	}
	vp := m.overviewVP
	vp.Width = available
	vp.Height = tabHeight
	vp.SetContent(content)
	return vp.View()
}

// renderWhatsNewScrolled wraps the What's new body in its viewport so a
// long entry scrolls instead of pushing the banner, profile card and tab
// bar off the top of the terminal with no way to get them back.
//
// That is what 0.30.0 shipped: renderWhatsNewTab took a width and no
// height, so it could neither clip nor scroll, and its entry rendered 57
// lines against a tab budget of roughly 24. The entry was also longer
// than the instruction above the map asks for, which is fixed too — but
// the shorter entry only makes the overflow less likely, and a short
// terminal reaches it either way.
func (m Model) renderWhatsNewScrolled(available, tabHeight int) string {
	content := renderWhatsNewTab(m.version, available, m.clock)
	if tabHeight <= 0 {
		// Height unknown (first paint before WindowSizeMsg) — render
		// inline, same as the Overview tab.
		return content
	}
	vp := m.whatsNewVP
	vp.Width = available
	vp.Height = tabHeight
	vp.SetContent(content)
	return vp.View()
}

// renderActivityScrolled draws the Activity tab: the sub-tab bar, then
// whichever half is selected (#71).
//
// The bar is outside the viewport on purpose — scrolling the heatmap must
// not scroll the navigation away from under the user — so the body gets
// tabHeight minus the bar, via the shared activityBodyHeight so this and
// syncActivityViewport cannot drift apart.
//
// The 52-week heatmap + summary line is the static-content half, and the
// one vulnerable to vertical clipping on short windows; the feed does its
// own row budgeting and takes the height as a number rather than a
// viewport.
func (m Model) renderActivityScrolled(s *github.Stats, available, tabHeight int) string {
	bar := renderActivitySubTabs(m.activitySub, available)
	body := activityBodyHeight(tabHeight)

	if m.activitySub == ActivitySubFeed {
		return bar + "\n\n" + m.feed.renderFeed(available, body, m.client.PublicOnly())
	}

	content := renderActivityTab(s, available)
	if body <= 0 {
		return bar + "\n\n" + content
	}
	vp := m.activityVP
	vp.Width = available
	vp.Height = body
	vp.SetContent(content)
	return bar + "\n\n" + vp.View()
}

// renderOverviewTab is the v0.2.0 dashboard body: Social, Activity,
// Operational, Network. Lifted verbatim into its own function so the
// tab switch in View stays declarative.
func (m Model) renderOverviewTab(s *github.Stats, available int) string {
	var b strings.Builder
	b.WriteString(renderSection("Social", m.renderSocial(s, available)) + "\n")
	b.WriteString(renderSection("Activity", m.renderActivity(s, available)) + "\n")
	b.WriteString(renderSection("Operational", m.renderOperational(s, available)) + "\n")
	if sponsors := renderSponsors(s, available); sponsors != "" {
		b.WriteString(renderSection("Sponsors", sponsors) + "\n")
	}
	b.WriteString(renderSection("Network", renderNetwork(s, available)))
	return b.String()
}

// renderComingSoonTab draws a muted placeholder for tabs that aren't
// implemented yet. Keeps the tab bar navigable end-to-end so users can
// see what's planned rather than hitting dead ends.
func renderComingSoonTab(tab Tab) string {
	return mutedStyle.Render(fmt.Sprintf("%s — coming soon.", tabLabels[tab]))
}

// renderTabBar draws the single-line tab bar plus a faint rule below
// it. The active tab is accent-bold with a leading "▸" marker so the
// selection reads even on terminals that drop SGR bold.
func renderTabBar(active Tab, available int) string {
	parts := make([]string, 0, tabCount)
	for i, label := range tabLabels {
		if Tab(i) == active {
			parts = append(parts, activeTabStyle.Render("▸ "+label))
		} else {
			parts = append(parts, inactiveTabStyle.Render(label))
		}
	}
	sep := inactiveTabStyle.Render("  ·  ")
	bar := strings.Join(parts, sep)

	ruleW := available
	if ruleW < 1 {
		ruleW = 1
	}
	rule := tabRuleStyle.Render(strings.Repeat("─", ruleW))
	return bar + "\n" + rule
}

// tokensSettingsURL is where a PAT is inspected / regenerated. Shown
// verbatim (not OSC 8-wrapped): the detail line word-wraps through
// lipgloss and a hyperlink escape split across wrapped lines would
// break — terminals auto-link the plain text anyway.
const tokensSettingsURL = "https://github.com/settings/tokens"

// fetchErrorMessage maps a classified fetch failure to a clean, human
// title + one-line detail for the full-screen error view. It never
// surfaces the raw transport error: for a 5xx that's a multi-line HTML
// body ("502 Bad Gateway <html>…") that reads like the app crashed.
// The auth cases tailor the fix to where the token came from (src)
// and never echo the token or the raw error body.
func fetchErrorMessage(reason github.FetchErrorReason, err error, rl *github.RateLimit, src auth.Source) (title, detail string) {
	switch reason {
	case github.ReasonServer:
		return "GitHub had a hiccup",
			"GitHub's API returned a temporary error (often a 502 on a busy account). octoscope already retried a few times — it usually clears in a moment. Press r to try again."
	case github.ReasonRateLimitPrimary:
		if rl != nil && !rl.ResetAt.IsZero() {
			return "Rate limited", "You've used your GitHub API budget — it resets in " + roundUntil(rl.ResetAt) + ". Press r after that."
		}
		return "Rate limited", "You've used your GitHub API budget for now — try again shortly with r."
	case github.ReasonRateLimitSecondary:
		return "Rate limited", "GitHub's secondary rate limit kicked in — wait a few seconds, then press r."
	case github.ReasonAuth:
		switch src {
		case auth.SourceEnv:
			return "Token expired or revoked",
				"GitHub rejected the token in $GITHUB_TOKEN — it has likely expired or been revoked. Generate a new one at " + tokensSettingsURL + ", update the variable, then press r."
		case auth.SourceGHCLI:
			return "GitHub CLI login expired",
				"GitHub rejected the token from the gh CLI — the login has likely expired or been revoked. Run `gh auth refresh` (or `gh auth login`), then press r."
		default:
			return "Authentication failed",
				"GitHub rejected the request. Set $GITHUB_TOKEN or run `gh auth login`, then press r."
		}
	case github.ReasonAuthScope:
		// Only claim "missing scope" when the API actually named one.
		// The same reason also covers permission failures (fine-grained
		// PAT limits, admin-rights requirements) where regenerating a
		// classic token with more scopes would be the wrong advice.
		if scopes := github.MissingScopes(err); len(scopes) > 0 {
			return "Token missing a scope",
				"The token was accepted but is missing a scope this data needs (" + strings.Join(scopes, ", ") + "). Regenerate it with the extra scope at " + tokensSettingsURL + ", then press r."
		}
		return "Missing permission",
			"GitHub accepted the token but denied access — a fine-grained token may need a broader permission, or your account may lack access to the resource. Review the token at " + tokensSettingsURL + " or check your access, then press r."
	case github.ReasonNetwork:
		return "Network error", "Couldn't reach GitHub (network issue or timeout). Check your connection and press r."
	default:
		return "Could not fetch stats", cleanErr(err)
	}
}

// cleanErr trims a raw transport error to a single short line, dropping
// any embedded HTML body so the error screen never shows markup.
func cleanErr(err error) string {
	if err == nil {
		return "unexpected error"
	}
	// The transport / 5xx error is effectively GitHub-sourced and gets
	// rendered to the terminal here, so strip ANSI / C0 control sequences
	// first (an HTML 5xx body or a hostile proxy could smuggle escapes
	// that hijack the cursor / clipboard). Same boundary contract as the
	// Stats fields; render-layer defense in depth like sanitizeBody.
	s := github.Sanitize(err.Error())
	// Drop an embedded HTML body / multi-line tail. i >= 0 (not > 0) so a
	// string that STARTS with markup is reduced, not left raw.
	for _, cut := range []string{" body:", "\n", "<"} {
		if i := strings.Index(s, cut); i >= 0 {
			s = s[:i]
		}
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "unexpected error from GitHub"
	}
	// truncate (repos.go) is rune/cell-aware and appends the ellipsis —
	// keeps the no-garbled-output invariant the rest of the UI holds.
	return truncate(s, 140)
}

// roundUntil formats the time until t as a coarse, human-readable
// duration ("5m", "1h 5m") for the rate-limit error message — not Go's
// raw "1h5m0s" form.
func roundUntil(t time.Time) string {
	d := time.Until(t)
	if d < time.Minute {
		return "under a minute"
	}
	d = d.Round(time.Minute)
	h := d / time.Hour
	m := (d % time.Hour) / time.Minute
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case h > 0:
		return fmt.Sprintf("%dh", h)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

// renderBanner draws the app identity at the top: a rounded box with
// a crosshair glyph + app name + version. The glyph (⌖ U+2316
// POSITION INDICATOR) evokes the target-scope design of the logo
// without fighting the terminal's cell aspect ratio — a multi-line
// ASCII octagon comes out vertically stretched on any font.
func renderBanner(version string) string {
	cyan := lipgloss.NewStyle().Foreground(colValue)
	content := cyan.Render("⌖") + "  " + boldStyle.Foreground(colAccent).Render("octoscope")
	if version != "" {
		content += mutedStyle.Render("  " + version)
	}
	if isFestive() {
		return festiveBanner(content)
	}
	return bannerStyle.Render(content)
}

// renderUpdateNotice is the one-line "a newer octoscope is out" hint
// shown under the banner when the update check (v0.19.0) found a newer
// release. Deliberately quiet: the version in valueStyle to catch the
// eye, the suggested upgrade command in muted. octoscope never
// self-updates — this only tells the user how. The caller suppresses it
// under --public-only so screenshots / tapes stay on the fixed geometry.
func renderUpdateNotice(latest string, ch update.Channel) string {
	return valueStyle.Render("↑ octoscope "+latest+" available") +
		mutedStyle.Render("  ·  "+update.UpgradeCommand(ch))
}

// renderProfileCard renders the user's profile (name/login/pronouns,
// bio, company/location/website/age) inside a bordered box so it
// reads as the subject of the dashboard. The card's outer width tracks
// `available` so the border always hugs the terminal's right edge,
// and bio + meta wrap to multiple lines instead of overflowing.
func renderProfileCard(s *github.Stats, available int, publicOnly bool) string {
	var lines []string

	// Inner width = available minus border (2) and horizontal padding (4).
	inner := available - 6
	if inner < 20 {
		inner = 20
	}
	wrap := lipgloss.NewStyle().Width(inner)

	// First line: name · @login · pronouns · auth badge
	name := s.Name
	if name == "" {
		name = s.Login
	}
	parts := []string{boldStyle.Render(name), mutedStyle.Render("@" + s.Login)}
	if s.Pronouns != "" {
		parts = append(parts, mutedStyle.Render("· ")+s.Pronouns)
	}
	parts = append(parts, authBadge(s.Authenticated))
	if publicOnly {
		// "◐" — half-filled circle, semantically "showing only part
		// of the picture". Yellow rather than red: this is a safer
		// mode the user has opted into, not an error.
		parts = append(parts, warnStyle.Render("◐ public-only"))
	}
	lines = append(lines, wrap.Render(strings.Join(parts, "  ")))

	if s.Bio != "" {
		lines = append(lines, wrap.Render(s.Bio))
	}

	if meta := renderMetaRow(s, inner); meta != "" {
		lines = append(lines, meta)
	}

	// lipgloss' Width sets the total block size (border + padding
	// included). We pass `available - 1` so the right border sits
	// exactly under the last cell of the tab rule below — matching
	// `available` renders the border one cell past the rule on most
	// terminals. The inner wrap above already caps each line at
	// `inner` = available - 6 so content can't overflow.
	return profileCardStyle.Width(available - 1).Render(strings.Join(lines, "\n"))
}

// stackWithBottomFooter places `body` at the top and `footer` at the
// bottom of a box of `height` lines (when height > body+footer).
// When we don't know the height yet, renders body + blank line +
// footer inline.
func stackWithBottomFooter(body, footer string, height int) string {
	if height <= 0 {
		return body + "\n\n" + footer
	}
	// outerStyle adds 2 lines of vertical padding (top + bottom); the
	// terminal gives us m.height total, so the content area is
	// height - 2.
	available := height - 2
	bodyLines := lipgloss.Height(body)
	footerLines := lipgloss.Height(footer)
	gap := available - bodyLines - footerLines
	if gap < 1 {
		gap = 1
	}
	return body + strings.Repeat("\n", gap) + footer
}

// ---------- Section scaffolding ----------

// renderSection wraps a body with a small colored title above it. Keeps
// visual hierarchy consistent without resorting to heavy borders (which
// gobble horizontal space on narrow terminals).
func renderSection(title, body string) string {
	return sectionTitleStyle.Render(title) + "\n" + body
}

// ---------- Profile bits ----------

func authBadge(authenticated bool) string {
	if authenticated {
		return okStyle.Render("● authenticated")
	}
	return warnStyle.Render("● unauthenticated")
}

// renderMetaRow renders company, location, website, and member years
// on one or more lines, packing greedily so the visible width stays
// within `width`. Only non-empty fields show up.
func renderMetaRow(s *github.Stats, width int) string {
	var parts []string
	if s.Company != "" {
		parts = append(parts, mutedStyle.Render("🏢")+" "+s.Company)
	}
	if s.Location != "" {
		parts = append(parts, mutedStyle.Render("📍")+" "+s.Location)
	}
	if s.WebsiteURL != "" {
		parts = append(parts, mutedStyle.Render("🔗")+" "+s.WebsiteURL)
	}
	if !s.CreatedAt.IsZero() {
		years := time.Since(s.CreatedAt).Hours() / 24 / 365
		parts = append(parts, mutedStyle.Render(fmt.Sprintf("⏱ %.0f years on GitHub", years)))
	}
	if len(parts) == 0 {
		return ""
	}
	return packLines(parts, "   ", width)
}

// packLines concatenates items with `sep`, wrapping to a new line when
// the next item would exceed `width`. Width is measured via
// lipgloss.Width so ANSI escape sequences don't inflate the count.
// When `width <= 0` (unknown terminal), falls back to a single line.
func packLines(items []string, sep string, width int) string {
	if len(items) == 0 {
		return ""
	}
	if width <= 0 {
		return strings.Join(items, sep)
	}
	sepW := lipgloss.Width(sep)
	var lines []string
	var cur string
	var curW int
	for _, it := range items {
		itW := lipgloss.Width(it)
		if cur == "" {
			cur = it
			curW = itW
			continue
		}
		if curW+sepW+itW > width {
			lines = append(lines, cur)
			cur = it
			curW = itW
			continue
		}
		cur += sep + it
		curW += sepW + itW
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return strings.Join(lines, "\n")
}

// ---------- Stat sections ----------

func (m Model) renderSocial(s *github.Stats, available int) string {
	specs := []cardSpec{
		{id: "followers", icon: "●", label: "Followers", short: "Followers", value: s.Followers},
		{id: "following", icon: "○", label: "Following", short: "Following", value: s.Following},
		{id: "stars", icon: "★", label: "Stars Received", short: "Stars", value: s.TotalStars},
	}
	// When the user owns forks that contribute stars, the all-inclusive
	// total earns its own card so the dashboard reconciles with
	// counters (github-readme-stats and similar) that don't filter
	// forks out — without inflating the headline "Stars Received"
	// which remains "stars on stuff you authored".
	if s.TotalStarsWithForks > s.TotalStars {
		specs = append(specs, cardSpec{
			id: "stars_with_forks", icon: "★", label: "Stars + Forks",
			short: "+Forks", value: s.TotalStarsWithForks,
		})
	}
	// Sponsorship counts (#72), added only when there is any — see
	// sponsorCards. Being cards is what gets them the pulse on a change,
	// which for a new sponsor is the point.
	specs = append(specs, sponsorCards(s)...)
	return renderCardRow(available, m.compact, m.pulseMap, specs)
}

func (m Model) renderActivity(s *github.Stats, available int) string {
	row := renderCardRow(available, m.compact, m.pulseMap, []cardSpec{
		{id: "prs_authored", icon: "⎇", label: "PRs Authored", short: "PRs", value: s.PRsTotal},
		{id: "prs_merged", icon: "✓", label: "PRs Merged", short: "Merged", value: s.PRsMerged},
		{id: "issues_authored", icon: "⚠", label: "Issues Authored", short: "Issues", value: s.IssuesAuthored},
		{id: "commits_year", icon: "↻", label: "Commits (yr)", short: "Commits", value: s.CommitsLastYear},
	})

	// Derived metric: what share of the user's PRs made it in, plus
	// how many are still open right now. Wrapped in a summary box
	// sized to match the card row above so it visually "belongs to"
	// the cards as their takeaway. Accent border separates it from
	// the muted card borders. Hidden when the user has no PRs — the
	// "0% of 0" case is noise.
	var extras string
	if s.PRsTotal > 0 {
		rate := float64(s.PRsMerged) / float64(s.PRsTotal) * 100
		text := fmt.Sprintf("%.0f%% of %d PRs merged", rate, s.PRsTotal)
		if s.OpenPRsAuthored > 0 {
			text += fmt.Sprintf(" · %d still open", s.OpenPRsAuthored)
		}
		// Match the rendered width of the card row. lipgloss's Width
		// with Padding sets the *inside-border* width (padding lives
		// inside Width, only the 2-col border is added on top), so
		// for total render = rowW we pass Width = rowW - 2.
		rowW := lipgloss.Width(row)
		extras = summaryBoxStyle.Width(rowW - 2).Render(text)
	}

	// The synthesis box sits flush against the cards (single \n) so
	// it visually attaches to the row it summarises. Languages and
	// Top repositories keep the wider \n\n gap to read as their own
	// sub-sections.
	out := row
	if extras != "" {
		out += "\n" + extras
	}
	tail := []string{}
	if len(s.Languages) > 0 {
		tail = append(tail, renderLanguages(s.Languages, available))
	}
	if top := renderTopRepos(s.Repositories, available); top != "" {
		tail = append(tail, top)
	}
	if len(tail) > 0 {
		out += "\n\n" + strings.Join(tail, "\n\n")
	}
	return out
}

// renderTopRepos surfaces the user's five most-starred owned non-fork
// repositories as a tight ranked column: right-aligned star count,
// accent-pink star glyph, "Archived" label if applicable and repo name.
// Quieter than a bar chart — matches the rest of the muted prose blocks
// (Languages, Network) so the section reads as supporting context,
// not a hero panel. Hidden when the user has fewer than three starred repos:
// filler rather than insight at that point. A name longer than the line
// leaves is truncated with an ellipsis, tag included, rather than cut at
// the viewport's edge.
func renderTopRepos(repos []github.Repo, available int) string {
	type entry struct {
		name     string
		stars    int
		archived bool
	}
	var ranked []entry
	for _, r := range repos {
		if r.Stars > 0 {
			ranked = append(ranked, entry{r.Name, r.Stars, r.IsArchived})
		}
	}
	if len(ranked) < 3 {
		return ""
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].stars > ranked[j].stars
	})
	if len(ranked) > 5 {
		ranked = ranked[:5]
	}

	var starColW int
	for _, e := range ranked {
		if l := len(fmt.Sprintf("%d", e.stars)); l > starColW {
			starColW = l
		}
	}

	var b strings.Builder
	b.WriteString(subSectionTitleStyle.Render("Top repositories") + "\n")
	starGlyph := accentStyle.Render("★")
	for _, e := range ranked {
		count := valueStyle.Render(fmt.Sprintf("%*d", starColW, e.stars))
		// What the line leaves after "  <count> ★  ". The tag goes only
		// where at least one cell of the name survives it.
		nameW := available - starColW - 6
		name := truncate(e.name, nameW)
		if tagged := nameW - len(archivedLabel) - 1; e.archived && tagged >= 1 {
			name = mutedStyle.Render(archivedLabel) + " " + truncate(e.name, tagged)
		}
		fmt.Fprintf(&b, "  %s %s  %s\n", count, starGlyph, name)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) renderOperational(s *github.Stats, available int) string {
	return renderCardRow(available, m.compact, m.pulseMap, []cardSpec{
		{id: "public_repos", icon: "▣", label: "Repositories", short: "Repos", value: s.PublicRepos},
		{id: "forks_received", icon: "⑂", label: "Forks Received", short: "Forks", value: s.ForksReceived},
		{id: "open_issues", icon: "◌", label: "Open Issues (own)", short: "Issues", value: s.OpenIssues},
		{id: "open_prs", icon: "⇄", label: "Open PRs (own)", short: "PRs", value: s.OpenPRs},
	})
}

func renderNetwork(s *github.Stats, available int) string {
	var lines []string

	const (
		orgLabel    = "Organizations"
		socialLabel = "Social       "
		labelGap    = "  "
	)
	// Values are indented under a fixed-width label column so long
	// lists wrap under the label rather than extending past the
	// terminal right edge.
	valueWidth := available - lipgloss.Width(orgLabel) - lipgloss.Width(labelGap)
	if valueWidth < 20 {
		valueWidth = 20
	}

	if len(s.Organizations) > 0 {
		var logins []string
		for _, o := range s.Organizations {
			logins = append(logins, o.Login)
		}
		packed := packLines(logins, " · ", valueWidth)
		lines = append(lines, mutedStyle.Render(orgLabel)+labelGap+indentContinuation(packed, orgLabel, labelGap))
	}

	if len(s.SocialAccounts) > 0 || s.TwitterUsername != "" {
		var links []string
		seen := map[string]bool{}
		// TwitterUsername is often duplicated by SocialAccounts; dedupe
		// by URL to avoid showing "@me · @me".
		if s.TwitterUsername != "" {
			url := "https://twitter.com/" + s.TwitterUsername
			links = append(links, "@"+s.TwitterUsername)
			seen[url] = true
		}
		for _, sa := range s.SocialAccounts {
			if seen[sa.URL] {
				continue
			}
			label := sa.DisplayName
			if label == "" {
				label = sa.URL
			}
			links = append(links, label)
			seen[sa.URL] = true
		}
		if len(links) > 0 {
			packed := packLines(links, " · ", valueWidth)
			lines = append(lines, mutedStyle.Render(socialLabel)+labelGap+indentContinuation(packed, socialLabel, labelGap))
		}
	}

	if len(lines) == 0 {
		return mutedStyle.Render("(no public organizations or social links)")
	}
	return strings.Join(lines, "\n")
}

// indentContinuation pads every line after the first with spaces equal
// to the label column, so wrapped content lines up under the value
// rather than starting at column zero.
func indentContinuation(body, label, gap string) string {
	if !strings.Contains(body, "\n") {
		return body
	}
	pad := strings.Repeat(" ", lipgloss.Width(label)+lipgloss.Width(gap))
	parts := strings.Split(body, "\n")
	for i := 1; i < len(parts); i++ {
		parts[i] = pad + parts[i]
	}
	return strings.Join(parts, "\n")
}

// ---------- Languages bar ----------

// renderLanguages draws a horizontal bar per top-language with the
// colour GitHub itself assigns to the language. Percentages are
// computed against the total bytes in the top-N set (what we rendered),
// not across every language ever touched — keeps the bars adding up
// to ~100% visually.
func renderLanguages(langs []github.Language, available int) string {
	if len(langs) == 0 {
		return ""
	}
	var total int
	for _, l := range langs {
		total += l.Bytes
	}
	if total == 0 {
		return ""
	}

	var longestName int
	for _, l := range langs {
		if len(l.Name) > longestName {
			longestName = len(l.Name)
		}
	}

	// Line layout: "  <name>  <bar>  <pct>"
	//   leading + gap + gap + percentage column = 2 + 2 + 2 + 6 = 12
	// Remaining width is given to the bar, clamped to [10, 32].
	const (
		minBar = 10
		maxBar = 32
		fixed  = 12
	)
	barWidth := available - longestName - fixed
	if barWidth < minBar {
		barWidth = minBar
	}
	if barWidth > maxBar {
		barWidth = maxBar
	}

	var b strings.Builder
	b.WriteString(subSectionTitleStyle.Render("Languages") + "\n")
	mono := IsMonochromatic()
	for i, l := range langs {
		pct := float64(l.Bytes) / float64(total) * 100
		filled := int(float64(barWidth)*pct/100 + 0.5)
		if filled < 1 && l.Bytes > 0 {
			filled = 1
		}

		// Monochromatic themes (monochrome / phosphor / amber)
		// suppress the GitHub language palette and rank-scale
		// the bars through their own six slots instead — the
		// theme's "no external colour" promise is respected
		// even for what would otherwise read as data colour.
		var barColour lipgloss.Color
		switch {
		case mono:
			barColour = monoRankColor(i, len(langs))
		case l.Color != "":
			barColour = lipgloss.Color(l.Color)
		default:
			barColour = colMuted
		}
		filledBar := lipgloss.NewStyle().Foreground(barColour).Render(strings.Repeat("█", filled))
		// Pad with invisible spaces instead of a ░ track so the
		// percentage column stays aligned without a visually heavy
		// "empty container" trailing the coloured fill.
		padding := strings.Repeat(" ", barWidth-filled)

		line := fmt.Sprintf(
			"  %-*s  %s%s  %5.1f%%",
			longestName, l.Name, filledBar, padding, pct,
		)
		b.WriteString(line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---------- Stat card ----------

// cardSpec is the payload for one card in a responsive row.
//
//   - id     — stable key used to match against the pulse map when a
//     value changed between refreshes.
//   - icon   — a single Unicode symbol prepended to the label. Geometric
//     shapes only, no emoji (consistent rendering across
//     terminals and fonts).
//   - label  — human-readable label, rendered muted.
//   - short  — abbreviated label used in compact mode. Falls back to
//     label when empty.
//   - value  — the integer displayed below the label.
type cardSpec struct {
	id    string
	icon  string
	label string
	short string
	value int
}

// pulseDuration is how long a card shows its "recently changed"
// accent border. Long enough to register, short enough not to hang
// around if several refreshes happen in a row.
const pulseDuration = 2 * time.Second

// renderCardRow lays out N cards sized to fit the available width.
// Wider terminals get a single row; narrow ones reflow onto multiple
// rows while keeping all rows the same length — so 3 cards split into
// 1+1+1 (never 2+1) and 4 cards split into 2+2 or 1+1+1+1. Symmetry
// matters visually: an asymmetric 2+1 reads as a bug.
//
// The card width is a tug-of-war between:
//   - `minCardW`: enough for icon + label like "★ Stars Received"
//   - `maxCardW`: keeps cards from looking empty on ultrawide
//   - `gap = 1`: space between cards (lipgloss.JoinHorizontal gives 0
//     so we factor a +1 per card into the budget).
//   - `borderW = 2`: rounded border adds 1 column on each side and
//     sits OUTSIDE lipgloss `Width(N)`, so the visible card width is
//     `N + 2`. Without subtracting that from the budget, narrow
//     terminals overflow the row and the rightmost card's border
//     gets clipped off-screen.
//
// Compact mode shrinks both bounds and selects the cardSpec.short
// label, so more cards fit per row on narrow terminals.
func renderCardRow(available int, compact bool, pulseMap map[string]time.Time, specs []cardSpec) string {
	minCardW := 18
	maxCardW := 26
	if compact {
		minCardW = 12
		maxCardW = 18
	}
	const (
		gap     = 1
		borderW = 2 // rounded border = 1 col left + 1 col right
	)
	n := len(specs)
	if n == 0 {
		return ""
	}

	// Walk divisors of n downward (from n itself toward 1) and pick
	// the largest perRow that keeps each card ≥ minCardW. Divisors
	// only — so every row carries the same number of cards. The
	// budget subtracts both the gaps between cards and the
	// borders that sit outside each card's lipgloss.Width.
	perRow := n
	for perRow > 1 {
		w := (available - gap*(perRow-1) - borderW*perRow) / perRow
		if w >= minCardW {
			break
		}
		next := perRow - 1
		for next > 1 && n%next != 0 {
			next--
		}
		perRow = next
	}

	width := (available - gap*(perRow-1) - borderW*perRow) / perRow
	if width > maxCardW {
		width = maxCardW
	}
	if width < minCardW {
		width = minCardW
	}

	var rows []string
	for i := 0; i < n; i += perRow {
		end := i + perRow
		if end > n {
			end = n
		}
		cards := make([]string, 0, end-i)
		for _, sp := range specs[i:end] {
			// In compact mode, swap the long label for its short
			// counterpart so the narrower card width still fits the
			// text without truncation. sp is a local value copy,
			// safe to mutate.
			if compact && sp.short != "" {
				sp.label = sp.short
			}
			cards = append(cards, statBox(sp, width, pulseMap[sp.id]))
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, cards...))
	}
	return strings.Join(rows, "\n")
}

// statBox renders a single card at the given width.
//
// When `pulsedAt` is within the pulseDuration window, the card's
// border flips from muted to accent — a visual cue that the value
// just changed. After the window expires, it reverts automatically
// (the caller is responsible for scheduling a redraw at t+pulseDuration
// so the revert becomes visible without waiting for the next auto-
// refresh).
//
// Numeric values get a K/M suffix once they cross 10 000 — easier to
// scan and keeps the card width bounded.
func statBox(sp cardSpec, width int, pulsedAt time.Time) string {
	style := boxStyle.Width(width)
	if !pulsedAt.IsZero() && time.Since(pulsedAt) < pulseDuration {
		style = style.BorderForeground(colAccent)
	}
	iconCell := accentStyle.Render(sp.icon)
	labelLine := iconCell + " " + mutedStyle.Render(sp.label)
	valueLine := valueStyle.Render(formatCompact(sp.value))
	return style.Render(labelLine + "\n" + valueLine)
}

// formatCompact returns either a thousands-separated number (for
// values up to 9 999) or a k/M-shortened one. Chosen over strict
// "always shorten" because for a stat like Followers = 119 the raw
// number is what the user wants to see.
func formatCompact(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	case n >= 1_000:
		return formatThousands(n)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatThousands(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

// ---------- Footer ----------

// drillInOpen reports whether any full-body drill-in view (repo / PR /
// issue detail, or the integrity scan) is currently open. Each of these
// absorbs every keystroke while open — model.go's Update routes the key
// to the drill-in and returns before the global hotkeys ever fire — so
// the footer consults this to drop the list-level hotkeys that do
// nothing at that depth. Same set, same order as the drill-in branch of
// the View() modal switch; keep the two aligned.
func (m Model) drillInOpen() bool {
	return m.repoDetail.IsOpen() || m.prDetail.IsOpen() ||
		m.gistDetail.IsOpen() || m.issueDetail.IsOpen() || m.scan.IsOpen()
}

// overlayOpen reports whether any overlay — a modal (sponsor splash,
// help, rate-limit panel, settings, action menu) or a drill-in — is
// currently covering the tab body. Each overlay captures every key and
// returns before the global list hotkeys fire, so the footer uses this
// to know it must NOT advertise the plain-list hotkey set (or the
// scroll hint, whose body is no longer visible).
func (m Model) overlayOpen() bool {
	return m.sponsor.IsOpen() || m.help.IsOpen() || m.rateLimits.IsOpen() ||
		m.settings.IsOpen() || m.actionMenu.IsOpen() || m.drillInOpen()
}

// listInputMode reports whether the active list tab is capturing filter
// text (the `/` search box). While it is, model.go's Update forwards
// every keystroke to the sub-model as a literal filter character, so the
// global hotkeys (1-8, p, comma, ?, q, tab) don't fire — the footer must
// not advertise them, exactly as for an open overlay.
func (m Model) listInputMode() bool {
	switch m.activeTab {
	case TabRepos:
		return m.repos.IsInputMode()
	case TabPRs:
		return m.prs.IsInputMode()
	case TabIssues:
		return m.issues.IsInputMode()
	case TabGists:
		return m.gists.IsInputMode()
	case TabInbox:
		return m.inbox.IsInputMode()
	case TabActivity:
		return m.activitySub == ActivitySubFeed && m.feed.IsInputMode()
	}
	return false
}

// footerKeys picks the footer's hotkey line for the current context.
// An open overlay captures every keystroke, so the footer must show
// only the keys that actually respond at that moment — never the
// list-level set that points at nothing. Each overlay advertises its
// own escape hatch (esc), plus q where q genuinely quits: the
// rate-limit panel and action menu bind q → quit, but help and the
// sponsor splash dismiss on any key (q closes them, it doesn't quit)
// and the settings panel takes q as literal field input — so neither
// gets a "q quit" hint that would lie. A list tab in filter-input mode
// is the same story — its keystrokes are literal filter text — so it
// collapses to enter/esc. Order mirrors the dispatch priority in
// model.go Update (sponsor ▸ help ▸ rate-limit ▸ settings ▸ action menu
// ▸ drill-in ▸ list-input); keep the two aligned.
func footerKeys(m Model) string {
	switch {
	case m.sponsor.IsOpen():
		return keyHints("esc", "dismiss")
	case m.help.IsOpen():
		return keyHints("esc", "close")
	case m.rateLimits.IsOpen():
		return keyHints("esc", "back", "r", "refresh", "q", "quit")
	case m.settings.IsOpen():
		return keyHints("esc", "cancel")
	case m.actionMenu.IsOpen():
		return keyHints("esc", "back", "q", "quit")
	case m.drillInOpen():
		return keyHints("esc", "back", "r", "refresh", "q", "quit")
	case m.listInputMode():
		// Typing a filter: keys are literal characters, only enter
		// (confirm) and esc (cancel) act — mirror the search prompt.
		return keyHints("enter", "confirm", "esc", "cancel")
	default:
		return keyHints(
			"r", "refresh",
			"1-8/tab", "switch",
			"p", "public",
			",", "settings",
			"?", "help",
			"q", "quit",
		)
	}
}

// renderFooterBar draws the bottom bar.
//
// Layout is responsive: wide terminals get a single-line footer with
// hotkeys hugging the left edge and runtime status hugging the right.
// Narrow terminals (where the two pieces would collide) split into
// two stacked lines — status right-aligned on top, hotkeys left
// below — so neither side gets truncated. Threshold is dynamic:
// it's the rendered width of `keys + status + minSpacer`. A thin top
// border above the content separates the footer from the body.
func renderFooterBar(m Model) string {
	age := time.Since(m.lastFetch).Truncate(time.Second)

	// Hotkeys are context-sensitive — footerKeys picks the set that
	// actually fires for the current overlay (or the full list set when
	// nothing is open). See its doc for the per-overlay rationale.
	keys := footerKeys(m)

	// Scroll hint surfaces only on a plain list/overview tab that
	// overflows vertically — never while an overlay covers the body (its
	// own viewport scroll, if any, is advertised inside it). The viewport
	// reports total > visible only after SetContent has been called at
	// least once, so on first paint (before any scroll key fires) we
	// silently miss the hint; that's fine, the next keystroke or refresh
	// will populate it.
	if !m.overlayOpen() {
		var scrollHint string
		switch m.activeTab {
		case TabOverview:
			if m.overviewVP.TotalLineCount() > m.overviewVP.VisibleLineCount() {
				scrollHint = keyHint("↑/↓", "scroll")
			}
		case TabWhatsNew:
			if m.whatsNewVP.TotalLineCount() > m.whatsNewVP.VisibleLineCount() {
				scrollHint = keyHint("↑/↓", "scroll")
			}
		case TabActivity:
			// The tab has two halves and the footer is the only place that
			// says so without the user pressing something first.
			scrollHint = keyHint("←/→", "heatmap/feed")
			// Only the heatmap half scrolls through the viewport. The feed
			// budgets its own rows and prints its own hint line, so reading
			// the viewport here would advertise a scroll that the visible
			// sub-view does not perform.
			if m.activitySub == ActivitySubHeatmap &&
				m.activityVP.TotalLineCount() > m.activityVP.VisibleLineCount() {
				scrollHint += mutedStyle.Render(keyHintsSep) + keyHint("↑/↓", "scroll")
			}
		}
		if scrollHint != "" {
			keys += mutedStyle.Render(keyHintsSep) + scrollHint
		}
	}

	// freshness is the "Updated Xs ago" or, while a fetch is in
	// flight, a live spinner. Keeps the last known cache visible
	// (numbers don't blank) while signalling the refresh activity.
	//
	// A live action-menu toast (e.g. "URL copied", "View details
	// coming soon") temporarily replaces the freshness label until
	// toastUntil elapses — gives instant feedback that the keypress
	// fired without a separate notification surface.
	var freshness string
	switch {
	case m.toastMsg != "" && time.Now().Before(m.toastUntil):
		freshness = boldStyle.Foreground(colAccent).Render(m.toastMsg)
	case m.loading && (m.fromCache || m.err != nil):
		// Stale data on screen while a fetch runs — a cached first paint
		// (#65), or the dashboard a failed fetch left up and that a retry
		// is now refreshing — says how old it is, so it never passes for
		// the live dashboard.
		freshness = m.spinner.View() + "  " + mutedStyle.Render(dataAgeLabel(m, time.Now())+" · refreshing…")
	case m.loading:
		freshness = m.spinner.View() + "  " + mutedStyle.Render("refreshing…")
	default:
		freshness = mutedStyle.Render(fmt.Sprintf("Updated %s ago", age))
	}

	available := m.width - 4 // subtract outerStyle horizontal padding

	var status string
	// While a fetch runs, the footer shows that rather than the last
	// failure: a retry (r, a settings refetch, the automatic one) that
	// still read "offline · retrying" would look as if nothing happened.
	if m.err != nil && !m.loading {
		status = renderErrorLine(m)
		// The dashboard stays up after a failed fetch (#65), so the
		// error says how old what is still on screen is — when it fits:
		// on a narrow terminal the reason matters more than the age, and
		// an overwide status would wrap the footer onto a third line.
		if m.stats != nil {
			withAge := status + mutedStyle.Render("  ·  "+dataAgeLabel(m, time.Now()))
			if lipgloss.Width(withAge) <= available {
				status = withAge
			}
		}
	} else {
		rate := renderRateLimitChip(m.lastRateLimit)
		meta := mutedStyle.Render(fmt.Sprintf("auto %ds", int(m.interval.Seconds())))
		pieces := []string{freshness}
		if rate != "" {
			pieces = append(pieces, rate)
		}
		pieces = append(pieces, meta)
		status = strings.Join(pieces, mutedStyle.Render("  ·  "))
	}

	// Choose layout based on whether keys + status fit side-by-side
	// with a comfortable spacer. minSpacer = 4 keeps the two halves
	// from touching even at the boundary width — anything tighter
	// reads as a typo.
	const minSpacer = 4
	keysW := lipgloss.Width(keys)
	statusW := lipgloss.Width(status)

	var body string
	if available >= keysW+statusW+minSpacer {
		// Single line: keys left, spacer, status right.
		spacer := strings.Repeat(" ", available-keysW-statusW)
		body = keys + spacer + status
	} else {
		// Two lines: status right-aligned on top, keys left-aligned
		// below. PlaceHorizontal handles the right-padding so the
		// status lands flush against the right edge regardless of
		// rune widths in the spinner / chips.
		statusLine := lipgloss.PlaceHorizontal(available, lipgloss.Right, status)
		body = statusLine + "\n" + keys
	}
	return footerBarStyle.Width(available).Render(body)
}

// renderErrorLine picks the footer's error message based on the
// classified reason attached to the last fetch failure. Falls back
// to the generic "stale" wording for ReasonUnknown so old behaviour
// is preserved when the classifier can't match.
func renderErrorLine(m Model) string {
	warn := warnStyle
	switch m.errReason {
	case github.ReasonRateLimitPrimary:
		msg := "rate-limited"
		if m.lastRateLimit != nil && !m.lastRateLimit.ResetAt.IsZero() {
			msg += " · retry at " + m.lastRateLimit.ResetAt.Local().Format("15:04")
		}
		return errorStyle.Render(msg)
	case github.ReasonRateLimitSecondary:
		return warn.Render("throttled briefly · backing off")
	case github.ReasonAuth:
		switch m.client.TokenSource() {
		case auth.SourceGHCLI:
			return errorStyle.Render("token rejected · run gh auth refresh")
		case auth.SourceEnv:
			return errorStyle.Render("token rejected · check $GITHUB_TOKEN")
		default:
			return errorStyle.Render("auth failed · set $GITHUB_TOKEN or gh auth login")
		}
	case github.ReasonAuthScope:
		return errorStyle.Render("token lacks a scope or permission")
	case github.ReasonNetwork:
		return warn.Render("offline · retrying")
	case github.ReasonServer:
		return warn.Render("github errored · retrying")
	default:
		return errorStyle.Render("stale — last refresh errored")
	}
}

// renderRateLimitChip draws a compact "rate N/L · reset Xm" pill when
// a GraphQL budget snapshot is available. Colour tiers: muted by
// default, warn-yellow under 20%, error-red under 5%. Returns an
// empty string when rl is nil (e.g. before the first successful
// fetch, or when the viewer hits an unauthenticated ceiling).
func renderRateLimitChip(rl *github.RateLimit) string {
	if rl == nil || rl.Limit <= 0 {
		return ""
	}
	pct := float64(rl.Remaining) / float64(rl.Limit)

	style := mutedStyle
	switch {
	case pct < 0.05:
		style = errorTextStyle
	case pct < 0.20:
		style = warnStyle
	}

	label := fmt.Sprintf("rate %d/%d", rl.Remaining, rl.Limit)
	if !rl.ResetAt.IsZero() {
		label += " · reset " + formatResetETA(rl.ResetAt)
	}
	return style.Render(label)
}

// formatResetETA renders the remaining time until `reset` as a
// compact "Xm" / "Xs" label. Caps at "1h+" when we're more than an
// hour out so the chip doesn't widen unpredictably.
func formatResetETA(reset time.Time) string {
	d := time.Until(reset)
	if d <= 0 {
		return "now"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return "1h+"
}
