package traffic

import (
	"context"
	"encoding/base64"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/feelmypain/sentry/egress"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// PaceUser is the Basic-auth username identifying proxy connections whose
// requests should be paced through the egress governor (e.g. Bash tool calls
// routed via HTTP_PROXY/HTTPS_PROXY). Unmarked connections (WebFetch, enrich,
// custom HTTP tools that already go through egress.Do) are not double-paced.
const PaceUser = "sentry-pace"

// paceWaitMax bounds how long a single proxied request waits for pacing before
// proceeding unpaced so a command never hangs indefinitely.
const paceWaitMax = 30 * time.Second

// Package-level hooks to allow unit tests to exercise proxy pacing behavior
// without mutating global egress state.
var (
	paceHostFn       = egress.PaceHost
	currentProfileFn = egress.CurrentProfile
)

// MarkProxyURL returns raw with PaceUser Basic-auth userinfo attached so the
// recording proxy paces requests on connections using this proxy URL. Returns
// raw unchanged if it does not parse, has no host, or already carries userinfo.
func MarkProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return raw
	}
	u.User = url.UserPassword(PaceUser, PaceUser)
	return u.String()
}

// IsPaceMarker reports whether a Proxy-Authorization header carries Basic
// credentials whose username equals PaceUser.
func IsPaceMarker(proxyAuthorization string) bool {
	scheme, enc, ok := strings.Cut(strings.TrimSpace(proxyAuthorization), " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return false
	}
	user, _, _ := strings.Cut(string(dec), ":")
	return user == PaceUser
}

// Requestheaders runs for every request the proxy sees: CONNECT tunnel setup,
// each request inside an intercepted tunnel, and each plain-HTTP request.
// Proxy-Authorization is always stripped before forwarding or recording so
// credentials and pace markers never leak upstream or into stored traffic.
// Connections presenting Basic auth with username PaceUser are marked so their
// target requests are paced via egress.PaceHost before forwarding upstream.
func (s *sink) Requestheaders(f *mproxy.Flow) {
	if f == nil || f.Request == nil {
		return
	}
	var auth string
	if f.Request.Header != nil {
		auth = f.Request.Header.Get("Proxy-Authorization")
		f.Request.Header.Del("Proxy-Authorization")
	}
	if f.ConnContext == nil || f.ConnContext.ClientConn == nil {
		return
	}
	connID := f.ConnContext.ClientConn.Id
	if IsPaceMarker(auth) {
		s.paced.Store(connID, struct{}{})
	}
	if f.Request.Method == http.MethodConnect || f.Request.URL == nil {
		return
	}
	if _, marked := s.paced.Load(connID); marked {
		s.paceFlow(f)
	}
}

// ClientDisconnected drops any pacing mark associated with a closed client.
func (s *sink) ClientDisconnected(c *mproxy.ClientConn) {
	if c != nil {
		s.paced.Delete(c.Id)
	}
}

// paceFlow waits on egress.PaceHost for the request's target host and registers
// the release callback to fire once the flow completes (via Response,
// RequestError, or flow completion for streamed/SSE/early responses).
func (s *sink) paceFlow(f *mproxy.Flow) {
	if currentProfileFn() == egress.ProfileOff {
		return
	}
	ctx := context.Background()
	if raw := f.Request.Raw(); raw != nil {
		ctx = raw.Context()
	}
	ctx, cancel := context.WithTimeout(ctx, paceWaitMax)
	defer cancel()

	host := paceHostKey(f.Request.URL)
	release, err := paceHostFn(ctx, host)
	if err != nil {
		log.Printf("[traffic] pacing request to %s stopped waiting (%v); sending unpaced", host, err)
		if release != nil {
			release(0, "")
		}
		return
	}
	if release == nil {
		return
	}
	s.paceReleases.Store(f, release)
	if done := f.Done(); done != nil {
		go func() {
			<-done
			s.finishPace(f)
		}()
	}
}

// finishPace invokes a flow's registered egress release callback at most once,
// reporting the observed HTTP status code and Retry-After header when present.
func (s *sink) finishPace(f *mproxy.Flow) {
	if f == nil {
		return
	}
	v, ok := s.paceReleases.LoadAndDelete(f)
	if !ok {
		return
	}
	release := v.(func(int, string))
	var statusCode int
	var retryAfter string
	if f.Response != nil {
		statusCode = f.Response.StatusCode
		if f.Response.Header != nil {
			retryAfter = f.Response.Header.Get("Retry-After")
		}
	}
	release(statusCode, retryAfter)
}

func paceHostKey(u *url.URL) string {
	h, p := strings.ToLower(u.Hostname()), u.Port()
	if p == "" || (u.Scheme == "http" && p == "80") || (u.Scheme == "https" && p == "443") {
		return h
	}
	return net.JoinHostPort(h, p)
}
