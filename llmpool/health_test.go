package llmpool

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseRetryAfterOverflowAndBounds(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	maxDelay := 5 * time.Minute

	// Huge second counts must never wrap time.Duration into negative or tiny values.
	for _, raw := range []string{
		"999999999999999999",
		"9223372036854775807",
		"9223372037",
		"99999999999999999999999999999",
		"301",
		"-5",
		"",
		"not-a-number",
	} {
		d, ok := parseRetryAfterAt(raw, now, maxDelay)
		if ok || d != 0 {
			t.Errorf("parseRetryAfterAt(%q) = (%v, %v), want (0, false)", raw, d, ok)
		}
	}

	// Valid delta-seconds within maxDelay.
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"0", 0},
		{" 15 ", 15 * time.Second},
		{"300", 5 * time.Minute},
	} {
		d, ok := parseRetryAfterAt(tc.raw, now, maxDelay)
		if !ok || d != tc.want {
			t.Errorf("parseRetryAfterAt(%q) = (%v, %v), want (%v, true)", tc.raw, d, ok, tc.want)
		}
	}

	// HTTP-date within, past, and beyond maxDelay.
	if d, ok := parseRetryAfterAt(now.Add(45*time.Second).UTC().Format(http.TimeFormat), now, maxDelay); !ok || d != 45*time.Second {
		t.Fatalf("HTTP-date +45s = (%v, %v), want (45s, true)", d, ok)
	}
	if d, ok := parseRetryAfterAt(now.Add(-10*time.Second).UTC().Format(http.TimeFormat), now, maxDelay); !ok || d != 0 {
		t.Fatalf("HTTP-date past = (%v, %v), want (0, true)", d, ok)
	}
	if d, ok := parseRetryAfterAt(now.Add(time.Hour).UTC().Format(http.TimeFormat), now, maxDelay); ok || d != 0 {
		t.Fatalf("HTTP-date +1h = (%v, %v), want (0, false)", d, ok)
	}

	// Exported ParseRetryAfter uses top ladder rung (30m) when maxDelay <= 0.
	if d, ok := ParseRetryAfter("999999999999999999", 0); ok || d != 0 {
		t.Fatalf("ParseRetryAfter overflow = (%v, %v), want (0, false)", d, ok)
	}
	if d, ok := ParseRetryAfter("120", 0); !ok || d != 2*time.Minute {
		t.Fatalf("ParseRetryAfter(120, 0) = (%v, %v), want (2m, true)", d, ok)
	}
}

// persist and forget run under r.mu so a later update to the same profile
// cannot enqueue ahead of an earlier one.
func TestHealthCallbacksStayInStateOrder(t *testing.T) {
	var entered atomic.Int32
	firstIn := make(chan struct{})
	release := make(chan struct{})
	block := func() {
		if entered.Add(1) == 1 {
			close(firstIn)
			<-release
		}
	}
	reg := NewRegistry(
		func(int64, State) { block() },
		func(int64) { block() },
	)
	go reg.Trip(1, "down", true)
	select {
	case <-firstIn:
	case <-time.After(2 * time.Second):
		t.Fatal("Trip did not reach persist")
	}
	passed := make(chan struct{})
	go func() {
		reg.Pass(1)
		close(passed)
	}()
	select {
	case <-passed:
		t.Fatal("Pass ran while Trip's persist was still holding the lock")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-passed:
	case <-time.After(2 * time.Second):
		t.Fatal("Pass did not finish after Trip released the lock")
	}
	if entered.Load() != 2 {
		t.Fatalf("callbacks=%d, want 2 (Trip then Pass)", entered.Load())
	}
}
