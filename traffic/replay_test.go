package traffic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type replayEcho struct {
	Method        string `json:"method"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	Custom        string `json:"custom"`
	Connection    string `json:"connection"`
	ContentLength int64  `json:"content_length"`
	Body          string `json:"body"`
	Host          string `json:"host"`
	XHop          string `json:"x_hop"`
	ProxyAuth     string `json:"proxy_auth"`
}

func replayEchoHandler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Echo", "yes")
	_ = json.NewEncoder(w).Encode(replayEcho{
		Method:        r.Method,
		Path:          r.URL.Path,
		Query:         r.URL.RawQuery,
		Custom:        r.Header.Get("X-Custom"),
		Connection:    r.Header.Get("Connection"),
		ContentLength: r.ContentLength,
		Body:          string(b),
		Host:          r.Host,
		XHop:          r.Header.Get("X-Hop"),
		ProxyAuth:     r.Header.Get("Proxy-Authorization"),
	})
}

func decodeReplayEcho(t *testing.T, res *ReplayResponse) replayEcho {
	t.Helper()
	var e replayEcho
	if err := json.Unmarshal([]byte(res.Body), &e); err != nil {
		t.Fatalf("decode echo: %v in %q", err, res.Body)
	}
	return e
}

func TestReplayDirectAndThroughProxy(t *testing.T) {
	tr, _, proxyURL := startProxy(t)
	plain := httptest.NewServer(http.HandlerFunc(replayEchoHandler))
	t.Cleanup(plain.Close)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(replayEchoHandler))
	t.Cleanup(tlsSrv.Close)
	tlsURL := strings.Replace(tlsSrv.URL, "127.0.0.1", "localhost", 1)

	cases := []struct {
		name      string
		base      string
		proxyAddr string
		recorded  bool
	}{
		{"direct-http", plain.URL, "", false},
		{"direct-https", tlsURL, "", false},
		{"proxy-http", plain.URL, proxyURL, true},
		{"proxy-https", tlsURL, proxyURL, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.base + "/edited/" + tc.name + "?q=1&r=two"
			res, err := Replay(t.Context(), ReplayRequest{
				Method: "PATCH",
				URL:    target,
				Headers: map[string][]string{
					"X-Custom":     {"edited"},
					"Content-Type": {"text/plain"},
				},
				Body: "edited body",
			}, tc.proxyAddr)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != 200 || res.Truncated || res.BodyBase64 || res.FinalURL != target {
				t.Fatalf("unexpected response: status=%d truncated=%v b64=%v final=%q", res.StatusCode, res.Truncated, res.BodyBase64, res.FinalURL)
			}
			if len(res.Headers["X-Echo"]) == 0 || res.Headers["X-Echo"][0] != "yes" {
				t.Fatalf("missing X-Echo header: %+v", res.Headers)
			}
			got := decodeReplayEcho(t, res)
			if got.Method != "PATCH" || got.Path != "/edited/"+tc.name || got.Query != "q=1&r=two" || got.Custom != "edited" || got.Body != "edited body" {
				t.Fatalf("target received %+v", got)
			}
			if tc.recorded {
				var count int
				if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM exchanges WHERE method='PATCH' AND url=?`, target).Scan(&count); err != nil || count != 1 {
					t.Fatalf("recorded count for %s = %d (err=%v), want 1", target, count, err)
				}
			}
		})
	}
}

func TestReplayDropsHopByHopHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(replayEchoHandler))
	t.Cleanup(srv.Close)

	res, err := Replay(t.Context(), ReplayRequest{
		Method: "POST",
		URL:    srv.URL + "/hop",
		Headers: map[string][]string{
			"Connection":          {"close, X-Hop"},
			"X-Hop":               {"v"},
			"Proxy-Authorization": {"Basic dXNlcjpwYXNz"},
			"Content-Length":      {"999"},
			"Keep-Alive":          {"timeout=5"},
		},
		Body: "abc",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeReplayEcho(t, res)
	if got.Connection != "" || got.ContentLength != 3 || got.Body != "abc" {
		t.Fatalf("target received connection=%q content_length=%d body=%q", got.Connection, got.ContentLength, got.Body)
	}
	if got.XHop != "" || got.ProxyAuth != "" {
		t.Fatalf("target received X-Hop=%q Proxy-Authorization=%q, want neither", got.XHop, got.ProxyAuth)
	}
}

func TestReplayRedirects(t *testing.T) {
	var destAuth, destCookie string
	destSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destAuth = r.Header.Get("Authorization")
		destCookie = r.Header.Get("Cookie")
		_, _ = io.WriteString(w, "landed")
	}))
	t.Cleanup(destSrv.Close)

	var followed atomic.Bool
	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/local" {
			followed.Store(true)
			_, _ = io.WriteString(w, "local-ok")
			return
		}
		if r.URL.Path == "/cross" {
			http.Redirect(w, r, destSrv.URL+"/final", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/local", http.StatusFound)
	}))
	t.Cleanup(srcSrv.Close)

	// Default FollowRedirects=false stops at 302.
	noFollow, err := Replay(t.Context(), ReplayRequest{Method: "GET", URL: srcSrv.URL + "/start"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if noFollow.StatusCode != 302 || followed.Load() {
		t.Fatalf("no-follow status=%d followed=%v, want 302 false", noFollow.StatusCode, followed.Load())
	}

	// FollowRedirects=true follows same-host redirect.
	yesFollow, err := Replay(t.Context(), ReplayRequest{Method: "GET", URL: srcSrv.URL + "/start", FollowRedirects: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if yesFollow.StatusCode != 200 || yesFollow.Body != "local-ok" || !strings.HasSuffix(yesFollow.FinalURL, "/local") {
		t.Fatalf("follow result = %+v", yesFollow)
	}

	// Cross-host redirect strips Authorization and Cookie.
	crossRes, err := Replay(t.Context(), ReplayRequest{
		Method: "GET",
		URL:    srcSrv.URL + "/cross",
		Headers: map[string][]string{
			"Authorization": {"Bearer secret"},
			"Cookie":        {"sid=secret"},
		},
		FollowRedirects: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if crossRes.StatusCode != 200 || crossRes.Body != "landed" || destAuth != "" || destCookie != "" {
		t.Fatalf("cross-host redirect leaked creds: status=%d auth=%q cookie=%q", crossRes.StatusCode, destAuth, destCookie)
	}
}

func TestReplayBase64RequestAndBinaryResponse(t *testing.T) {
	reqBin := []byte{0x00, 0x01, 0xfe, 0xff}
	respBin := []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0xff}
	var gotReq []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(respBin)
	}))
	t.Cleanup(srv.Close)

	res, err := Replay(t.Context(), ReplayRequest{
		Method:     "POST",
		URL:        srv.URL + "/bin",
		Body:       base64.StdEncoding.EncodeToString(reqBin),
		BodyBase64: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotReq, reqBin) {
		t.Fatalf("request binary = %x, want %x", gotReq, reqBin)
	}
	if !res.BodyBase64 {
		t.Fatal("binary response should set BodyBase64=true")
	}
	decoded, err := base64.StdEncoding.DecodeString(res.Body)
	if err != nil || !bytes.Equal(decoded, respBin) {
		t.Fatalf("decoded response binary = %x (err=%v), want %x", decoded, err, respBin)
	}
}

func TestReplayTruncatesLargeResponseAt2MiB(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", maxReplayResponse+128))
	}))
	t.Cleanup(srv.Close)

	res, err := Replay(t.Context(), ReplayRequest{Method: "GET", URL: srv.URL + "/big"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Body) != maxReplayResponse {
		t.Fatalf("truncated=%v body len=%d, want true and %d", res.Truncated, len(res.Body), maxReplayResponse)
	}
}

func TestReplayTimeoutIsRecognizable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err := Replay(ctx, ReplayRequest{Method: "GET", URL: srv.URL + "/slow"}, "")
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrReplayInvalid) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestReplayRejectsInvalidRequests(t *testing.T) {
	many := make(map[string][]string, maxReplayHeaders+1)
	for i := range maxReplayHeaders + 1 {
		many[fmt.Sprintf("X-H%d", i)] = []string{"v"}
	}
	for name, req := range map[string]ReplayRequest{
		"ftp scheme":        {Method: "GET", URL: "ftp://example.com/x"},
		"relative url":      {Method: "GET", URL: "/x"},
		"no host":           {Method: "GET", URL: "http:///x"},
		"user info":         {Method: "GET", URL: "http://user:pass@example.com/"},
		"empty method":      {Method: " ", URL: "http://example.com/"},
		"CONNECT":           {Method: "CONNECT", URL: "http://example.com/"},
		"method not token":  {Method: "GE T", URL: "http://example.com/"},
		"method CRLF":       {Method: "GET\r\nX-Inject: 1", URL: "http://example.com/"},
		"too many headers":  {Method: "GET", URL: "http://example.com/", Headers: many},
		"CR in header":      {Method: "GET", URL: "http://example.com/", Headers: map[string][]string{"X-A": {"a\r\nX-Injected: 1"}}},
		"LF in header":      {Method: "GET", URL: "http://example.com/", Headers: map[string][]string{"X-A": {"a\nb"}}},
		"NUL in header":     {Method: "GET", URL: "http://example.com/", Headers: map[string][]string{"X-A": {"a\x00b"}}},
		"invalid name":      {Method: "GET", URL: "http://example.com/", Headers: map[string][]string{"Bad Name": {"v"}}},
		"upgrade websocket": {Method: "GET", URL: "http://example.com/", Headers: map[string][]string{"Upgrade": {"websocket"}}},
		"bad base64 body":   {Method: "POST", URL: "http://example.com/", Body: "!!!bad!!!", BodyBase64: true},
	} {
		if _, err := Replay(t.Context(), req, ""); !errors.Is(err, ErrReplayInvalid) {
			t.Errorf("%s: err = %v, want ErrReplayInvalid", name, err)
		}
	}

	if _, err := Replay(t.Context(), ReplayRequest{Method: "GET", URL: "http://example.com/"}, "ftp://bad-proxy:21"); !errors.Is(err, ErrReplayInvalid) {
		t.Errorf("invalid proxy scheme: err = %v, want ErrReplayInvalid", err)
	}

	_, err := Replay(t.Context(), ReplayRequest{Method: "POST", URL: "http://example.com/", Body: strings.Repeat("a", maxReplayBody+1)}, "")
	if !errors.Is(err, ErrReplayTooLarge) || errors.Is(err, ErrReplayInvalid) {
		t.Errorf("body too large: err = %v, want ErrReplayTooLarge", err)
	}
}
