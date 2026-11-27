package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	loginWindow        = 5 * time.Minute
	loginMaxFailures   = 8
	loginBaseLockout   = 30 * time.Second
	loginMaxLockout    = 15 * time.Minute
	loginPruneInterval = 5 * time.Minute
	loginMaxBuckets    = 2048
)

// clientIP extracts the peer IP directly from r.RemoteAddr without trusting
// spoofable proxy headers such as X-Forwarded-For.
func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	raw := strings.TrimSpace(r.RemoteAddr)
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.TrimSpace(host)
	}
	return strings.Trim(raw, "[]")
}

type loginBucket struct {
	failures    []time.Time
	lockedUntil time.Time
	lockouts    int
	lastSeen    time.Time
}

// loginLimiter tracks failed login attempts per client IP and per lowercase
// username using a sliding window with exponential backoff lockouts.
type loginLimiter struct {
	mu            sync.Mutex
	now           func() time.Time
	window        time.Duration
	maxFailures   int
	baseLockout   time.Duration
	maxLockout    time.Duration
	pruneInterval time.Duration
	lastPrune     time.Time
	byIP          map[string]*loginBucket
	byUser        map[string]*loginBucket
}

func newLoginLimiter() *loginLimiter {
	return newLoginLimiterWithClock(time.Now)
}

func newLoginLimiterWithClock(now func() time.Time) *loginLimiter {
	if now == nil {
		now = time.Now
	}
	return &loginLimiter{
		now:           now,
		window:        loginWindow,
		maxFailures:   loginMaxFailures,
		baseLockout:   loginBaseLockout,
		maxLockout:    loginMaxLockout,
		pruneInterval: loginPruneInterval,
		lastPrune:     now(),
		byIP:          map[string]*loginBucket{},
		byUser:        map[string]*loginBucket{},
	}
}

func (l *loginLimiter) currentTime() time.Time {
	if l != nil && l.now != nil {
		return l.now()
	}
	return time.Now()
}

func normalizeLoginUser(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// allow reports whether a login attempt from ip for username may proceed.
// When blocked, retryAfter is the remaining lockout duration (> 0).
func (l *loginLimiter) allow(ip, username string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.currentTime()
	l.maybePruneLocked(now)

	var maxRetry time.Duration
	if ip = strings.TrimSpace(ip); ip != "" {
		if b := l.byIP[ip]; b != nil && now.Before(b.lockedUntil) {
			if rem := b.lockedUntil.Sub(now); rem > maxRetry {
				maxRetry = rem
			}
		}
	}
	if user := normalizeLoginUser(username); user != "" {
		if b := l.byUser[user]; b != nil && now.Before(b.lockedUntil) {
			if rem := b.lockedUntil.Sub(now); rem > maxRetry {
				maxRetry = rem
			}
		}
	}
	if maxRetry > 0 {
		return false, maxRetry
	}
	return true, 0
}

// recordFailure records a failed authentication attempt for both ip and
// lowercase username, escalating lockout cooldowns when the failure threshold
// is reached.
func (l *loginLimiter) recordFailure(ip, username string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.currentTime()
	l.maybePruneLocked(now)

	if ip = strings.TrimSpace(ip); ip != "" {
		l.recordBucketFailureLocked(l.byIP, ip, now)
	}
	if user := normalizeLoginUser(username); user != "" {
		l.recordBucketFailureLocked(l.byUser, user, now)
	}
}

func (l *loginLimiter) recordBucketFailureLocked(buckets map[string]*loginBucket, key string, now time.Time) {
	b := buckets[key]
	if b == nil {
		b = &loginBucket{}
		buckets[key] = b
	}
	if now.Before(b.lockedUntil) {
		b.lastSeen = now
		return
	}
	if b.lockouts > 0 && now.Sub(b.lockedUntil) > l.window {
		b.lockouts = 0
		b.lockedUntil = time.Time{}
		b.failures = b.failures[:0]
	}

	cutoff := now.Add(-l.window)
	kept := b.failures[:0]
	for _, ts := range b.failures {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	if len(kept) > l.maxFailures {
		kept = kept[len(kept)-l.maxFailures:]
	}
	b.failures = kept
	b.lastSeen = now

	if b.lockouts > 0 || len(b.failures) >= l.maxFailures {
		b.lockouts++
		cooldown := l.baseLockout
		for i := 1; i < b.lockouts && cooldown < l.maxLockout; i++ {
			cooldown *= 2
			if cooldown > l.maxLockout {
				cooldown = l.maxLockout
			}
		}
		if cooldown > l.maxLockout {
			cooldown = l.maxLockout
		}
		b.lockedUntil = now.Add(cooldown)
	}
}

// recordSuccess clears the username failure bucket after a valid login while
// preserving the IP bucket so a valid account cannot reset IP-level throttling.
func (l *loginLimiter) recordSuccess(_ string, username string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if user := normalizeLoginUser(username); user != "" {
		delete(l.byUser, user)
	}
	l.maybePruneLocked(l.currentTime())
}

func (l *loginLimiter) maybePruneLocked(now time.Time) {
	if now.Sub(l.lastPrune) < l.pruneInterval && len(l.byIP)+len(l.byUser) <= loginMaxBuckets {
		return
	}
	l.pruneLocked(now)
}

func (l *loginLimiter) pruneLocked(now time.Time) {
	l.lastPrune = now
	l.pruneMapLocked(l.byIP, now)
	l.pruneMapLocked(l.byUser, now)
}

func (l *loginLimiter) pruneMapLocked(buckets map[string]*loginBucket, now time.Time) {
	for k, b := range buckets {
		if now.Before(b.lockedUntil) {
			continue
		}
		if now.Sub(b.lastSeen) > l.window && (b.lockedUntil.IsZero() || now.Sub(b.lockedUntil) > l.window) {
			delete(buckets, k)
		}
	}
	// Hard safety bound against high-cardinality floods from distinct keys.
	for len(buckets) > loginMaxBuckets*2 {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, b := range buckets {
			if first || b.lastSeen.Before(oldestTime) {
				oldestKey = k
				oldestTime = b.lastSeen
				first = false
			}
		}
		if first {
			break
		}
		delete(buckets, oldestKey)
	}
}
