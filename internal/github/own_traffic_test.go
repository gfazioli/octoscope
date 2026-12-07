package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestOutcomeOfStatus(t *testing.T) {
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	tests := []struct {
		name    string
		code    int
		header  http.Header
		latency time.Duration
		want    outcome
	}{
		{"ok", 200, nil, time.Second, outcomeAnswered},
		{"not found is an answer", 404, nil, time.Second, outcomeAnswered},
		{"fast 502 is GitHub failing", 502, nil, 300 * time.Millisecond, outcomeServerError},
		{"503 just under the clock", 503, nil, gatewayClock - time.Millisecond, outcomeServerError},
		{"502 at the clock is the query's weight", 502, nil, gatewayClock, outcomeGatewayTimeout},
		{"502 as measured on the dashboard query", 502, nil, 10700 * time.Millisecond, outcomeGatewayTimeout},
		{"secondary throttle", 403, h("Retry-After", "60"), time.Second, outcomeThrottled},
		{"429", 429, nil, time.Second, outcomeThrottled},
		{"hourly budget spent", 403, h("X-RateLimit-Remaining", "0"), time.Second, outcomeRateLimited},
		{"scope 403 is an answer", 403, h("X-RateLimit-Remaining", "4000"), time.Second, outcomeAnswered},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outcomeOfStatus(tt.code, tt.header, tt.latency); got != tt.want {
				t.Errorf("outcomeOfStatus(%d, %v) = %v, want %v", tt.code, tt.latency, got, tt.want)
			}
		})
	}
}

