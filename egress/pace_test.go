package egress

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPaceHostOffIsNoop(t *testing.T) {
	keepDefaultProfile(t)
	if err := SetProfile(ProfileOff); err != nil {
		t.Fatal(err)
	}
	release, err := PaceHost(context.Background(), "target.example:443")
	if err != nil {
		t.Fatalf("off PaceHost error: %v", err)
	}
	if release == nil {
		t.Fatal("off PaceHost returned nil release")
	}
	release(429, "10")
	release(200, "")
	if snap := CurrentSnapshot(); len(snap.Hosts) != 0 {
		t.Fatalf("off PaceHost recorded stats: %+v", snap.Hosts)
	}
}

func TestPaceHostRateConcurrencyAndNormalization(t *testing.T) {
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        10,
		BurstPerHost:      1,
		MaxInFlightHost:   1,
		MaxInFlightGlobal: 2,
	}, "", retryPolicy{baseBackoff: 50 * time.Millisecond, maxBackoff: time.Second}, time.Minute, defaultMaxCacheBytes)

	// Normalize host:port for default ports so Example.COM:443 shares bucket with example.com.
	r1, err := g.PaceHost(context.Background(), "Example.COM:443")
	if err != nil {
		t.Fatal(err)
	}
	if snap := g.Snapshot(); len(snap.Hosts) != 1 || snap.Hosts[0].Host != "example.com" || snap.Hosts[0].InFlight != 1 {
		t.Fatalf("while held: snapshot=%+v", snap.Hosts)
	}

	// Second concurrent caller on same host blocks on MaxInFlightHost=1 until released.
	ctxShort, cancelShort := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelShort()
	if _, err := g.PaceHost(ctxShort, "example.com"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while host slot held, got %v", err)
	}

	// Release is idempotent.
	r1(200, "")
	r1(200, "")

	// Next call on same host waits ~100ms due to RPS=10, burst=1.
	start := time.Now()
	r2, err := g.PaceHost(context.Background(), "example.com:80")
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	r2(200, "")
	if elapsed < 60*time.Millisecond {
		t.Fatalf("second PaceHost returned too early: %v", elapsed)
	}

	snap := g.Snapshot()
	if len(snap.Hosts) != 1 || snap.Hosts[0].Host != "example.com" || snap.Hosts[0].Requests != 2 || snap.Hosts[0].InFlight != 0 {
		t.Fatalf("final snapshot=%+v, want 1 host / 2 requests / 0 inflight", snap.Hosts)
	}
}

func TestPaceHostBackoffAndOverflow(t *testing.T) {
	g := fastGovernor(ProfileLimits{
		Name:              ProfileBalanced,
		RPSPerHost:        1000,
		BurstPerHost:      100,
		MaxInFlightHost:   2,
		MaxInFlightGlobal: 4,
	}, "", retryPolicy{baseBackoff: 80 * time.Millisecond, maxBackoff: 120 * time.Millisecond}, time.Minute, defaultMaxCacheBytes)

	// 503 without Retry-After triggers baseBackoff (80ms).
	r1, err := g.PaceHost(context.Background(), "api.example:8443")
	if err != nil {
		t.Fatal(err)
	}
	r1(503, "")

	start := time.Now()
	r2, err := g.PaceHost(context.Background(), "api.example:8443")
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < 60*time.Millisecond {
		t.Fatalf("expected 503 backoff wait >=60ms, got %v", elapsed)
	}

	// Huge Retry-After must cap cleanly at maxBackoff (120ms), never wrap negative/tiny.
	r2(429, "999999999999999999")
	startHuge := time.Now()
	r3, err := g.PaceHost(context.Background(), "api.example:8443")
	if err != nil {
		t.Fatal(err)
	}
	elapsedHuge := time.Since(startHuge)
	r3(200, "")
	if elapsedHuge < 90*time.Millisecond || elapsedHuge > 500*time.Millisecond {
		t.Fatalf("huge Retry-After backoff wait = %v, want ~120ms capped", elapsedHuge)
	}

	snap := g.Snapshot()
	if len(snap.Hosts) != 1 || snap.Hosts[0].Host != "api.example:8443" || snap.Hosts[0].Backoffs != 2 {
		t.Fatalf("unexpected backoff snapshot: %+v", snap.Hosts)
	}
}

func TestPaceHostContextCancelDoesNotLeakSlots(t *testing.T) {
	g := fastGovernor(ProfileLimits{
		Name:              ProfileQuiet,
		RPSPerHost:        0.5, // 2s per token after burst
		BurstPerHost:      1,
		MaxInFlightHost:   1,
		MaxInFlightGlobal: 1,
	}, "", retryPolicy{baseBackoff: time.Second, maxBackoff: 2 * time.Second}, time.Minute, defaultMaxCacheBytes)

	// Exhaust burst token.
	r1, err := g.PaceHost(context.Background(), "slow.example")
	if err != nil {
		t.Fatal(err)
	}
	r1(200, "")

	// Cancel during token-bucket sleep; host slot must be released and token refunded.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, err := g.PaceHost(ctx, "slow.example"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	// Another host can still acquire the single global slot immediately.
	rOther, err := g.PaceHost(context.Background(), "other.example")
	if err != nil {
		t.Fatalf("other host blocked after cancelled wait: %v", err)
	}
	rOther(200, "")
}
