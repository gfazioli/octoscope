package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ProxyRefusedError is an HTTP proxy answering octoscope's CONNECT with
// anything but a 200. The request never left the local side: GitHub was
// not asked, so nothing about this failure is GitHub's.
//
// It exists because net/http reports the refusal as a bare error whose
// whole text is the proxy's status line without its code ("Bad Gateway"),
// which reads exactly like an answer from GitHub. The transport's own hook
// sees the response itself, so nothing has to be guessed from the wording.
type ProxyRefusedError struct {
	StatusCode int
}

// Status is the proxy's answer in the standard wording ("502 Bad
// Gateway"), or the bare code for one Go has no name for. The proxy's own
// reason phrase is left out: it is free text from an unknown host.
func (e *ProxyRefusedError) Status() string {
	return strings.TrimSpace(fmt.Sprintf("%d %s", e.StatusCode, http.StatusText(e.StatusCode)))
}

func (e *ProxyRefusedError) Error() string {
	return "the proxy refused the connection: " + e.Status()
}

// proxyAwareTransport is http.DefaultTransport with a refused CONNECT
// reported as a *ProxyRefusedError. A clone, so nothing else in the
// process is affected; the proxy itself still comes from the environment
// (HTTPS_PROXY / NO_PROXY).
func proxyAwareTransport() http.RoundTripper {
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t := def.Clone()
	t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, res *http.Response) error {
		if res.StatusCode != http.StatusOK {
			return &ProxyRefusedError{StatusCode: res.StatusCode}
		}
		return nil
	}
	return t
}
