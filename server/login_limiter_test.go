package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClientIPIgnoresSpoofedForwardedFor(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "203.0.113.9:51234"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	req.Header.Set("X-Real-IP", "8.8.8.8")
	if got := clientIP(req); got != "203.0.113.9" {
		t.Fatalf("clientIP=%q, want 203.0.113.9", got)
	}

	v6 := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	v6.RemoteAddr = "[2001:db8::42]:443"
	if got := clientIP(v6); got != "2001:db8::42" {
		t.Fatalf("IPv6 clientIP=%q, want 2001:db8::42", got)
	}

	bare := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	bare.RemoteAddr = "198.51.100.7"
	if got := clientIP(bare); got != "198.51.100.7" {
		t.Fatalf("bare clientIP=%q, want 198.51.100.7", got)
	}

	if got := clientIP(nil); got != "" {
		t.Fatalf("clientIP(nil)=%q, want empty", got)
	}
}

func TestLoginLimiterThresholdAndExponentialBackoff(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	l := newLoginLimiterWithClock(func() time.Time { return now })

	// First 7 failures stay allowed.
	for i := 0; i < loginMaxFailures-1; i++ {
		if ok, retry := l.allow("10.0.0.1", "Alice"); !ok || retry != 0 {
			t.Fatalf("attempt %d: allow=(%v, %v), want (true, 0)", i+1, ok, retry)
		}
		l.recordFailure("10.0.0.1", "Alice")
	}
	if ok, retry := l.allow("10.0.0.1", "alice"); !ok || retry != 0 {
		t.Fatalf("before threshold: allow=(%v, %v), want (true, 0)", ok, retry)
	}

	// 8th failure triggers 30s lockout, then each post-cooldown failure doubles up to 15m cap.
	wantCooldowns := []time.Duration{
		30 * time.Second,
		60 * time.Second,
		2 * time.Minute,
		4 * time.Minute,
		8 * time.Minute,
		15 * time.Minute,
		15 * time.Minute,
	}
	for tier, want := range wantCooldowns {
		l.recordFailure("10.0.0.1", "ALICE")
		ok, retry := l.allow("10.0.0.1", "alice")
		if ok || retry != want {
			t.Fatalf("tier %d: allow=(%v, %v), want (false, %v)", tier+1, ok, retry, want)
		}
		// Mid-cooldown still blocked with decreasing retryAfter.
		now = now.Add(want / 2)
		ok, retry = l.allow("10.0.0.1", "alice")
		if ok || retry != want-(want/2) {
			t.Fatalf("tier %d mid-cooldown: allow=(%v, %v), want (false, %v)", tier+1, ok, retry, want-(want/2))
		}
		// Advancing to exact expiry unlocks.
		now = now.Add(want - (want / 2))
		ok, retry = l.allow("10.0.0.1", "alice")
		if !ok || retry != 0 {
			t.Fatalf("tier %d post-cooldown: allow=(%v, %v), want (true, 0)", tier+1, ok, retry)
		}
	}

	// Waiting longer than the 5m sliding window after lockout expiry resets failure history.
	now = now.Add(loginWindow + time.Second)
	for i := 0; i < loginMaxFailures-1; i++ {
		l.recordFailure("10.0.0.1", "alice")
		if ok, _ := l.allow("10.0.0.1", "alice"); !ok {
			t.Fatalf("after quiet window reset, failure %d should still be allowed", i+1)
		}
	}
	l.recordFailure("10.0.0.1", "alice")
	if ok, retry := l.allow("10.0.0.1", "alice"); ok || retry != 30*time.Second {
		t.Fatalf("after quiet window reset, 8th failure=(%v, %v), want (false, 30s)", ok, retry)
	}
}