func TestOutcomeOfErr(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel2()
	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want outcome
	}{
		{"our own cancellation", context.Background(), context.Canceled, outcomeCanceled},
		{"a cancelled context, wrapped", canceled, errors.New("Post \"https://api.github.com/graphql\": context canceled"), outcomeCanceled},
		{"stream reset by GitHub", context.Background(), errors.New("stream error: stream ID 3; CANCEL; received from peer"), outcomeReset},
		{"GOAWAY", context.Background(), errors.New("http2: server sent GOAWAY and closed the connection"), outcomeReset},
		{"no DNS", context.Background(), errors.New("dial tcp: lookup api.github.com: no such host"), outcomeNoAnswer},
		// net/http's own text for a CONNECT a proxy answered with 502: the
		// request never reached GitHub, though classifyErr calls it a
		// server error for the retry's sake.
		{"a proxy refusing the CONNECT", context.Background(), &url.Error{Op: "Post", URL: "https://api.github.com/graphql", Err: errors.New("Bad Gateway")}, outcomeNoAnswer},
		{"our deadline", expired, context.DeadlineExceeded, outcomeNoAnswer},
		// A spent deadline is no answer whatever the text says.
		{"our deadline, in a peer reset's words", expired, errors.New("stream error: stream ID 3; CANCEL; received from peer"), outcomeNoAnswer},
		// net/http's own HTTP/2 errors (Go 1.26 h2_bundle.go): this side
		// closed, lost or never had the connection.
		{"a connection we closed", context.Background(), errors.New("http2: client connection force closed via ClientConn.Close"), outcomeNoAnswer},
		{"a connection lost", context.Background(), errors.New("http2: client connection lost"), outcomeNoAnswer},
		{"a reset on a stream numbered like a status", context.Background(), errors.New("stream error: stream ID 401; CANCEL; received from peer"), outcomeReset},
		{"GOAWAY mid-stream", context.Background(), errors.New("http2: Transport received GOAWAY from server ErrCode:ENHANCE_YOUR_CALM"), outcomeReset},
		{"unrecognised", context.Background(), errors.New("something else"), outcomeNoAnswer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outcomeOfErr(tt.ctx, tt.err); got != tt.want {
				t.Errorf("outcomeOfErr(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// roundTripFunc is a base transport a test controls completely.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// failingBody streams some bytes and then fails the way an HTTP/2 reset
// after the headers does.
type failingBody struct {
	data []byte
	err  error
}

func (b *failingBody) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		return 0, b.err
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

func (b *failingBody) Close() error { return nil }

func respond(code int, body io.ReadCloser) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: body, Request: r}, nil
	}
}

func get(t *testing.T, rt http.RoundTripper, path string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rt.RoundTrip(req)
}

func TestObservingTransportRecordsAnAnswerWhenItsBodyEnds(t *testing.T) {
	rec := &trafficRecorder{}
	rt := newObservingTransport(respond(200, io.NopCloser(strings.NewReader(`{"ok":true}`))), rec)
	resp, err := get(t, rt, "/user")
	if err != nil {
		t.Fatal(err)
	}
	if n := rec.snapshot(time.Now()).Session.Requests; n != 0 {
		t.Fatalf("recorded %d before the body was read; an answer is only known at its end", n)
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	// Recorded at the end of the stream, before any Close.
	if n := rec.snapshot(time.Now()).Session.Requests; n != 1 {
		t.Fatalf("recorded %d once the body ended, want 1 before Close", n)
	}
	resp.Body.Close()
	resp.Body.Close()
	got := rec.snapshot(time.Now()).Session
	if got.Requests != 1 || got.GitHubSide() != 0 {
		t.Errorf("after one clean answer and two Closes: %+v, want exactly one request and no problem", got)
	}
}

func TestObservingTransportCountsAResetMidBody(t *testing.T) {
	rec := &trafficRecorder{}
	body := &failingBody{data: []byte(`{"data":`), err: errors.New("stream error: stream ID 5; INTERNAL_ERROR; received from peer")}
	rt := newObservingTransport(respond(200, body), rec)
	resp, err := get(t, rt, "/graphql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("the body's failure did not reach the caller")
	}
	resp.Body.Close()
	got := rec.snapshot(time.Now()).Session
	if got.Requests != 1 || got.Resets != 1 {
		t.Errorf("a 200 reset while streaming: %+v, want one request counted as one reset", got)
	}
}

func TestObservingTransportSplitsFastAndSlow5xx(t *testing.T) {
	rec := &trafficRecorder{}
	clock := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	var slow bool
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if slow {
			clock = clock.Add(10700 * time.Millisecond)
		} else {
			clock = clock.Add(400 * time.Millisecond)
		}
		return &http.Response{StatusCode: 502, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	rt := newObservingTransport(base, rec)
	rt.now = func() time.Time { return clock }

	for _, s := range []bool{false, true, false} {
		slow = s
		resp, err := get(t, rt, "/graphql")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	got := rec.snapshot(clock).Recent
	if got.Requests != 3 || got.ServerErrors != 2 || got.GatewayTimeouts != 1 {
		t.Errorf("two fast 502s and one at the clock: %+v", got)
	}
	if got.GitHubSide() != 2 {
		t.Errorf("GitHubSide = %d, want 2: a 502 at the gateway clock is not GitHub's side", got.GitHubSide())
	}
}

func TestObservingTransportIgnoresItsOwnCancellation(t *testing.T) {
	rec := &trafficRecorder{}
	rt := newObservingTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, context.Canceled
	}), rec)
	if _, err := get(t, rt, "/user"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation passed through", err)
	}
	if got := rec.snapshot(time.Now()).Session; got != (TrafficCounts{}) {
		t.Errorf("a cancelled request was counted: %+v", got)
	}
}

func TestTrafficWindowForgetsButSessionKeeps(t *testing.T) {
	rec := &trafficRecorder{}
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	rec.record(observation{at: t0, outcome: outcomeServerError})
	rec.record(observation{at: t0.Add(4 * time.Minute), outcome: outcomeAnswered})
	rec.record(observation{at: t0.Add(6 * time.Minute), outcome: outcomeReset})
	rec.record(observation{at: t0.Add(7 * time.Minute), outcome: outcomeCanceled})

	at := t0.Add(OwnTrafficWindow + time.Minute) // the first 502 has left the window
	got := rec.snapshot(at)
	if got.Session.Requests != 3 || got.Session.GitHubSide() != 2 {
		t.Errorf("session = %+v, want 3 requests and 2 problems kept", got.Session)
	}
	if got.Recent.Requests != 2 || got.Recent.GitHubSide() != 1 {
		t.Errorf("recent = %+v, want the reset and the answer only", got.Recent)
	}
	if want := t0.Add(6 * time.Minute); !got.FirstProblem.Equal(want) {
		t.Errorf("FirstProblem = %v, want %v: the 502 before it has left the window", got.FirstProblem, want)
	}
	if empty := rec.snapshot(t0.Add(time.Hour)); empty.Recent != (TrafficCounts{}) || !empty.FirstProblem.IsZero() {
		t.Errorf("an hour later the window still holds %+v", empty.Recent)
	}
}

func TestTrafficRecorderIsBounded(t *testing.T) {
	rec := &trafficRecorder{}
	now := time.Now()
	for i := 0; i < ownTrafficCap+50; i++ {
		rec.record(observation{at: now, outcome: outcomeAnswered})
	}
	if len(rec.recent) != ownTrafficCap {
		t.Errorf("kept %d observations, want the cap %d", len(rec.recent), ownTrafficCap)
	}
	if got := rec.snapshot(now).Session.Requests; got != ownTrafficCap+50 {
		t.Errorf("session lost requests to the cap: %d", got)
	}
}

// The dashboard's fetch branches run on parallel goroutines, all through
// the one transport.
func TestObservingTransportUnderConcurrency(t *testing.T) {
	rec := &trafficRecorder{}
	rt := newObservingTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		code := 200
		if strings.HasSuffix(r.URL.Path, "/bad") {
			code = 503
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	}), rec)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				path := "/ok"
				if i%10 == 0 {
					path = "/bad"
				}
				resp, err := get(t, rt, path)
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.ReadAll(resp.Body)
				resp.Body.Close()
				_ = rec.snapshot(time.Now())
			}
		}(g)
	}
	wg.Wait()
	got := rec.snapshot(time.Now()).Session
	if got.Requests != 800 || got.ServerErrors != 80 {
		t.Errorf("after 8x100 requests, 10%% failing: %+v", got)
	}
}

