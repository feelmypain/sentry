package traffic

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func strPtr(s string) *string { return &s }

func TestRepeatRequestAppliesMutations(t *testing.T) {
	type seenReq struct {
		Method  string
		Path    string
		Query   url.Values
		Headers http.Header
		Body    string
	}
	var mu sync.Mutex
	var got seenReq

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = seenReq{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.Query(),
			Headers: r.Header.Clone(),
			Body:    string(body),
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Replay-Ack", "yes")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true,"mutated":"confirmed"}`))
	}))
	defer srv.Close()

	tr, _ := openTraffic(t)
	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	flow := newFlow(srvURL.Host, "POST", "/api/items?keep=1&page=1",
		[]byte(`{"orig":true}`),
		[]byte(`{"orig":true}`),
		func(f *mproxy.Flow) {
			f.Request.Header = http.Header{
				"Content-Type":     []string{"application/json"},
				"Authorization":    []string{"Bearer orig-token"},
				"Cookie":           []string{"session=orig-sess; theme=light"},
				"X-Keep":           []string{"kept-value"},
				"X-Drop":           []string{"remove-me"},
				"Proxy-Connection": []string{"keep-alive"},
			}
		},
	)
	tr.record(flow)
	id := onlyExchangeID(t, tr)

	res, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{
		ID:     id,
		Method: "PUT",
		Params: map[string]string{"page": "2", "filter": "admin"},
		Headers: map[string]string{
			"X-Drop":   "",
			"X-Inject": "probe-1",
		},
		Cookies: map[string]string{
			"theme": "dark",
			"role":  "admin",
		},
		Body: strPtr(`{"admin":true}`),
	})
	if err != nil {
		t.Fatalf("RepeatRequest: %v", err)
	}

	if res.Status != http.StatusCreated || res.StatusText != "Created" {
		t.Fatalf("status = %d %q, want 201 Created", res.Status, res.StatusText)
	}
	if res.Method != "PUT" {
		t.Fatalf("result method = %q, want PUT", res.Method)
	}
	if res.Headers["X-Replay-Ack"] != "yes" {
		t.Fatalf("missing response header X-Replay-Ack: %+v", res.Headers)
	}
	if res.BodyPreview != `{"ok":true,"mutated":"confirmed"}` || res.Truncated || res.BodyTotalBytes != len(res.BodyPreview) {
		t.Fatalf("unexpected body preview=%q total=%d truncated=%v", res.BodyPreview, res.BodyTotalBytes, res.Truncated)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected no warnings for same-host replay, got %v", res.Warnings)
	}

	mu.Lock()
	defer mu.Unlock()
	if got.Method != "PUT" {
		t.Fatalf("server saw method %q, want PUT", got.Method)
	}
	if got.Path != "/api/items" {
		t.Fatalf("server saw path %q, want /api/items", got.Path)
	}
	if got.Query.Get("keep") != "1" || got.Query.Get("page") != "2" || got.Query.Get("filter") != "admin" {
		t.Fatalf("server saw unexpected query %v", got.Query)
	}
	if got.Headers.Get("X-Keep") != "kept-value" {
		t.Fatalf("inherited X-Keep missing: %q", got.Headers.Get("X-Keep"))
	}
	if got.Headers.Get("X-Drop") != "" {
		t.Fatalf("X-Drop should have been deleted, got %q", got.Headers.Get("X-Drop"))
	}
	if got.Headers.Get("X-Inject") != "probe-1" {
		t.Fatalf("X-Inject = %q, want probe-1", got.Headers.Get("X-Inject"))
	}
	if got.Headers.Get("Authorization") != "Bearer orig-token" {
		t.Fatalf("same-host replay lost Authorization: %q", got.Headers.Get("Authorization"))
	}
	if got.Headers.Get("Proxy-Connection") != "" {
		t.Fatalf("hop-by-hop Proxy-Connection leaked: %q", got.Headers.Get("Proxy-Connection"))
	}
	cookie := got.Headers.Get("Cookie")
	for _, want := range []string{"session=orig-sess", "theme=dark", "role=admin"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("Cookie %q missing %q", cookie, want)
		}
	}
	if strings.Contains(cookie, "theme=light") {
		t.Fatalf("Cookie %q kept old theme=light", cookie)
	}
	if got.Body != `{"admin":true}` {
		t.Fatalf("server saw body %q, want {\"admin\":true}", got.Body)
	}
}

