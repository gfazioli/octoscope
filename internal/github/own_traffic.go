package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Own traffic (#140): what octoscope's own requests to api.github.com
// meet, counted as they happen. The service-status check (#119) asks a
// page written by people, minutes to hours after the fact, which can stay
// green through a partial degradation; the responses octoscope is already
// receiving know first. Nothing here sends a request of its own: the
// recorder sits on the one transport GraphQL and REST share and only
// watches what passes through it.
//
// It counts outcomes and never judges them. A count needs no baseline;
// "more than usual" would, and there is none on a first run.

// Outcome is what one request to api.github.com met.
type Outcome int

const (
	// OutcomeAnswered is any answer that is not a sign of trouble on
	// GitHub's side: a 2xx, a redirect, a 404, a scope 403. The request
	// reached GitHub and GitHub answered it.
	OutcomeAnswered Outcome = iota
	// OutcomeServerError is a 5xx that came back before the gateway
	// clock: GitHub's side failed the request quickly.
	OutcomeServerError
	// OutcomeGatewayTimeout is a 5xx that came back at the gateway clock
	// (see gatewayClock). It is kept apart from OutcomeServerError because
	// on a busy account it is usually the weight of octoscope's own query,
	// not GitHub being unwell.
	OutcomeGatewayTimeout
	// OutcomeReset is an HTTP/2 stream or connection reset by the peer
	// (RST_STREAM, GOAWAY): the network reached GitHub, which dropped the
	// request.
	OutcomeReset
	// OutcomeThrottled is a secondary rate limit: a 403 with Retry-After,
	// or a 429.
	OutcomeThrottled
	// OutcomeRateLimited is the hourly primary budget spent. It is the
	// account's own consumption, not GitHub's health.
	OutcomeRateLimited
	// OutcomeNoAnswer is a request that never got an answer: DNS, TCP,
	// TLS, or a deadline. It is not evidence about GitHub either way.
	OutcomeNoAnswer
	// OutcomeCanceled is octoscope cancelling its own request. Not
	// counted at all.
	OutcomeCanceled
)

// gatewayClock separates a 5xx that is GitHub failing fast from one that
// is the gateway's 10-second wall clock killing a slow query. Measured on
// 2026-09-06, every gateway 502 on the dashboard query arrived at
// 10.7-10.9 s; GitHub documents the limit as 10 s. Nine seconds leaves room
// for a clock that answers a little early without catching a fast failure.
const gatewayClock = 9 * time.Second

// OwnTrafficWindow is how far back the recent counts look.
const OwnTrafficWindow = 10 * time.Minute

// ownTrafficCap bounds the observations kept for the window, so a runaway
// loop cannot grow it without limit. Past it the oldest are dropped and
// the recent counts become a lower bound, which only ever understates.
const ownTrafficCap = 4096

// Observation is one request's outcome. It holds no URL, no query and no
// header: the counts are all the signal needs.
type Observation struct {
	At      time.Time // when the outcome was known
	GraphQL bool      // the GraphQL endpoint, rather than a REST path
	Status  int       // HTTP status; 0 when there was no answer
	Outcome Outcome
	Latency time.Duration // until the response headers, or until the failure
}

// TrafficCounts tallies outcomes. Requests counts every observation except
// a cancellation, so it is the denominator for the rest.
type TrafficCounts struct {
	Requests        int
	ServerErrors    int
	GatewayTimeouts int
	Resets          int
	Throttled       int
	RateLimited     int
	NoAnswer        int
}

// GitHubSide is the number of requests that reached GitHub and were failed
// by it: fast 5xx, resets and secondary throttles. Gateway timeouts, the
// primary budget and unanswered requests are left out, because each of
// them is at least as likely to be octoscope's query, the account's own
// consumption, or the local network.
func (t TrafficCounts) GitHubSide() int {
	return t.ServerErrors + t.Resets + t.Throttled
}

// add counts one outcome. A cancellation never reaches it: record drops
// those before they are kept.
func (t *TrafficCounts) add(o Outcome) {
	t.Requests++
	switch o {
	case OutcomeServerError:
		t.ServerErrors++
	case OutcomeGatewayTimeout:
		t.GatewayTimeouts++
	case OutcomeReset:
		t.Resets++
	case OutcomeThrottled:
		t.Throttled++
	case OutcomeRateLimited:
		t.RateLimited++
	case OutcomeNoAnswer:
		t.NoAnswer++
	}
}

// TrafficScope says which requests a Sentence counts.
type TrafficScope int

const (
	// ScopeWindow is the dashboard's: the requests inside OwnTrafficWindow.
	ScopeWindow TrafficScope = iota
	// ScopeRun is a --plain report's: every request of the run.
	ScopeRun
)

// Sentence says what GitHub did to these requests, as plain text without
// a full stop: "GitHub answered 3 of your last 41 requests with a server
// error". Its subject is GitHub and its object a count, so it needs no
// baseline and already says whose side the failures were on. span, when
// not empty, follows the count ("in the last 5 min"). Empty when GitHub
// failed none of the requests. The wording lives here, beside the counts,
// so the dashboard, the error screen and the report say the same thing.
func (t TrafficCounts) Sentence(scope TrafficScope, span string) string {
	failed := t.GitHubSide()
	if failed == 0 {
		return ""
	}
	var n string
	switch {
	case scope == ScopeWindow:
		n = fmt.Sprintf("%d of your last %d requests", failed, t.Requests)
	case t.Requests == 1:
		n = "this run's only request"
	default:
		n = fmt.Sprintf("%d of this run's %d requests", failed, t.Requests)
	}
	if span != "" {
		span = " " + span
	}
	var kinds []string
	if t.ServerErrors > 0 {
		kinds = append(kinds, countOf(t.ServerErrors, "server error"))
	}
	if t.Resets > 0 {
		kinds = append(kinds, countOf(t.Resets, "reset"))
	}
	if t.Throttled > 0 {
		kinds = append(kinds, fmt.Sprintf("%d throttled", t.Throttled))
	}
	switch {
	case len(kinds) > 1:
		return "GitHub failed " + n + span + " (" + strings.Join(kinds, ", ") + ")"
	case t.ServerErrors > 0:
		return "GitHub answered " + n + " with a server error" + span
	case t.Resets > 0:
		return "GitHub reset the connection on " + n + span
	}
	return "GitHub throttled " + n + span
}

// OwnTraffic is a snapshot of the recorder: the counts inside the window
// ending at the moment it was taken, and the counts since the client was
// built.
type OwnTraffic struct {
	Recent  TrafficCounts
	Session TrafficCounts
	// FirstProblem and LastProblem bound the GitHub-side failures inside
	// the window; both are zero when there were none.
	FirstProblem time.Time
	LastProblem  time.Time
}

// trafficRecorder keeps the observations. Safe for concurrent use: the
// dashboard's fetch branches run on parallel goroutines.
type trafficRecorder struct {
	mu      sync.Mutex
	recent  []Observation
	session TrafficCounts
}

func (r *trafficRecorder) record(o Observation) {
	if o.Outcome == OutcomeCanceled {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.session.add(o.Outcome)
	r.recent = append(r.recent, o)
	if len(r.recent) > ownTrafficCap {
		r.recent = append(r.recent[:0], r.recent[len(r.recent)-ownTrafficCap:]...)
	}
}

func (r *trafficRecorder) snapshot(now time.Time) OwnTraffic {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := now.Add(-OwnTrafficWindow)
	// Drop what has left the window, so the slice stays the window.
	i := 0
	for i < len(r.recent) && !r.recent[i].At.After(cutoff) {
		i++
	}
	if i > 0 {
		r.recent = append(r.recent[:0], r.recent[i:]...)
	}
	out := OwnTraffic{Session: r.session}
	for _, o := range r.recent {
		out.Recent.add(o.Outcome)
		if githubSide(o.Outcome) {
			if out.FirstProblem.IsZero() {
				out.FirstProblem = o.At
			}
			out.LastProblem = o.At
		}
	}
	return out
}

func githubSide(o Outcome) bool {
	return o == OutcomeServerError || o == OutcomeReset || o == OutcomeThrottled
}

// OwnTraffic reports what this client's requests have met so far. A nil
// Client, or one built without New (tests), has no recorder and reports
// zero.
func (c *Client) OwnTraffic(now time.Time) OwnTraffic {
	if c == nil || c.traffic == nil {
		return OwnTraffic{}
	}
	return c.traffic.snapshot(now)
}

// observingTransport records the outcome of every request that passes
// through it and changes nothing about the request or the response.
type observingTransport struct {
	base http.RoundTripper
	rec  *trafficRecorder
	now  func() time.Time
}

func newObservingTransport(base http.RoundTripper, rec *trafficRecorder) *observingTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &observingTransport{base: base, rec: rec, now: time.Now}
}

func (t *observingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := t.now()
	resp, err := t.base.RoundTrip(req)
	latency := t.now().Sub(start)
	obs := Observation{GraphQL: req.URL.Path == "/graphql", Latency: latency}
	if err != nil {
		obs.Outcome = outcomeOfErr(req.Context(), err)
		t.done(req, obs)
		return resp, err
	}
	obs.Status = resp.StatusCode
	obs.Outcome = outcomeOfStatus(resp.StatusCode, resp.Header, latency)
	if obs.Outcome != OutcomeAnswered || resp.Body == nil || resp.Body == http.NoBody {
		t.done(req, obs)
		return resp, nil
	}
	// An answer can still be dropped while its body streams: HTTP/2
	// delivers a reset after the headers as a read error. So an answer
	// is recorded when its body ends, as what the end turned out to be.
	resp.Body = &observedBody{ReadCloser: resp.Body, finish: func(readErr error) {
		if readErr != nil {
			obs.Outcome = outcomeOfErr(req.Context(), readErr)
		}
		t.done(req, obs)
	}}
	return resp, nil
}

func (t *observingTransport) done(req *http.Request, obs Observation) {
	obs.At = t.now()
	t.rec.record(obs)
}

// outcomeOfStatus maps an answer. Only 5xx and the two rate limits are
// anything other than answered; the 403s are told apart by the same
// headers classifyStatus reads.
func outcomeOfStatus(code int, h http.Header, latency time.Duration) Outcome {
	switch {
	case code >= 500:
		if latency >= gatewayClock {
			return OutcomeGatewayTimeout
		}
		return OutcomeServerError
	case code == http.StatusForbidden || code == http.StatusTooManyRequests:
		switch classifyStatus(code, h) {
		case ReasonRateLimitSecondary:
			return OutcomeThrottled
		case ReasonRateLimitPrimary:
			return OutcomeRateLimited
		}
	}
	return OutcomeAnswered
}

// outcomeOfErr maps a transport failure through classifyErr, so the two
// cannot disagree on what a peer reset looks like: with no status to go
// on, a ReasonServer here is the HTTP/2 class.
func outcomeOfErr(ctx context.Context, err error) Outcome {
	if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
		return OutcomeCanceled
	}
	if classifyErr(ctx, err) == ReasonServer {
		return OutcomeReset
	}
	return OutcomeNoAnswer
}

// observedBody calls finish exactly once: at the end of the stream, at
// the first read error, or at Close, whichever comes first.
type observedBody struct {
	io.ReadCloser
	once   sync.Once
	finish func(readErr error)
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case err == io.EOF:
		b.once.Do(func() { b.finish(nil) })
	case err != nil:
		b.once.Do(func() { b.finish(err) })
	}
	return n, err
}

func (b *observedBody) Close() error {
	b.once.Do(func() { b.finish(nil) })
	return b.ReadCloser.Close()
}
