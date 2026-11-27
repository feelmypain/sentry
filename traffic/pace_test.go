package traffic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/feelmypain/sentry/egress"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func startProxy(t *testing.T, extra ...mproxy.Addon) (*Traffic, *sink, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	tr, err := Open(t.TempDir(), addr)
	if err != nil {
		t.Fatal(err)
	}
	s := tr.proxy.Addons[0].(*sink)
	for _, a := range extra {
		tr.proxy.AddAddon(a)
	}
	go func() { _ = tr.Start() }()
	t.Cleanup(func() {
		_ = tr.Close()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, dialErr := net.Dial("tcp", addr)
		if dialErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("proxy did not listen on %s: %v", addr, dialErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return tr, s, "http://" + addr
}

func proxyClient(t *testing.T, tr *Traffic, proxyURL string) *http.Client {
	t.Helper()
	pem, err := os.ReadFile(tr.CACertPath())
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("no CA in", tr.CACertPath())
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(u),
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
	}
}

func markedCount(s *sink) int {
	n := 0
	s.paced.Range(func(any, any) bool { n++; return true })
	return n
}

func TestMarkProxyURLAndIsPaceMarker(t *testing.T) {
	got := MarkProxyURL("http://127.0.0.1:8788")
	want := "http://sentry-pace:sentry-pace@127.0.0.1:8788"
	if got != want {
		t.Fatalf("MarkProxyURL = %q, want %q", got, want)
	}
	// Existing userinfo is preserved unchanged.
	existing := "http://alice:secret@127.0.0.1:8788"
	if MarkProxyURL(existing) != existing {
		t.Fatalf("MarkProxyURL overwrote existing userinfo")
	}

	validHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(PaceUser+":"+PaceUser))
	userOnlyHeader := "basic " + base64.StdEncoding.EncodeToString([]byte(PaceUser+":"))
	otherHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("other:pass"))
	if !IsPaceMarker(validHeader) || !IsPaceMarker(userOnlyHeader) {
		t.Fatalf("IsPaceMarker rejected valid marker headers")
	}
	if IsPaceMarker(otherHeader) || IsPaceMarker("Bearer "+PaceUser) || IsPaceMarker("") || IsPaceMarker("Basic !!!") {
		t.Fatalf("IsPaceMarker accepted invalid header")
	}
}

func TestSinkStripsAndMarks(t *testing.T) {
	prevPace, prevProf := paceHostFn, currentProfileFn
	t.Cleanup(func() { paceHostFn, currentProfileFn = prevPace, prevProf })
	currentProfileFn = func() egress.Profile { return egress.ProfileOff }

	s := &sink{}
	flow := func(method, auth string, conn *mproxy.ClientConn) *mproxy.Flow {
		u, _ := url.Parse("http://a.example/")
		h := http.Header{}
		if auth != "" {
			h.Set("Proxy-Authorization", auth)
		}
		return &mproxy.Flow{
			Request:     &mproxy.Request{Method: method, URL: u, Header: h},
			ConnContext: &mproxy.ConnContext{ClientConn: conn},
		}
	}

	f := flow(http.MethodGet, "Basic "+base64.StdEncoding.EncodeToString([]byte("user:pass")), &mproxy.ClientConn{})
	s.Requestheaders(f)
	if f.Request.Header.Get("Proxy-Authorization") != "" || markedCount(s) != 0 {
		t.Fatalf("foreign credentials: header=%q marks=%d", f.Request.Header.Get("Proxy-Authorization"), markedCount(s))
	}

	conn := &mproxy.ClientConn{}
	conn.Id[0] = 1
	marker := "Basic " + base64.StdEncoding.EncodeToString([]byte(PaceUser+":"+PaceUser))
	f = flow(http.MethodConnect, marker, conn)
	s.Requestheaders(f)
	if f.Request.Header.Get("Proxy-Authorization") != "" || markedCount(s) != 1 {
		t.Fatalf("marker on CONNECT: header=%q marks=%d", f.Request.Header.Get("Proxy-Authorization"), markedCount(s))
	}
	s.ClientDisconnected(conn)
	if markedCount(s) != 0 {
		t.Fatal("mark kept after disconnect")
	}
}

