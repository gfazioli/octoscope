package github

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// apiTransport digs out of the client the transport New built, so that a
// New that stopped using proxyAwareTransport would fail these tests.
func apiTransport(t *testing.T, c *Client) *http.Transport {
	t.Helper()
	base := c.rest.Transport.(*observingTransport).base
	if o, ok := base.(*oauth2.Transport); ok {
		base = o.Base
	}
	tr, ok := base.(*http.Transport)
	if !ok {
		t.Fatalf("New's transport is a %T, want *http.Transport", base)
	}
	return tr
}

// throughProxy points that transport at proxy.
func throughProxy(t *testing.T, c *Client, proxy string) *http.Transport {
	t.Helper()
	tr := apiTransport(t, c)
	u, err := url.Parse(proxy)
	if err != nil {
		t.Fatal(err)
	}
	tr.Proxy = http.ProxyURL(u)
	return tr
}

// newProxyTestClients builds the two clients New can return.
func newProxyTestClients(t *testing.T) map[string]*Client {
	t.Helper()
	t.Setenv("GITHUB_TOKEN", "test-token-not-used")
	authed, err := New("", Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("PATH", t.TempDir()) // no gh to ask
	anonymous, err := New("octocat", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !authed.authenticated || anonymous.authenticated {
		t.Fatalf("authenticated = %v / %v, want true / false", authed.authenticated, anonymous.authenticated)
	}
	return map[string]*Client{"authenticated": authed, "anonymous": anonymous}
}

// A proxy that refuses the CONNECT is the proxy's failure, whatever the
// status (#281): never GitHub's hiccup, never a rejected token, and not
// worth a retry.
func TestProxyRefusingTheConnectIsNotGitHub(t *testing.T) {
	for _, tc := range []struct {
		code   int
		status string
	}{
		{502, "502 Bad Gateway"},
		{503, "503 Service Unavailable"},
		{407, "407 Proxy Authentication Required"},
		{401, "401 Unauthorized"},
		{404, "404 Not Found"},
		{299, "299"},
	} {
		for name, c := range newProxyTestClients(t) {
			t.Run(tc.status+"/"+name, func(t *testing.T) {
				var connects, other atomic.Int64
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodConnect || r.Host != "api.github.com:443" {
						other.Add(1)
					}
					connects.Add(1)
					w.WriteHeader(tc.code)
				}))
				defer proxy.Close()
				throughProxy(t, c, proxy.URL)

				attempts := 0
				_, err := RetryTransient(func(ctx context.Context) (*Stats, error) {
					attempts++
					return c.FetchStats(ctx)
				}, TransientAttempts, time.Millisecond, 10*time.Second)

				var fe *FetchError
				if !errors.As(err, &fe) || fe.Reason != ReasonProxy {
					t.Fatalf("FetchStats err = %v, want a FetchError with ReasonProxy", err)
				}
				var refused *ProxyRefusedError
				if !errors.As(err, &refused) || refused.Status() != tc.status {
					t.Errorf("the error does not carry the proxy's %q: %v", tc.status, err)
				}
				if attempts != 1 {
					t.Errorf("fetched %d times, want 1: the proxy will say the same thing again", attempts)
				}
				if connects.Load() == 0 || other.Load() != 0 {
					t.Errorf("the proxy saw %d CONNECTs and %d other requests; want some and none", connects.Load(), other.Load())
				}
				if got := c.OwnTraffic(time.Now()).Session; got.GitHubSide() != 0 || got.NoAnswer != got.Requests {
					t.Errorf("own traffic = %+v, want every request unanswered and none on GitHub", got)
				}
			})
		}
	}
}

// The transport New builds is the default one in everything but the hook:
// the proxy comes from the environment, HTTP/2 is still asked for, and a
// request that hangs is given up on before the whole fetch is.
func TestNewKeepsTheDefaultTransportsBehaviour(t *testing.T) {
	for name, c := range newProxyTestClients(t) {
		tr := apiTransport(t, c)
		if reflect.ValueOf(tr.Proxy).Pointer() != reflect.ValueOf(http.ProxyFromEnvironment).Pointer() {
			t.Errorf("%s: the proxy does not come from the environment", name)
		}
		if !tr.ForceAttemptHTTP2 {
			t.Errorf("%s: HTTP/2 is off", name)
		}
		if c.rest.Timeout != requestTimeout {
			t.Errorf("%s: a request may take %v, want %v", name, c.rest.Timeout, requestTimeout)
		}
	}
}

// A request GitHub never answers ends at the client's own timeout, whatever
// is left of the fetch's, and reads as the network.
func TestHungRequestEndsAtTheRequestTimeout(t *testing.T) {
	hang := make(chan struct{})
	c := newRoutingGQLClient(t, func(string) (int, string) { <-hang; return 200, `{}` })
	defer close(hang)
	c.rest.Timeout = 50 * time.Millisecond

	start := time.Now()
	_, err := c.FetchStats(context.Background())
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Reason != ReasonNetwork {
		t.Fatalf("FetchStats err = %v, want ReasonNetwork", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("gave up after %v", d)
	}
}

// Watched repositories load in batches, and on a network that answers
// nothing only the first batch is waited for: the dashboard's error is not
// held back by a second one.
func TestHungWatchedReposWaitOnce(t *testing.T) {
	was := requestTimeout
	requestTimeout = 100 * time.Millisecond
	defer func() { requestTimeout = was }()

	var asked atomic.Int64
	hang := make(chan struct{})
	c := newRoutingGQLClient(t, func(string) (int, string) { asked.Add(1); <-hang; return 200, `{}` })
	defer close(hang)
	c.rest.Timeout = requestTimeout

	var refs []string
	for i := range 3 * watchedRepoConcurrency {
		refs = append(refs, fmt.Sprintf("octocat/r%d", i))
	}
	repos, skipped := c.FetchWatchedRepos(context.Background(), refs)
	if len(repos) != 0 || len(skipped) != 0 {
		t.Errorf("got %d repositories and %d skipped refs from a network that answers nothing", len(repos), len(skipped))
	}
	if n := asked.Load(); n == 0 || n > watchedRepoConcurrency {
		t.Errorf("%d requests went out, want the first batch of %d at most", n, watchedRepoConcurrency)
	}
}

// A proxy that opens the tunnel is out of the way: the answer is GitHub's
// and is read as GitHub's, a 502 included.
func TestProxyThatConnectsChangesNothing(t *testing.T) {
	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer github.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := net.Dial("tcp", strings.TrimPrefix(github.URL, "https://"))
		if err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusOK)
		down, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		go func() { _, _ = io.Copy(up, buf); _ = up.Close() }()
		_, _ = io.Copy(down, up)
		_ = down.Close()
	}))
	defer proxy.Close()

	for name, c := range newProxyTestClients(t) {
		t.Run(name, func(t *testing.T) {
			tr := throughProxy(t, c, proxy.URL)
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // the test server's own certificate
			defer tr.CloseIdleConnections()
			_, err := c.FetchStats(context.Background())
			var fe *FetchError
			if !errors.As(err, &fe) || fe.Reason != ReasonServer {
				t.Fatalf("FetchStats err = %v, want GitHub's 502 as ReasonServer", err)
			}
			if got := c.OwnTraffic(time.Now()).Session; got.ServerErrors == 0 || got.NoAnswer != 0 {
				t.Errorf("own traffic = %+v, want GitHub's server errors", got)
			}
		})
	}
}
