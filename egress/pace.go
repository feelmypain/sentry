package egress

import (
	"context"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var noopRelease = func(int, string) {}

// PaceHost paces a connection or proxied request to host under the default
// governor's active profile. When ProfileOff is active it is a strict no-op
// returning a no-op release function. Callers must invoke release(statusCode,
// retryAfter) once the request completes; release is idempotent.
func PaceHost(ctx context.Context, host string) (release func(statusCode int, retryAfter string), err error) {
	return Default().PaceHost(ctx, host)
}

// PaceHost acquires per-host and global pacing slots on g for host.
// Calling release frees the in-flight slots and, for 429/503 responses, records
// bounded per-host backoff using retryAfter.
func (g *Governor) PaceHost(ctx context.Context, host string) (release func(statusCode int, retryAfter string), err error) {
	st := g.loadState()
	if st.profile == ProfileOff {
		return noopRelease, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := normalizeHost(host)
	if key == "" {
		return noopRelease, nil
	}
	releaseSlot, err := g.acquireSlot(ctx, st, key)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func(statusCode int, retryAfter string) {
		once.Do(func() {
			if statusCode == http.StatusTooManyRequests || statusCode == http.StatusServiceUnavailable {
				g.recordBackoff(st, key, statusCode, retryAfter, 0)
			}
			releaseSlot()
		})
	}, nil
}

// acquireSlot acquires a per-host concurrency slot, waits for token bucket /
// backoff / jitter, and then acquires a global concurrency slot (acquired last
// so a paced host does not occupy global capacity while sleeping).
func (g *Governor) acquireSlot(ctx context.Context, st *govState, host string) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := g.now()
	st.mu.Lock()
	h := st.hostLocked(host, now)
	st.mu.Unlock()

	waited := false
	select {
	case h.sem <- struct{}{}:
	default:
		waited = true
		select {
		case h.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	waitDur := g.reserveWait(st, h) + jitterDuration(st.limits.JitterMinMs, st.limits.JitterMaxMs)
	if waitDur > 0 {
		waited = true
		if err := sleepCtx(ctx, waitDur); err != nil {
			g.refundToken(st, h)
			<-h.sem
			return nil, err
		}
	}

	select {
	case st.globalSem <- struct{}{}:
	default:
		waited = true
		select {
		case st.globalSem <- struct{}{}:
		case <-ctx.Done():
			<-h.sem
			return nil, ctx.Err()
		}
	}

	st.mu.Lock()
	h.requests++
	if waited {
		h.paced++
	}
	h.inFlight++
	st.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			st.mu.Lock()
			h.inFlight--
			st.mu.Unlock()
			<-st.globalSem
			<-h.sem
		})
	}, nil
}

func (g *Governor) reserveWait(st *govState, h *hostState) time.Duration {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := g.now()
	burst := float64(st.limits.BurstPerHost)
	if burst < 1 {
		burst = 1
	}
	rps := st.limits.RPSPerHost
	if rps > 0 {
		elapsed := now.Sub(h.lastRefill).Seconds()
		if elapsed > 0 {
			h.tokens = min(burst, h.tokens+elapsed*rps)
		}
	} else {
		h.tokens = burst
	}
	h.lastRefill = now
	h.tokens -= 1

	var tokenWait time.Duration
	if h.tokens < 0 && rps > 0 {
		tokenWait = time.Duration((-h.tokens / rps) * float64(time.Second))
	}
	var backoffWait time.Duration
	if h.backoffUntil.After(now) {
		backoffWait = h.backoffUntil.Sub(now)
	}
	if backoffWait > tokenWait {
		return backoffWait
	}
	return tokenWait
}

func (g *Governor) refundToken(st *govState, h *hostState) {
	st.mu.Lock()
	defer st.mu.Unlock()
	burst := float64(st.limits.BurstPerHost)
	if burst < 1 {
		burst = 1
	}
	h.tokens = min(burst, h.tokens+1)
}

func jitterDuration(minMs, maxMs int) time.Duration {
	if maxMs < minMs {
		maxMs = minMs
	}
	if maxMs <= 0 {
		return 0
	}
	if minMs < 0 {
		minMs = 0
	}
	minDur := time.Duration(minMs) * time.Millisecond
	if maxMs == minMs {
		return minDur
	}
	span := time.Duration(maxMs-minMs) * time.Millisecond
	return minDur + rand.N(span+1)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func hostFromRequest(req *http.Request) string {
	if req == nil {
		return ""
	}
	if req.URL != nil && req.URL.Host != "" {
		return hostFromURL(req.URL)
	}
	return normalizeHost(req.Host)
}

func hostFromURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	p := u.Port()
	if h == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if p == "" || (scheme == "http" && p == "80") || (scheme == "https" && p == "443") {
		return h
	}
	return net.JoinHostPort(h, p)
}

func normalizeHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			if key := hostFromURL(u); key != "" {
				return key
			}
		}
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			return ""
		}
		if p == "" || p == "80" || p == "443" {
			return h
		}
		return net.JoinHostPort(h, p)
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	return strings.ToLower(s)
}