func TestProxyPacingMarkedUnmarkedAndHeaderStripping(t *testing.T) {
	type paceEvent struct {
		host       string
		released   bool
		statusCode int
		retryAfter string
	}
	var mu sync.Mutex
	var events []*paceEvent

	prevPace, prevProf := paceHostFn, currentProfileFn
	t.Cleanup(func() { paceHostFn, currentProfileFn = prevPace, prevProf })
	currentProfileFn = func() egress.Profile { return egress.Profile("quiet") }
	paceHostFn = func(ctx context.Context, host string) (func(int, string), error) {
		ev := &paceEvent{host: host}
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
		return func(statusCode int, retryAfter string) {
			mu.Lock()
			ev.released = true
			ev.statusCode = statusCode
			ev.retryAfter = retryAfter
			mu.Unlock()
		}, nil
	}

	var leakMu sync.Mutex
	leaked := map[string]string{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get("Proxy-Authorization"); v != "" {
			leakMu.Lock()
			leaked[r.URL.Path] = v
			leakMu.Unlock()
		}
		if r.URL.Path == "/limited" {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "slow down")
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	plainSrv := httptest.NewServer(handler)
	defer plainSrv.Close()
	unmarkedSrv := httptest.NewServer(handler)
	defer unmarkedSrv.Close()
	tlsSrv := httptest.NewTLSServer(handler)
	defer tlsSrv.Close()
	tlsURL := strings.Replace(tlsSrv.URL, "127.0.0.1", "localhost", 1)

	tr, s, proxyURL := startProxy(t)
	markedClient := proxyClient(t, tr, MarkProxyURL(proxyURL))
	unmarkedClient := proxyClient(t, tr, proxyURL)

	doGet := func(c *http.Client, target string, wantStatus int) {
		t.Helper()
		resp, err := c.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("GET %s status=%d, want %d", target, resp.StatusCode, wantStatus)
		}
	}

	doGet(markedClient, plainSrv.URL+"/ok", http.StatusOK)
	doGet(markedClient, plainSrv.URL+"/limited", http.StatusTooManyRequests)
	doGet(unmarkedClient, unmarkedSrv.URL+"/unmarked", http.StatusOK)
	doGet(markedClient, tlsURL+"/tls1", http.StatusOK)
	doGet(markedClient, tlsURL+"/tls2", http.StatusOK)

	// Verify only marked requests were paced (2 plain HTTP + 2 HTTPS = 4; unmarked = 0).
	mu.Lock()
	if len(events) != 4 {
		t.Fatalf("paced %d requests, want 4", len(events))
	}
	plainHost := strings.TrimPrefix(plainSrv.URL, "http://")
	tlsHost := strings.TrimPrefix(tlsURL, "https://")
	for i, ev := range events {
		if !ev.released {
			t.Fatalf("event %d (%s) was not released", i, ev.host)
		}
	}
	if events[0].host != plainHost || events[0].statusCode != http.StatusOK {
		t.Fatalf("event 0 = %+v, want host=%s status=200", events[0], plainHost)
	}
	if events[1].host != plainHost || events[1].statusCode != http.StatusTooManyRequests || events[1].retryAfter != "7" {
		t.Fatalf("event 1 = %+v, want host=%s status=429 retryAfter=7", events[1], plainHost)
	}
	if events[2].host != tlsHost || events[3].host != tlsHost {
		t.Fatalf("tls events = %+v, %+v, want host=%s", events[2], events[3], tlsHost)
	}
	mu.Unlock()

	leakMu.Lock()
	if len(leaked) != 0 {
		t.Fatalf("Proxy-Authorization leaked upstream: %v", leaked)
	}
	leakMu.Unlock()

	rows, err := tr.Search("", 0, 100)
	if err != nil || len(rows) != 5 {
		t.Fatalf("recorded %d exchanges (err=%v), want 5", len(rows), err)
	}
	for _, r := range rows {
		reqText, _, err := tr.Get(r.ID)
		if err != nil || strings.Contains(strings.ToLower(reqText), "proxy-authorization") {
			t.Fatalf("recorded request %s leaked Proxy-Authorization (err=%v):\n%s", r.ID, err, reqText)
		}
	}

	markedClient.CloseIdleConnections()
	unmarkedClient.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for markedCount(s) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d pace marks left after clients closed", markedCount(s))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProxyPacingOffSkipsPaceHost(t *testing.T) {
	called := 0
	prevPace, prevProf := paceHostFn, currentProfileFn
	t.Cleanup(func() { paceHostFn, currentProfileFn = prevPace, prevProf })
	currentProfileFn = func() egress.Profile { return egress.ProfileOff }
	paceHostFn = func(ctx context.Context, host string) (func(int, string), error) {
		called++
		return func(int, string) {}, nil
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	tr, _, proxyURL := startProxy(t)
	c := proxyClient(t, tr, MarkProxyURL(proxyURL))
	resp, err := c.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	if called != 0 {
		t.Fatalf("paceHost called %d times under ProfileOff, want 0", called)
	}
}

func TestSinkReleasesPaceOnRequestError(t *testing.T) {
	var released bool
	var gotStatus int
	prevPace, prevProf := paceHostFn, currentProfileFn
	t.Cleanup(func() { paceHostFn, currentProfileFn = prevPace, prevProf })
	currentProfileFn = func() egress.Profile { return egress.Profile("quiet") }
	paceHostFn = func(ctx context.Context, host string) (func(int, string), error) {
		return func(statusCode int, retryAfter string) {
			released = true
			gotStatus = statusCode
		}, nil
	}

	s := &sink{}
	conn := &mproxy.ClientConn{}
	conn.Id[0] = 7
	u, _ := url.Parse("http://target.example/fail")
	marker := "Basic " + base64.StdEncoding.EncodeToString([]byte(PaceUser+":"+PaceUser))
	f := &mproxy.Flow{
		Request:     &mproxy.Request{Method: http.MethodGet, URL: u, Header: http.Header{"Proxy-Authorization": []string{marker}}},
		ConnContext: &mproxy.ConnContext{ClientConn: conn},
	}
	s.Requestheaders(f)
	s.RequestError(f, errors.New("connection refused"))
	if !released || gotStatus != 0 {
		t.Fatalf("RequestError release: released=%v status=%d, want true, 0", released, gotStatus)
	}
}
