package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestClassifyErr pins the reason mapping, especially that transient
// HTTP/2 stream errors (RST_STREAM / GOAWAY from a congested gateway)
// are classified ReasonServer so the UI retries them like a 502.
func TestClassifyErr(t *testing.T) {
	viaPost := func(msg string) error {
		return &url.Error{Op: "Post", URL: "https://api.github.com/graphql", Err: errors.New(msg)}
	}
	ctx := context.Background()
	cases := []struct {
		name string
		err  error
		want FetchErrorReason
	}{
		{"http2 stream cancel from peer", errors.New("stream error: stream ID 25; CANCEL; received from peer"), ReasonServer},
		{"http2 internal error", errors.New("http2: server sent GOAWAY and closed the connection"), ReasonServer},
		{"502 bad gateway", errors.New(`non-200 OK status code: 502 Bad Gateway body: "<html>..."`), ReasonServer},
		{"503", errors.New("503 Service Unavailable"), ReasonServer},
		{"504", errors.New(`non-200 OK status code: 504 Gateway Timeout body: ""`), ReasonServer},
		{"a 5xx whose body holds other words and numbers", errors.New(`non-200 OK status code: 502 Bad Gateway body: "<html>beof 401 stls 404"`), ReasonServer},
		{"another status whose body holds network words", errors.New(`non-200 OK status code: 400 Bad Request body: "<html>beof stls"`), ReasonUnknown},
		{"http2 connection lost on this side", errors.New("http2: client connection lost"), ReasonServer},
		{"primary rate limit", errors.New("API rate limit exceeded"), ReasonRateLimitPrimary},
		{"secondary rate limit", errors.New("you have exceeded a secondary rate limit"), ReasonRateLimitSecondary},
		{"bad credentials", errors.New("401 Bad credentials"), ReasonAuth},
		{"expired or revoked token (401 body)", errors.New(`non-200 OK status code: 401 Unauthorized body: "{\"message\":\"Bad credentials\"}"`), ReasonAuth},
		{"classic PAT missing a scope", errors.New("Your token has not been granted the required scopes to execute this query. The 'starredRepositories' field requires one of the following scopes: ['read:user'], but your token has only been granted the: ['repo'] scopes."), ReasonAuthScope},
		{"fine-grained PAT missing a permission", errors.New("Resource not accessible by personal access token"), ReasonAuthScope},
		{"REST admin-rights 403", errors.New("Must have admin rights to Repository."), ReasonAuthScope},
		{"graphql not-found (deleted or renamed)", errors.New("Could not resolve to a Repository with the name 'owner/gone'."), ReasonNotFound},
		{"rest 404", errors.New(`non-200 OK status code: 404 Not Found body: "{\"message\":\"Not Found\"}"`), ReasonNotFound},
		{"network unreachable", errors.New("dial tcp: network is unreachable"), ReasonNetwork},
		{"tls handshake", errors.New("tls: handshake failure"), ReasonNetwork},
		{"unknown", errors.New("something weird happened"), ReasonUnknown},
		// Digits that are not a status (#282): a stream's number, in the
		// *url.Error the client returns, a pull request's in the URL, and
		// the request ID GitHub quotes.
		{"reset on stream 3", viaPost("stream error: stream ID 3; CANCEL; received from peer"), ReasonServer},
		{"reset on stream 401", viaPost("stream error: stream ID 401; CANCEL; received from peer"), ReasonServer},
		{"reset on stream 4013", viaPost("stream error: stream ID 4013; REFUSED_STREAM; received from peer"), ReasonServer},
		{"reset on stream 14041", viaPost("stream error: stream ID 14041; INTERNAL_ERROR; received from peer"), ReasonServer},
		{"reset on stream 401, body half read", errors.New("stream error: stream ID 401; CANCEL; received from peer"), ReasonServer},
		{"GOAWAY after stream 401", viaPost("http2: server sent GOAWAY and closed the connection; LastStreamID=401, ErrCode=NO_ERROR"), ReasonServer},
		{"GOAWAY with a debug string", viaPost(`http2: server sent GOAWAY and closed the connection; LastStreamID=1, ErrCode=ENHANCE_YOUR_CALM, debug="tls 404 too_many_requests"`), ReasonServer},
		{"network failure on pull request 401", &url.Error{Op: "Get", URL: "https://api.github.com/repos/octocat/proj/pulls/401/files", Err: errors.New("dial tcp: lookup api.github.com: no such host")}, ReasonNetwork},
		{"GitHub's own error, 401 and 404 in the request ID", errors.New("Something went wrong while executing your query. Please include `0401:3C5F:1A2B:404C:6502` when reporting this issue."), ReasonUnknown},
		{"a repository named like an HTTP/2 error", errors.New("Could not resolve to a Repository with the name 'octocat/goaway'."), ReasonNotFound},
		{"nil", nil, ReasonUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classifyErr(ctx, c.err); got != c.want {
				t.Errorf("classifyErr(%q) = %d, want %d", c.err, got, c.want)
			}
		})
	}
}

// TestResetOnStream401 reaches the case of #282 the way a session does:
// two hundred requests on one HTTP/2 connection, then one GitHub resets.
// Client streams are numbered 1, 3, 5, …, so the 201st is stream 401.
func TestResetOnStream401(t *testing.T) {
	var served atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if served.Add(1) == 201 {
			panic(http.ErrAbortHandler) // net/http answers with a RST_STREAM
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client := srv.Client()
	client.Timeout = 10 * time.Second
	var err error
	for range 201 {
		if err != nil {
			t.Fatalf("request %d failed before the reset: %v", served.Load(), err)
		}
		var resp *http.Response
		if resp, err = client.Get(srv.URL); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	if err == nil || !strings.Contains(err.Error(), "stream ID 401;") {
		t.Fatalf("err = %v, want a reset on stream 401", err)
	}
	if got := classifyErr(context.Background(), err); got != ReasonServer {
		t.Errorf("classifyErr(%q) = %d, want ReasonServer", err, got)
	}
}

// TestMissingScopes pins the scope-name extraction from GitHub's
// insufficient-scopes wording: required scopes are captured, the
// "granted the:" list is not, and names are sanitized, deduped and
// capped since they ride inside a GitHub-controlled error body.
func TestMissingScopes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"single scope", errors.New("The 'starredRepositories' field requires one of the following scopes: ['read:user'], but your token has only been granted the: ['repo'] scopes."), []string{"read:user"}},
		{"multiple scopes, deduped", errors.New("requires one of the following scopes: ['read:user', 'user:email', 'read:user']"), []string{"read:user", "user:email"}},
		{"granted list is not mistaken for required", errors.New("requires one of the following scopes: ['read:org'], but your token has only been granted the: ['repo', 'gist'] scopes."), []string{"read:org"}},
		{"no scope list in the message", errors.New("401 Bad credentials"), nil},
		{"nil error", nil, nil},
		{"hostile scope name is sanitized", errors.New("following scopes: ['read:user\x1b[2J\x1b[31m']"), []string{"read:user"}},
		{"capped at six", errors.New("following scopes: ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h']"), []string{"a", "b", "c", "d", "e", "f"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := MissingScopes(c.err); !reflect.DeepEqual(got, c.want) {
				t.Errorf("MissingScopes(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}
