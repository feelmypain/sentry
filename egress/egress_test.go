package egress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func keepDefaultProfile(t *testing.T) {
	t.Helper()
	prev := CurrentProfile()
	t.Cleanup(func() {
		_ = SetProfile(prev)
		ResetStats()
	})
}

type probeServer struct {
	*httptest.Server
	hits     atomic.Int64
	inFlight atomic.Int64
	peak     atomic.Int64
}

func newProbeServer(t *testing.T, delay time.Duration, h func(hit int64, w http.ResponseWriter, r *http.Request)) *probeServer {
	t.Helper()
	ps := &probeServer{}
	ps.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := ps.hits.Add(1)
		cur := ps.inFlight.Add(1)
		for p := ps.peak.Load(); cur > p && !ps.peak.CompareAndSwap(p, cur); p = ps.peak.Load() {
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		ps.inFlight.Add(-1)
		if h != nil {
			h(n, w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(ps.Close)
	return ps
}

func fastGovernor(limits ProfileLimits, ua string, rp retryPolicy, cacheTTL time.Duration, maxCacheBytes int) *Governor {
	if limits.Name == "" {
		limits.Name = ProfileBalanced
	}
	return newGovernor(limits.Name, limits, ua, rp, cacheTTL, maxCacheBytes)
}

func TestValidProfileAndLimitsFor(t *testing.T) {
	valid := map[string]Profile{
		"off":          ProfileOff,
		" OFF ":        ProfileOff,
		"quiet":        ProfileQuiet,
		"Quiet":        ProfileQuiet,
		"balanced":     ProfileBalanced,
		"  BALANCED\t": ProfileBalanced,
		"aggressive":   ProfileAggressive,
		"AgGrEsSiVe":   ProfileAggressive,
	}
	for in, want := range valid {
		got, ok := ValidProfile(in)
		if !ok || got != want {
			t.Errorf("ValidProfile(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "   ", "stealth", "loud", "fast"} {
		if got, ok := ValidProfile(bad); ok || got != "" {
			t.Errorf("ValidProfile(%q) = (%q, %v), want (\"\", false)", bad, got, ok)
		}
	}

	off := LimitsFor(ProfileOff)
	if off.Name != ProfileOff || off.RPSPerHost != 0 || off.BurstPerHost != 0 || off.MaxInFlightHost != 0 || off.MaxInFlightGlobal != 0 {
		t.Fatalf("LimitsFor(off) = %+v, want zero passthrough limits", off)
	}
	for _, p := range []Profile{ProfileQuiet, ProfileBalanced, ProfileAggressive} {
		lim := LimitsFor(p)
		if lim.Name != p || lim.RPSPerHost <= 0 || lim.BurstPerHost <= 0 || lim.MaxInFlightHost <= 0 || lim.MaxInFlightGlobal <= 0 || lim.JitterMaxMs < lim.JitterMinMs {
			t.Fatalf("LimitsFor(%s) invalid: %+v", p, lim)
		}
	}
	if LimitsFor(ProfileQuiet).RPSPerHost >= LimitsFor(ProfileBalanced).RPSPerHost ||
		LimitsFor(ProfileBalanced).RPSPerHost >= LimitsFor(ProfileAggressive).RPSPerHost {
		t.Fatalf("expected quiet < balanced < aggressive RPS: %+v %+v %+v",
			LimitsFor(ProfileQuiet), LimitsFor(ProfileBalanced), LimitsFor(ProfileAggressive))
	}
}

func TestSnapshotJSONTags(t *testing.T) {
	snap := Snapshot{
		Profile:   ProfileBalanced,
		Limits:    LimitsFor(ProfileBalanced),
		UserAgent: "sentry-ua/1.0",
		Hosts: []HostStats{{
			Host:         "example.com",
			Requests:     10,
			Paced:        4,
			CacheHits:    2,
			Backoffs:     1,
			InFlight:     1,
			BackoffUntil: "2026-01-01T00:00:00Z",
		}},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	for _, key := range []string{"profile", "limits", "user_agent", "hosts"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("Snapshot JSON missing key %q: %s", key, raw)
		}
	}
	limitsMap := m["limits"].(map[string]any)
	for _, key := range []string{"profile", "rps_per_host", "burst_per_host", "max_in_flight_per_host", "max_in_flight_global", "jitter_min_ms", "jitter_max_ms"} {
		if _, ok := limitsMap[key]; !ok {
			t.Fatalf("ProfileLimits JSON missing key %q: %s", key, raw)
		}
	}
	hostMap := m["hosts"].([]any)[0].(map[string]any)
	for _, key := range []string{"host", "requests", "paced", "cache_hits", "backoffs", "in_flight", "backoff_until"} {
		if _, ok := hostMap[key]; !ok {
			t.Fatalf("HostStats JSON missing key %q: %s", key, raw)
		}
	}

	// Verify omitempty on empty UserAgent and BackoffUntil.
	snap.UserAgent = ""
	snap.Hosts[0].BackoffUntil = ""
	raw2, _ := json.Marshal(snap)
	if strings.Contains(string(raw2), "user_agent") || strings.Contains(string(raw2), "backoff_until") {
		t.Fatalf("expected user_agent and backoff_until to be omitted when empty: %s", raw2)
	}
}

func TestOffIsStrictPassthrough(t *testing.T) {
	keepDefaultProfile(t)
	t.Setenv("SENTRY_TARGET_USER_AGENT", "should-not-be-injected/1")
	if err := SetProfile(ProfileOff); err != nil {
		t.Fatal(err)
	}
	var gotUA atomic.Value
	srv := newProbeServer(t, 30*time.Millisecond, func(_ int64, w http.ResponseWriter, r *http.Request) {
		gotUA.Store(r.Header.Get("User-Agent"))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})

	const n = 12
	var wg sync.WaitGroup
	start := time.Now()
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/test", nil)
			resp, err := Do(context.Background(), srv.Client(), req)
			if err != nil {
				t.Errorf("Do error: %v", err)
				return
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	if srv.hits.Load() != n {
		t.Fatalf("off: hits=%d, want %d (must not cache)", srv.hits.Load(), n)
	}
	if srv.peak.Load() < 4 {
		t.Fatalf("off: peak concurrency=%d, want parallel execution", srv.peak.Load())
	}
	if time.Since(start) > time.Second {
		t.Fatalf("off: took %v, expected zero pacing delay", time.Since(start))
	}
	if ua, _ := gotUA.Load().(string); ua == "should-not-be-injected/1" {
		t.Fatalf("off must not inject SENTRY_TARGET_USER_AGENT, got %q", ua)
	}
	snap := CurrentSnapshot()
	if snap.Profile != ProfileOff || snap.UserAgent != "" || len(snap.Hosts) != 0 {
		t.Fatalf("off snapshot = %+v, want clean empty off snapshot", snap)
	}
}

func TestSetProfileConcurrentAndInFlightSafety(t *testing.T) {
	keepDefaultProfile(t)
	if err := SetProfile("invalid"); err == nil {
		t.Fatal("SetProfile(invalid) must fail")
	}

	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   2,
		MaxInFlightGlobal: 4,
	}, "", retryPolicy{}, time.Minute, defaultMaxCacheBytes)

	release, err := g.PaceHost(context.Background(), "alpha.example")
	if err != nil {
		t.Fatal(err)
	}
	if snap := g.Snapshot(); len(snap.Hosts) != 1 || snap.Hosts[0].InFlight != 1 {
		t.Fatalf("before swap: snapshot=%+v", snap)
	}
	// Swap profile while request is in flight: new state starts fresh, old release stays safe.
	if err := g.SetProfile(ProfileQuiet); err != nil {
		t.Fatal(err)
	}
	if snap := g.Snapshot(); snap.Profile != ProfileQuiet || len(snap.Hosts) != 0 {
		t.Fatalf("after swap: snapshot=%+v", snap)
	}
	release(200, "")

	// Concurrent profile swaps and snapshots must be race-free.
	profiles := []Profile{ProfileOff, ProfileQuiet, ProfileBalanced, ProfileAggressive}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 100 {
				_ = g.SetProfile(profiles[(id+j)%len(profiles)])
				_ = g.Profile()
				_ = g.Snapshot()
			}
		}(i)
	}
	wg.Wait()
}

func TestEnvProfileAndUserAgentControlChars(t *testing.T) {
	t.Setenv("SENTRY_NOISE_PROFILE", "Balanced")
	if got := readEnvProfile(); got != ProfileBalanced {
		t.Fatalf("readEnvProfile()=%q, want balanced", got)
	}
	t.Setenv("SENTRY_NOISE_PROFILE", "bogus")
	if got := readEnvProfile(); got != ProfileOff {
		t.Fatalf("invalid SENTRY_NOISE_PROFILE=%q, want off", got)
	}
	t.Setenv("SENTRY_TARGET_USER_AGENT", "clean-agent/1.0")
	if got := readEnvUserAgent(); got != "clean-agent/1.0" {
		t.Fatalf("readEnvUserAgent()=%q, want clean-agent/1.0", got)
	}
	t.Setenv("SENTRY_TARGET_USER_AGENT", "bad\r\nHeader: injected")
	if got := readEnvUserAgent(); got != "" {
		t.Fatalf("control-char UA should be ignored, got %q", got)
	}
}

func TestUserAgentInjectionRespectsCustomUA(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	srv := newProbeServer(t, 0, func(_ int64, w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("User-Agent"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   4,
		MaxInFlightGlobal: 8,
	}, "engagement-ua/2.0", retryPolicy{}, time.Minute, defaultMaxCacheBytes)

	// No custom User-Agent -> inject configured UA without mutating caller's request.
	req1, _ := http.NewRequest(http.MethodPost, srv.URL+"/a", nil)
	resp1, err := g.Do(context.Background(), srv.Client(), req1)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()
	if req1.Header.Get("User-Agent") != "" {
		t.Fatalf("caller request header was mutated: %q", req1.Header.Get("User-Agent"))
	}

	// Custom User-Agent present -> keep caller's custom UA.
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/b", nil)
	req2.Header.Set("User-Agent", "custom-tool/9.9")
	resp2, err := g.Do(context.Background(), srv.Client(), req2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()

	if len(seen) != 2 || seen[0] != "engagement-ua/2.0" || seen[1] != "custom-tool/9.9" {
		t.Fatalf("observed User-Agents = %q, want [engagement-ua/2.0 custom-tool/9.9]", seen)
	}
}

func TestRateLimitJitterAndConcurrencyCaps(t *testing.T) {
	// Per-host cap = 1, burst = 2, RPS = 10 -> 4 requests must stay <= 1 in-flight
	// and take at least ~150ms (2 burst + 2 tokens at 100ms each).
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        10,
		BurstPerHost:      2,
		MaxInFlightHost:   1,
		MaxInFlightGlobal: 4,
		JitterMinMs:       5,
		JitterMaxMs:       15,
	}, "", retryPolicy{}, time.Minute, defaultMaxCacheBytes)
	srv := newProbeServer(t, 20*time.Millisecond, nil)

	start := time.Now()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/work", nil)
			resp, err := g.Do(context.Background(), srv.Client(), req)
			if err != nil {
				t.Errorf("req %d: %v", idx, err)
				return
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	if srv.hits.Load() != 4 {
		t.Fatalf("hits=%d, want 4", srv.hits.Load())
	}
	if srv.peak.Load() > 1 {
		t.Fatalf("peak per-host concurrency=%d, want <= 1", srv.peak.Load())
	}
	if elapsed < 150*time.Millisecond {
		t.Fatalf("4 requests at burst=2 RPS=10 finished too fast: %v", elapsed)
	}

	// Global cap = 2 across 4 distinct hosts -> combined in-flight must never exceed 2.
	var globalInFlight, globalPeak atomic.Int64
	makeHost := func() *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cur := globalInFlight.Add(1)
			for p := globalPeak.Load(); cur > p && !globalPeak.CompareAndSwap(p, cur); p = globalPeak.Load() {
			}
			time.Sleep(40 * time.Millisecond)
			globalInFlight.Add(-1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(s.Close)
		return s
	}
	servers := []*httptest.Server{makeHost(), makeHost(), makeHost(), makeHost()}
	gGlobal := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   4,
		MaxInFlightGlobal: 2,
	}, "", retryPolicy{}, time.Minute, defaultMaxCacheBytes)

	for _, s := range servers {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, u, nil)
			resp, err := gGlobal.Do(context.Background(), s.Client(), req)
			if err != nil {
				t.Errorf("global req: %v", err)
				return
			}
			_ = resp.Body.Close()
		}(s.URL)
	}
	wg.Wait()
	if globalPeak.Load() > 2 {
		t.Fatalf("global peak concurrency=%d, want <= 2", globalPeak.Load())
	}
}