// New puts the recorder on the one transport GraphQL and REST share, and
// keeps the credential transport underneath it.
func TestNewObservesGraphQLAndREST(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-token-not-real")
	c, err := New("", Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ot, ok := c.rest.Transport.(*observingTransport)
	if !ok {
		t.Fatalf("the REST transport is %T, want the observing transport", c.rest.Transport)
	}
	if _, ok := ot.base.(*oauth2.Transport); !ok {
		t.Fatalf("the observing transport wraps %T, want the credential transport", ot.base)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/graphql" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "bad gateway")
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	// Swapping the base on the shared transport reroutes both clients,
	// which is itself the proof that they share it.
	ot.base = &rewriteHost{host: srv.URL}

	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/rate_limit", nil)
	resp, err := c.rest.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	var q struct{ Viewer struct{ Login string } }
	if err := c.gql.Query(context.Background(), &q, nil); err == nil {
		t.Fatal("the GraphQL query did not reach the failing test server")
	}

	got := c.OwnTraffic(time.Now()).Session
	if got.Requests != 2 || got.ServerErrors != 1 {
		t.Errorf("one REST answer and one GraphQL 502: %+v", got)
	}
}

func TestOwnTrafficWithoutRecorder(t *testing.T) {
	if got := (&Client{}).OwnTraffic(time.Now()); got != (OwnTraffic{}) {
		t.Errorf("a Client built without New reported %+v", got)
	}
	var nilClient *Client
	if got := nilClient.OwnTraffic(time.Now()); got != (OwnTraffic{}) {
		t.Errorf("a nil Client reported %+v", got)
	}
}

// The design's exact strings (#140): one builder for every surface.
func TestTrafficSentence(t *testing.T) {
	tests := []struct {
		name  string
		t     TrafficCounts
		scope TrafficScope
		span  string
		want  string
	}{
		{"server errors", TrafficCounts{Requests: 41, ServerErrors: 3}, ScopeWindow, "in the last 5 min",
			"GitHub answered 3 of your last 41 requests with a server error in the last 5 min"},
		{"resets", TrafficCounts{Requests: 41, Resets: 2}, ScopeWindow, "in the last 5 min",
			"GitHub reset the connection on 2 of your last 41 requests in the last 5 min"},
		{"throttled", TrafficCounts{Requests: 41, Throttled: 2}, ScopeWindow, "in the last 5 min",
			"GitHub throttled 2 of your last 41 requests in the last 5 min"},
		{"two kinds", TrafficCounts{Requests: 41, ServerErrors: 2, Resets: 1}, ScopeWindow, "in the last 5 min",
			"GitHub failed 3 of your last 41 requests in the last 5 min (2 server errors, 1 reset)"},
		{"three kinds", TrafficCounts{Requests: 128, ServerErrors: 3, Resets: 2, Throttled: 1}, ScopeWindow, "in the last 10 min",
			"GitHub failed 6 of your last 128 requests in the last 10 min (3 server errors, 2 resets, 1 throttled)"},
		{"every request failed", TrafficCounts{Requests: 6, ServerErrors: 6}, ScopeWindow, "in the last 2 min",
			"GitHub answered 6 of your last 6 requests with a server error in the last 2 min"},
		{"run, server errors", TrafficCounts{Requests: 5, ServerErrors: 2}, ScopeRun, "",
			"GitHub answered 2 of this run's 5 requests with a server error"},
		{"run, one failure", TrafficCounts{Requests: 5, ServerErrors: 1}, ScopeRun, "",
			"GitHub answered 1 of this run's 5 requests with a server error"},
		{"run, one reset", TrafficCounts{Requests: 5, Resets: 1}, ScopeRun, "",
			"GitHub reset the connection on 1 of this run's 5 requests"},
		{"run, two kinds", TrafficCounts{Requests: 7, ServerErrors: 2, Resets: 1}, ScopeRun, "",
			"GitHub failed 3 of this run's 7 requests (2 server errors, 1 reset)"},
		{"run, its only request", TrafficCounts{Requests: 1, Throttled: 1}, ScopeRun, "",
			"GitHub throttled this run's only request"},
		{"what is not GitHub's side says nothing", TrafficCounts{Requests: 9, GatewayTimeouts: 2, RateLimited: 1, NoAnswer: 3}, ScopeWindow, "in the last 5 min", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.t.Sentence(tt.scope, tt.span); got != tt.want {
				t.Errorf("Sentence =\n  %q\nwant\n  %q", got, tt.want)
			}
		})
	}
}