func TestRepeatRequestSpilledRequestBodyAndTruncatedResponse(t *testing.T) {
	var receivedLen int
	var receivedTail string
	largeResp := strings.Repeat("R", maxRepeatBodyPreview+500)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		receivedLen = len(b)
		if len(b) >= 12 {
			receivedTail = string(b[len(b)-12:])
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(largeResp))
	}))
	defer srv.Close()

	tr, _ := openTraffic(t)
	srvURL, _ := url.Parse(srv.URL)
	bigReq := []byte(strings.Repeat("A", maxInlineBody+512) + "END-OF-BLOB!")
	tr.record(newFlow(srvURL.Host, "POST", "/upload", bigReq, []byte("ok")))
	id := onlyExchangeID(t, tr)

	res, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{ID: id})
	if err != nil {
		t.Fatalf("RepeatRequest: %v", err)
	}
	if receivedLen != len(bigReq) || receivedTail != "END-OF-BLOB!" {
		t.Fatalf("replayed body len=%d tail=%q, want len=%d tail=END-OF-BLOB!", receivedLen, receivedTail, len(bigReq))
	}
	if !res.Truncated || res.BodyTotalBytes != len(largeResp) || len(res.BodyPreview) != maxRepeatBodyPreview {
		t.Fatalf("response preview truncation wrong: len=%d total=%d truncated=%v", len(res.BodyPreview), res.BodyTotalBytes, res.Truncated)
	}
}

func TestRepeatRequestCrossHostCredentialProtection(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotCookie string

	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("other-host"))
	}))
	defer otherSrv.Close()

	tr, _ := openTraffic(t)
	tr.record(newFlow("victim.example.com", "GET", "/profile", nil, []byte("ok"), func(f *mproxy.Flow) {
		f.Request.Header = http.Header{
			"Authorization": []string{"Bearer victim-secret"},
			"Cookie":        []string{"sid=victim-cookie; prefs=1"},
			"X-Trace":       []string{"trace-1"},
		}
	}))
	id := onlyExchangeID(t, tr)

	// 1. Cross-host override WITHOUT explicit credentials strips both Authorization and Cookie and emits warning.
	res, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{
		ID:  id,
		URL: otherSrv.URL + "/stolen",
	})
	if err != nil {
		t.Fatalf("RepeatRequest cross-host: %v", err)
	}
	mu.Lock()
	auth1, cookie1 := gotAuth, gotCookie
	mu.Unlock()
	if auth1 != "" || cookie1 != "" {
		t.Fatalf("inherited credentials leaked cross-host: Authorization=%q Cookie=%q", auth1, cookie1)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], crossHostCredWarningCode) {
		t.Fatalf("expected %s warning, got %v", crossHostCredWarningCode, res.Warnings)
	}

	// 2. Cross-host override with opts.Cookies ONLY sends new cookie (does not leak inherited sid=victim-cookie).
	res2, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{
		ID:      id,
		URL:     otherSrv.URL + "/new-cookie",
		Cookies: map[string]string{"probe": "yes"},
	})
	if err != nil {
		t.Fatalf("RepeatRequest cross-host with cookies: %v", err)
	}
	mu.Lock()
	auth2, cookie2 := gotAuth, gotCookie
	mu.Unlock()
	if auth2 != "" {
		t.Fatalf("inherited Authorization leaked: %q", auth2)
	}
	if cookie2 != "probe=yes" {
		t.Fatalf("cross-host Cookie = %q, want strictly probe=yes (no inherited cookies)", cookie2)
	}
	if len(res2.Warnings) == 0 || !strings.Contains(res2.Warnings[0], crossHostCredWarningCode) {
		t.Fatalf("expected warning for stripped inherited credentials, got %v", res2.Warnings)
	}

	// 3. Cross-host override with explicit Authorization + Cookie headers sends them with NO warning.
	res3, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{
		ID:  id,
		URL: otherSrv.URL + "/explicit",
		Headers: map[string]string{
			"Authorization": "Bearer attacker-supplied",
			"Cookie":        "manual=1",
		},
	})
	if err != nil {
		t.Fatalf("RepeatRequest cross-host explicit creds: %v", err)
	}
	mu.Lock()
	auth3, cookie3 := gotAuth, gotCookie
	mu.Unlock()
	if auth3 != "Bearer attacker-supplied" || cookie3 != "manual=1" {
		t.Fatalf("explicit credentials not sent: Authorization=%q Cookie=%q", auth3, cookie3)
	}
	if len(res3.Warnings) != 0 {
		t.Fatalf("explicit cross-host credentials should not warn, got %v", res3.Warnings)
	}
}