func TestGETDeduplicationCacheAndResetStats(t *testing.T) {
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   1,
		MaxInFlightGlobal: 4,
	}, "", retryPolicy{}, 150*time.Millisecond, 1024)

	largePayload := strings.Repeat("Z", 2048)
	srv := newProbeServer(t, 0, func(_ int64, w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("X-Tag", "cached")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "hello")
		case "/created":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, "created")
		case "/large":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, largePayload)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "other")
		}
	})

	doReq := func(method, path string, hdrs map[string]string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		resp, err := g.Do(context.Background(), srv.Client(), req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s %s: %v", method, path, err)
		}
		return resp.StatusCode, string(b)
	}

	// First GET hits server, second GET served from cache.
	if code, body := doReq(http.MethodGet, "/ok", nil); code != 200 || body != "hello" {
		t.Fatalf("first GET: %d %q", code, body)
	}
	if code, body := doReq(http.MethodGet, "/ok", nil); code != 200 || body != "hello" {
		t.Fatalf("cached GET: %d %q", code, body)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("hits=%d after cached GET, want 1", srv.hits.Load())
	}

	// Authorization and Cookie requests bypass cache completely.
	doReq(http.MethodGet, "/ok", map[string]string{"Authorization": "Bearer tok"})
	doReq(http.MethodGet, "/ok", map[string]string{"Authorization": "Bearer tok"})
	doReq(http.MethodGet, "/ok", map[string]string{"Cookie": "sid=abc"})
	doReq(http.MethodGet, "/ok", map[string]string{"Cookie": "sid=abc"})
	if srv.hits.Load() != 5 {
		t.Fatalf("hits=%d after auth/cookie GETs, want 5", srv.hits.Load())
	}

	// Non-200 and non-GET are not cached.
	doReq(http.MethodGet, "/created", nil)
	doReq(http.MethodGet, "/created", nil)
	doReq(http.MethodPost, "/ok", nil)
	doReq(http.MethodPost, "/ok", nil)
	if srv.hits.Load() != 9 {
		t.Fatalf("hits=%d after non-200/POST, want 9", srv.hits.Load())
	}

	// Large 200 GET (> maxCacheBytes) is not cached, streams intact, and frees slot.
	for range 2 {
		if code, body := doReq(http.MethodGet, "/large", nil); code != 200 || len(body) != len(largePayload) {
			t.Fatalf("large GET: code=%d len=%d want %d", code, len(body), len(largePayload))
		}
	}
	if srv.hits.Load() != 11 {
		t.Fatalf("hits=%d after large GETs, want 11", srv.hits.Load())
	}

	snap := g.Snapshot()
	if len(snap.Hosts) != 1 || snap.Hosts[0].CacheHits != 1 || snap.Hosts[0].InFlight != 0 {
		t.Fatalf("unexpected snapshot: %+v", snap.Hosts)
	}

	// TTL expiration forces a fresh fetch.
	time.Sleep(180 * time.Millisecond)
	doReq(http.MethodGet, "/ok", nil)
	if srv.hits.Load() != 12 {
		t.Fatalf("hits=%d after TTL expiry, want 12", srv.hits.Load())
	}

	// ResetStats clears host stats and cache.
	g.ResetStats()
	if s := g.Snapshot(); len(s.Hosts) != 0 {
		t.Fatalf("ResetStats left hosts: %+v", s.Hosts)
	}
	doReq(http.MethodGet, "/ok", nil)
	if srv.hits.Load() != 13 {
		t.Fatalf("hits=%d after ResetStats, want 13", srv.hits.Load())
	}
}

