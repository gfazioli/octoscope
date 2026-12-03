package ui

import (
	"fmt"
	"time"

	"github.com/gfazioli/octoscope/internal/github"
)

// Own traffic (#140): what this session's own requests to api.github.com
// have met, said the moment GitHub starts failing them. The status page
// (#119) is written by people after the fact and can stay green through a
// partial degradation; the responses octoscope is already receiving know
// first. The page still has the one thing a count cannot: whose problem
// it is. So the count speaks first and the page, asked at that moment,
// attributes it.
//
// Facts, never a verdict. "GitHub failed 3 of the last 41 requests" needs
// no baseline; "more than usual" would, and a first run has none.

// ownTrafficThreshold is how many GitHub-side failures inside
// github.OwnTrafficWindow put the line on screen. One is a blip the retry
// already absorbed; two inside ten minutes is a pattern worth a glance.
// It is a display threshold, not a measurement of normal.
const ownTrafficThreshold = 2

// visibleOwnTraffic reports the session's own traffic and whether it is
// worth a line on screen. Never in --public-only, for the reason the
// status banner is not: the tapes are recorded there, and a blip during a
// recording would paint a warning into a screenshot meant to be
// reproducible.
func (m Model) visibleOwnTraffic(now time.Time) (github.OwnTraffic, bool) {
	if m.ownTraffic == nil || m.client.PublicOnly() {
		return github.OwnTraffic{}, false
	}
	t := m.ownTraffic(now)
	return t, t.Recent.GitHubSide() >= ownTrafficThreshold
}

// statusPageSilent reports whether the status page was asked after the
// failures began and reports nothing: no impaired component and no
// unresolved incident. Never "GitHub is fine": only that the page does
// not say otherwise. An all-clear asked for before the trouble started
// says nothing about it, even when it arrives after; opted out, not
// answered yet or a failed fetch all mean nobody can say. An incident
// whose components read operational (monitoring, or no component join,
// which 15 of 50 measured incidents had) is still the page reporting
// something, and whether it is this cannot be told.
func (m Model) statusPageSilent(t github.OwnTraffic, now time.Time) bool {
	return m.visibleServiceStatus() == nil && m.wantsServiceStatus() &&
		m.serviceStatus != nil && len(m.serviceStatus.Incidents) == 0 &&
		!t.FirstProblem.IsZero() &&
		!m.serviceStatusAskedAt.Before(t.FirstProblem) &&
		now.Sub(m.serviceStatusAt) <= serviceStatusMaxAge
}

// ownTrafficStatusNote is the one place the status page is mentioned when
// it is silent. It says what the page does, never what GitHub is: not
// "yet" (a forecast a two-request blip may never meet), never "fine".
const ownTrafficStatusNote = "GitHub's status page does not report it"

// ownTrafficSpan says how recently the failures began, rounded up so the
// statement stays true: failures that began 4m10s ago are all "in the
// last 5 min", not all in the last 4. Clamped to the window, and to one
// minute at the bottom, since the model's clock can trail the recorder's
// by a tick. long spells "minutes" out, for the error screen's prose.
func ownTrafficSpan(first, now time.Time, long bool) string {
	minutes := int((now.Sub(first) + time.Minute - 1) / time.Minute)
	if limit := int(github.OwnTrafficWindow / time.Minute); minutes > limit {
		minutes = limit
	}
	if minutes <= 1 {
		return "in the last minute"
	}
	if long {
		return fmt.Sprintf("in the last %d minutes", minutes)
	}
	return fmt.Sprintf("in the last %d min", minutes)
}

// ownTrafficSentence is the sentence while own traffic is over the line,
// or "", and whether the status page is silent about it. long spells
// "minutes" out, for the error screen's prose.
func (m Model) ownTrafficSentence(long bool) (sentence string, silent bool) {
	ot, on := m.visibleOwnTraffic(m.clock)
	if !on {
		return "", false
	}
	return ot.Recent.Sentence(github.ScopeWindow, ownTrafficSpan(ot.FirstProblem, m.clock, long)),
		m.statusPageSilent(ot, m.clock)
}

// statusGroup feeds renderStatusGroup from the model: the status page
// as #119 shows it, and the sentence while own traffic is over the line.
func (m Model) statusGroup(width int) string {
	sentence, silent := m.ownTrafficSentence(false)
	return renderStatusGroup(m.visibleServiceStatus(), sentence, silent, width)
}

// errorScreenNote is the error screen's one warn block about GitHub's
// health, or "" when there is nothing to add. Gated on
// serviceStatusExplains, like #119's: a rejected token or a spent budget
// is not what a partial outage looks like, and their titles already say
// what happened.
//
// With an incident on the page the count goes in as evidence inside
// #119's sentence, which keeps the conclusion. Without one, "Not your
// connection" leads only when the failed fetch was itself a server error:
// an answer came back, so the network reached GitHub. Under a network
// error the last attempt got no answer, and that lead would contradict
// the title, so the block states the count and stops.
func (m Model) errorScreenNote() string {
	if !serviceStatusExplains(m.errReason) {
		return ""
	}
	st := m.visibleServiceStatus()
	sentence, silent := m.ownTrafficSentence(true)
	if st != nil {
		return serviceStatusDetail(st, sentence)
	}
	if sentence == "" {
		return ""
	}
	out := "⚠ "
	if m.errReason == github.ReasonServer {
		out += "Not your connection — "
	}
	out += sentence + "."
	if silent {
		out += " " + ownTrafficStatusNote + "."
	}
	return out
}