func TestRepeatRequestRedirectHandlingAndCrossHostRedirectStrip(t *testing.T) {
	var targetAuth, targetCookie string
	destSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		targetCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("landed"))
	}))
	defer destSrv.Close()

	origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destSrv.URL+"/final", http.StatusFound)
	}))
	defer origSrv.Close()

	tr, _ := openTraffic(t)
	origURL, _ := url.Parse(origSrv.URL)
	tr.record(newFlow(origURL.Host, "GET", "/redir", nil, []byte(""), func(f *mproxy.Flow) {
		f.Request.Header = http.Header{
			"Authorization": []string{"Bearer secret"},
			"Cookie":        []string{"sid=secret"},
		}
	}))
	id := onlyExchangeID(t, tr)

	// Default FollowRedirects=false stops at 302.
	noFollow, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{ID: id})
	if err != nil {
		t.Fatalf("RepeatRequest no-follow: %v", err)
	}
	if noFollow.Status != http.StatusFound {
		t.Fatalf("status = %d, want 302", noFollow.Status)
	}

	// FollowRedirects=true follows to destSrv, stripping credentials across host boundary.
	followed, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{ID: id, FollowRedirects: true})
	if err != nil {
		t.Fatalf("RepeatRequest follow: %v", err)
	}
	if followed.Status != http.StatusOK || followed.BodyPreview != "landed" {
		t.Fatalf("followed result = %+v", followed)
	}
	if targetAuth != "" || targetCookie != "" {
		t.Fatalf("cross-host redirect leaked credentials: auth=%q cookie=%q", targetAuth, targetCookie)
	}
}

func TestRepeatRequestViaRunningProxyRecordsNewTrafficID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"proxied":true}`))
	}))
	defer srv.Close()

	// Pick a free loopback port for the MITM proxy.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyAddr := ln.Addr().String()
	_ = ln.Close()

	tr, err := Open(t.TempDir(), proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	go func() { _ = tr.Start() }()

	// Wait for proxy listener to accept connections.
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, dialErr := net.DialTimeout("tcp", proxyAddr, 50*time.Millisecond)
		if dialErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("proxy did not start on %s: %v", proxyAddr, dialErr)
		}
		time.Sleep(15 * time.Millisecond)
	}

	srvURL, _ := url.Parse(srv.URL)
	tr.record(newFlow(srvURL.Host, "GET", "/ping", nil, []byte(`{"orig":true}`)))
	origID := onlyExchangeID(t, tr)

	res, err := tr.RepeatRequest(context.Background(), RepeatRequestOpts{
		ID:     origID,
		Params: map[string]string{"v": "2"},
	})
	if err != nil {
		t.Fatalf("RepeatRequest via proxy: %v", err)
	}
	if res.Status != http.StatusOK || res.BodyPreview != `{"proxied":true}` {
		t.Fatalf("unexpected proxied response: %+v", res)
	}
	if res.TrafficID == "" || res.TrafficID == origID {
		t.Fatalf("expected new recorded TrafficID distinct from %q, got %q", origID, res.TrafficID)
	}
	count, err := tr.Count()
	if err != nil || count != 2 {
		t.Fatalf("exchanges count = %d (err=%v), want 2", count, err)
	}
}

func TestSitemapAggregationAndOrdering(t *testing.T) {
	tr, _ := openTraffic(t)
	seed := func(id string, ts int64, host, method, tmpl, rawURL string, status int) {
		t.Helper()
		if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`, id, ts, host, method, tmpl, rawURL, status, "application/json", 0, 10); err != nil {
			t.Fatal(err)
		}
	}

	// Host b.example.com has one endpoint with 2 hits.
	seed("10-0001", 10, "b.example.com", "GET", "/health", "http://b.example.com/health", 200)
	seed("11-0002", 11, "b.example.com", "HEAD", "/health", "http://b.example.com/health", 200)

	// Host a.example.com has /users (3 hits across GET/POST and statuses 200/201/403,
	// including one row with empty url_template that falls back to URL path /users)
	// and /login (1 hit).
	seed("20-0001", 20, "a.example.com", "GET", "/users", "http://a.example.com/users?p=1", 200)
	seed("21-0002", 21, "a.example.com", "POST", "/users", "http://a.example.com/users", 201)
	seed("22-0003", 22, "a.example.com", "DELETE", "", "http://a.example.com/users?id=7", 403)
	seed("15-0004", 15, "a.example.com", "POST", "/login", "http://a.example.com/login", 200)
	// Empty url_template with distinct path.
	seed("19-0005", 19, "a.example.com", "GET", "", "http://a.example.com/raw/export?fmt=csv", 200)

	all, err := tr.Sitemap("", 100)
	if err != nil {
		t.Fatalf("Sitemap(all): %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("len(all) = %d, want 4: %+v", len(all), all)
	}

	// Ordered by host ASC, count DESC, path ASC.
	if all[0].Host != "a.example.com" || all[0].Path != "/users" || all[0].Count != 3 {
		t.Fatalf("all[0] = %+v, want a.example.com /users count=3", all[0])
	}
	if strings.Join(all[0].Methods, ",") != "DELETE,GET,POST" {
		t.Fatalf("all[0].Methods = %v, want [DELETE GET POST]", all[0].Methods)
	}
	if len(all[0].Statuses) != 3 || all[0].Statuses[0] != 200 || all[0].Statuses[1] != 201 || all[0].Statuses[2] != 403 {
		t.Fatalf("all[0].Statuses = %v, want [200 201 403]", all[0].Statuses)
	}
	if all[0].LatestID != "22-0003" || all[0].LatestTS != 22 {
		t.Fatalf("all[0] latest = (%q, %d), want (22-0003, 22)", all[0].LatestID, all[0].LatestTS)
	}
	if all[1].Host != "a.example.com" || all[1].Path != "/login" || all[2].Path != "/raw/export" {
		t.Fatalf("unexpected secondary order: %+v %+v", all[1], all[2])
	}
	if all[3].Host != "b.example.com" || all[3].Path != "/health" || all[3].Count != 2 {
		t.Fatalf("all[3] = %+v, want b.example.com /health count=2", all[3])
	}

	// Filter by host and test limit.
	filtered, err := tr.Sitemap("https://a.example.com/anything", 2)
	if err != nil {
		t.Fatalf("Sitemap(filtered): %v", err)
	}
	if len(filtered) != 2 || filtered[0].Host != "a.example.com" || filtered[0].Path != "/users" {
		t.Fatalf("filtered = %+v", filtered)
	}
}