func TestBackoffAndRetryAfterOverflow(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	maxDelay := 30 * time.Second

	// Huge second counts must NEVER overflow time.Duration into negative or tiny values.
	for _, raw := range []string{
		"999999999999999999",
		"9223372036854775807",
		"99999999999999999999999999999",
		"3600",
		"31",
	} {
		d, ok, overCap := parseRetryAfter(raw, now, maxDelay)
		if ok || !overCap || d != maxDelay {
			t.Errorf("parseRetryAfter(%q) = (%v, ok=%v, overCap=%v), want (%v, false, true)", raw, d, ok, overCap, maxDelay)
		}
	}
	// Valid seconds within cap.
	if d, ok, overCap := parseRetryAfter("5", now, maxDelay); !ok || overCap || d != 5*time.Second {
		t.Fatalf("parseRetryAfter(5) = (%v, %v, %v)", d, ok, overCap)
	}
	// HTTP-date within and beyond cap.
	inRangeDate := now.Add(4 * time.Second).UTC().Format(http.TimeFormat)
	if d, ok, overCap := parseRetryAfter(inRangeDate, now, maxDelay); !ok || overCap || d != 4*time.Second {
		t.Fatalf("parseRetryAfter(date +4s) = (%v, %v, %v)", d, ok, overCap)
	}
	farDate := now.Add(2 * time.Hour).UTC().Format(http.TimeFormat)
	if d, ok, overCap := parseRetryAfter(farDate, now, maxDelay); ok || !overCap || d != maxDelay {
		t.Fatalf("parseRetryAfter(date +2h) = (%v, %v, %v)", d, ok, overCap)
	}
	// Negative / garbage values fall back (not ok, not overCap).
	for _, raw := range []string{"", "-10", "not-a-date"} {
		if d, ok, overCap := parseRetryAfter(raw, now, maxDelay); ok || overCap || d != 0 {
			t.Errorf("parseRetryAfter(%q) = (%v, %v, %v), want (0, false, false)", raw, d, ok, overCap)
		}
	}

	// End-to-end 429/503 retry behavior.
	rp := retryPolicy{maxRetries: 2, baseBackoff: 15 * time.Millisecond, maxBackoff: 2 * time.Second}
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   4,
		MaxInFlightGlobal: 8,
	}, "", rp, 0, defaultMaxCacheBytes)

	var onceHits atomic.Int64
	srv := newProbeServer(t, 0, func(_ int64, w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/once":
			if onceHits.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "recovered")
		case "/always503":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/huge":
			w.Header().Set("Retry-After", "999999999999999999")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})

	start := time.Now()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/once", nil)
	resp, err := g.Do(context.Background(), srv.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "recovered" || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("/once: status=%d body=%q elapsed=%v", resp.StatusCode, body, time.Since(start))
	}

	// Bounded retries on 503 for GET: 1 initial + 2 retries = 3 hits.
	before503 := srv.hits.Load()
	req503, _ := http.NewRequest(http.MethodGet, srv.URL+"/always503", nil)
	resp503, err := g.Do(context.Background(), srv.Client(), req503)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp503.Body.Close()
	if resp503.StatusCode != 503 || srv.hits.Load()-before503 != 3 {
		t.Fatalf("GET /always503: status=%d hits=%d want 503 / 3", resp503.StatusCode, srv.hits.Load()-before503)
	}

	// POST is never retried on 503.
	beforePost := srv.hits.Load()
	reqPost, _ := http.NewRequest(http.MethodPost, srv.URL+"/always503", nil)
	respPost, err := g.Do(context.Background(), srv.Client(), reqPost)
	if err != nil {
		t.Fatal(err)
	}
	_ = respPost.Body.Close()
	if respPost.StatusCode != 503 || srv.hits.Load()-beforePost != 1 {
		t.Fatalf("POST /always503: status=%d hits=%d want 503 / 1", respPost.StatusCode, srv.hits.Load()-beforePost)
	}

	// Huge Retry-After must NOT retry (returns 429 on first hit) and records bounded BackoffUntil.
	beforeHuge := srv.hits.Load()
	reqHuge, _ := http.NewRequest(http.MethodGet, srv.URL+"/huge", nil)
	respHuge, err := g.Do(context.Background(), srv.Client(), reqHuge)
	if err != nil {
		t.Fatal(err)
	}
	_ = respHuge.Body.Close()
	if respHuge.StatusCode != 429 || srv.hits.Load()-beforeHuge != 1 {
		t.Fatalf("GET /huge: status=%d hits=%d want 429 / 1 (no retry)", respHuge.StatusCode, srv.hits.Load()-beforeHuge)
	}
	snap := g.Snapshot()
	if len(snap.Hosts) != 1 || snap.Hosts[0].Backoffs < 5 || snap.Hosts[0].BackoffUntil == "" {
		t.Fatalf("expected recorded backoffs and BackoffUntil, got %+v", snap.Hosts)
	}
}