func TestLoginLimiterSuccessResetAndIPUserIsolation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 27, 11, 0, 0, 0, time.UTC)
	l := newLoginLimiterWithClock(func() time.Time { return now })

	// 7 failures on alice from IP-A, then a valid login clears alice's username bucket.
	for i := 0; i < loginMaxFailures-1; i++ {
		l.recordFailure("10.1.0.1", "Alice")
	}
	l.recordSuccess("10.1.0.1", "alice")

	// Alice from a different IP gets a fresh 7-attempt budget (not locked on attempt 1).
	l.recordFailure("10.1.0.2", "alice")
	if ok, _ := l.allow("10.1.0.2", "alice"); !ok {
		t.Fatal("alice username bucket should have been cleared by recordSuccess")
	}

	// Meanwhile IP-A kept its 7 failures so a failure for bob immediately locks IP-A.
	l.recordFailure("10.1.0.1", "bob")
	if ok, retry := l.allow("10.1.0.1", "charlie"); ok || retry != 30*time.Second {
		t.Fatalf("IP-A should be locked across usernames: allow=(%v, %v), want (false, 30s)", ok, retry)
	}
	// Unrelated IP + unrelated user stays allowed.
	if ok, retry := l.allow("10.1.0.9", "charlie"); !ok || retry != 0 {
		t.Fatalf("unrelated IP/user should be allowed: (%v, %v)", ok, retry)
	}

	// Distributed brute-force across 8 distinct IPs targeting one username locks that username globally.
	for i := 0; i < loginMaxFailures; i++ {
		ip := "192.0.2." + string(rune('1'+i))
		l.recordFailure(ip, "victim")
	}
	if ok, retry := l.allow("198.51.100.99", "VICTIM"); ok || retry != 30*time.Second {
		t.Fatalf("distributed brute-force on victim should lock username globally: (%v, %v)", ok, retry)
	}
	// Other users on those IPs remain allowed since each IP only had 1 failure.
	if ok, _ := l.allow("192.0.2.1", "other"); !ok {
		t.Fatal("single-failure IP should remain allowed for other usernames")
	}
}

func TestLoginLimiterSlidingWindowAndStalePruning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	l := newLoginLimiterWithClock(func() time.Time { return now })

	// 4 failures at t=0, then 4 more after 5m+1s should NOT lock out (first 4 slid out).
	for i := 0; i < 4; i++ {
		l.recordFailure("10.2.0.1", "sliding")
	}
	now = now.Add(loginWindow + time.Second)
	for i := 0; i < 4; i++ {
		l.recordFailure("10.2.0.1", "sliding")
	}
	if ok, _ := l.allow("10.2.0.1", "sliding"); !ok {
		t.Fatal("failures outside sliding window should not accumulate to lockout")
	}

	// Populate additional buckets and ensure stale pruning reclaims them once expired.
	for i := 0; i < 10; i++ {
		l.recordFailure("10.3.0."+string(rune('0'+i)), "stale"+string(rune('0'+i)))
	}
	now = now.Add(loginWindow + loginPruneInterval + time.Second)
	_, _ = l.allow("10.9.9.9", "fresh")

	l.mu.Lock()
	ipLen := len(l.byIP)
	userLen := len(l.byUser)
	l.mu.Unlock()
	if ipLen != 0 || userLen != 0 {
		t.Fatalf("expected stale buckets pruned, got byIP=%d byUser=%d", ipLen, userLen)
	}
}

func TestLoginLimiterAuthLogin429RetryAfterAndConcurrency(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Date(2026, 11, 27, 13, 0, 0, 0, time.UTC)
	limiter := newLoginLimiterWithClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	for i := 0; i < loginMaxFailures; i++ {
		limiter.recordFailure("203.0.113.50", "alice")
	}
	// Advance 500ms so remaining is 29.5s -> ceiling Retry-After must be 30.
	mu.Lock()
	now = now.Add(500 * time.Millisecond)
	mu.Unlock()

	s := &Server{loginLimiter: limiter}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"Alice","password":"wrong"}`))
	req.RemoteAddr = "203.0.113.50:40000"
	rec := httptest.NewRecorder()
	s.authLogin(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status=%d body=%s, want 429", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Fatalf("Retry-After=%q, want 30", got)
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if payload["error"] != "too many failed login attempts, try again in 30s" {
		t.Fatalf("error=%q, want exact 30s message", payload["error"])
	}

	// Concurrent safety smoke test on lazily initialized Server.loginLimiter.
	lazy := &Server{}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			lim := lazy.getLoginLimiter()
			lim.recordFailure("10.0.0.8", "concurrent")
			_, _ = lim.allow("10.0.0.8", "concurrent")
			if id%4 == 0 {
				lim.recordSuccess("10.0.0.8", "concurrent")
			}
		}(i)
	}
	wg.Wait()
}