func TestToolsAndSeedToolMetasIncludeRepeatAndSitemap(t *testing.T) {
	metas := SeedToolMetas()
	byName := make(map[string]actool.CoreTool, len(metas))
	for _, tl := range metas {
		byName[tl.Name()] = tl
	}
	for _, want := range []string{"traffic_search", "traffic_get", "traffic_blob", "traffic_sitemap", "traffic_repeat"} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("SeedToolMetas missing %q", want)
		}
	}
	if !byName["traffic_sitemap"].IsReadOnly(nil) {
		t.Fatal("traffic_sitemap should be ReadOnly")
	}
	if byName["traffic_repeat"].IsReadOnly(nil) {
		t.Fatal("traffic_repeat must NOT be ReadOnly")
	}

	// End-to-end tool invocation check.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tool-ok"))
	}))
	defer srv.Close()

	tr, _ := openTraffic(t)
	srvURL, _ := url.Parse(srv.URL)
	tr.record(newFlow(srvURL.Host, "GET", "/hello", nil, []byte("orig")))

	tools := tr.Tools()
	toolMap := make(map[string]actool.CoreTool, len(tools))
	for _, tl := range tools {
		toolMap[tl.Name()] = tl
	}

	smRes, err := toolMap["traffic_sitemap"].Call(context.Background(), json.RawMessage(`{}`), nil)
	if err != nil || smRes.IsError {
		t.Fatalf("traffic_sitemap call failed: res=%+v err=%v", smRes, err)
	}
	var entries []SitemapEntry
	if err := json.Unmarshal([]byte(smRes.Flatten()), &entries); err != nil || len(entries) != 1 || entries[0].Path != "/hello" {
		t.Fatalf("unexpected traffic_sitemap payload %q (err=%v)", smRes.Flatten(), err)
	}

	in, _ := json.Marshal(map[string]any{"id": entries[0].LatestID})
	repRes, err := toolMap["traffic_repeat"].Call(context.Background(), in, nil)
	if err != nil || repRes.IsError {
		t.Fatalf("traffic_repeat call failed: res=%+v err=%v", repRes, err)
	}
	var parsed RepeatResult
	if err := json.Unmarshal([]byte(repRes.Flatten()), &parsed); err != nil || parsed.Status != 200 || parsed.BodyPreview != "tool-ok" {
		t.Fatalf("unexpected traffic_repeat payload %q (err=%v)", repRes.Flatten(), err)
	}
}
