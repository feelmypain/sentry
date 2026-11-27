package traffic

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/feelmypain/sentry/db"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// sink is the go-mitmproxy addon that strips Proxy-Authorization, paces marked
// client connections, and records completed exchanges.
type sink struct {
	mproxy.BaseAddon
	t            *Traffic
	paced        sync.Map // ClientConn.Id -> struct{}
	paceReleases sync.Map // *mproxy.Flow -> func(int, string)
}

func (s *sink) Response(f *mproxy.Flow) {
	s.finishPace(f)
	if f == nil || f.Request == nil || f.Response == nil || s.t == nil || s.t.stopping() {
		return
	}
	s.t.record(f)
}

// RequestError fires when a request through an established MITM tunnel fails. If
// the failure looks proxy/protocol-caused (h2 quirks, HEAD-with-body, protocol
// errors) — not a plain target-unreachable error — we flag the host for
// transparent passthrough so future requests to it succeed instead of dying.
func (s *sink) RequestError(f *mproxy.Flow, err error) {
	s.finishPace(f)
	if s.t != nil {
		s.t.maybePassthrough(f, err)
	}
}

// passthroughTTL is how long a host stays tunneled after a proxy-caused MITM
// failure so transient TLS/protocol failures recover automatically.
const passthroughTTL = 1 * time.Minute

// maybePassthrough marks a host to be tunneled transparently on the next
// connection for passthroughTTL, but only for errors the proxy itself caused —
// a target that is simply down/filtered would fail without us too, and must
// stay MITM'd+recorded.
func (t *Traffic) maybePassthrough(f *mproxy.Flow, err error) {
	if err == nil || f == nil || f.Request == nil || f.Request.URL == nil || !proxyCausedErr(err) {
		return
	}
	host := f.Request.URL.Hostname()
	if host == "" {
		return
	}
	if t.tunneling(host) {
		return
	}
	until := time.Now().Add(passthroughTTL)
	if _, loaded := t.pass.LoadOrStore(host, until); !loaded {
		log.Printf("[traffic] MITM with %s failed, switching to passthrough for %s (this host will connect directly to the target and not be recorded until the window expires): %v", host, passthroughTTL, err)
	}
}

// tunneling reports whether host is inside an unexpired passthrough mark.
// An expired mark is removed so the next connection tries interception again.
func (t *Traffic) tunneling(host string) bool {
	v, ok := t.pass.Load(host)
	if !ok {
		return false
	}
	until, ok := v.(time.Time)
	if !ok || !time.Now().Before(until) {
		t.pass.CompareAndDelete(host, v)
		return false
	}
	return true
}

// proxyCausedErr reports whether err indicates the interception layer (not the
// target) is at fault — HTTP/2 handling, HEAD-with-body, or a protocol violation.
func proxyCausedErr(err error) bool {
	s := strings.ToLower(err.Error())
	for _, p := range []string{"head request", "http2", "http/2", "protocol error", "protocol_error", "malformed"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// record persists one exchange entirely in SQLite: metadata, bodies and the
// full-text index. Nothing is written to a per-request directory — only bodies
// above maxInlineBody spill to the content-addressed blob store.
func (t *Traffic) record(f *mproxy.Flow) {
	if t.stopping() {
		return
	}
	host := f.Request.URL.Hostname()
	method := f.Request.Method
	tmpl := db.TemplatePath(f.Request.URL.EscapedPath())
	n := t.seq.Add(1)
	now := time.Now()
	id := fmt.Sprintf("%d-%04d", now.Unix(), n%10000)

	ct := f.Response.Header.Get("Content-Type")
	rawURL := f.Request.URL.String()
	reqHead := fmt.Sprintf("%s %s %s\n%s", method, f.Request.URL.RequestURI(), f.Request.Proto, requestHeaderLines(f.Request))
	respHead := fmt.Sprintf("HTTP %d\n%s", f.Response.StatusCode, headerLines(f.Response.Header))

	// Bodies are hashed and spilled outside wmu so disk I/O never stalls other
	// SQLite writers. spill() registers spilled hashes in inflightBlobs before
	// writing so concurrent gcBlobs() cannot delete them prior to commit.
	reqB := t.spill(f.Request.Body, f.Request.Header.Get("Content-Type"))
	defer t.releaseInflightBlob(reqB.hash)
	respB := t.spill(f.Response.Body, ct)
	defer t.releaseInflightBlob(respB.hash)

	// The write lock serializes SQLite writes against deletions, reclamation,
	// and Close() so a late proxy callback never touches a closed database handle.
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if t.stopping() {
		return
	}

	if err := t.insertExchangeLocked(id, now.Unix(), host, method, tmpl, rawURL, f.Response.StatusCode, ct,
		len(f.Request.Body), len(f.Response.Body), reqHead, reqB, respHead, respB); err != nil {
		log.Printf("[traffic] failed to record %s: %v", rawURL, err)
	}
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func headerLines(h map[string][]string) string {
	var b strings.Builder
	for k, vs := range h {
		for _, v := range vs {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// requestHeaderLines restores the HTTP Host header, which net/http stores on
// Request.Host rather than in Header. Keeping it in request.http makes the raw
// capture complete and directly replayable. Proxy-Authorization is stripped so
// proxy credentials and pace markers never appear in captured traffic.
func requestHeaderLines(req *mproxy.Request) string {
	headers := req.Header.Clone()
	headers.Del("Host")
	headers.Del("Proxy-Authorization")
	host := req.URL.Host
	if raw := req.Raw(); raw != nil && strings.TrimSpace(raw.Host) != "" {
		host = raw.Host
	}
	var b strings.Builder
	if host = strings.TrimSpace(host); host != "" {
		b.WriteString("Host: ")
		b.WriteString(host)
		b.WriteByte('\n')
	}
	b.WriteString(headerLines(headers))
	return b.String()
}
