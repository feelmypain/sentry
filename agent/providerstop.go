package agent

import (
	"context"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/feelmypain/sentry/llmrec"
)

// IsRefusalReason reports whether a provider stop/finish reason indicates that
// the provider's safety or content-policy filter declined the request rather
// than the model naturally ending its turn.
func IsRefusalReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "refusal", "content_filter", "safety", "recitation":
		return true
	default:
		return false
	}
}

// IsRefusalStop is an alias for IsRefusalReason for callers inspecting raw
// provider stop reasons.
func IsRefusalStop(stopReason string) bool {
	return IsRefusalReason(stopReason)
}

// StopTracker records the latest provider stop reason observed during one
// agent run. The harness does not expose stop_reason on Terminal events: a
// refused turn has no text and no tool calls, so it ends as ReasonCompleted
// unless the provider stop reason is tracked alongside the run.
type StopTracker struct {
	mu   sync.Mutex
	last string
}

// Record stores the latest stop reason reported by the provider.
func (t *StopTracker) Record(reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.last = reason
	t.mu.Unlock()
}

// LastReason returns the latest provider stop reason observed for this run, or
// "" when none has been recorded yet.
func (t *StopTracker) LastReason() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last
}

// Refused reports whether the latest observed provider stop reason is a safety
// or policy refusal.
func (t *StopTracker) Refused() bool {
	return IsRefusalReason(t.LastReason())
}

type stopTrackerKey struct{}

// WithStopTracker attaches a fresh StopTracker to ctx and subscribes it to
// llmrec.WithStopSink so every completed model call made under the returned
// context updates the tracker.
func WithStopTracker(ctx context.Context) (context.Context, *StopTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := &StopTracker{}
	ctx = context.WithValue(ctx, stopTrackerKey{}, t)
	ctx = llmrec.WithStopSink(ctx, t.Record)
	return ctx, t
}

// StopTrackerFrom returns the StopTracker attached to ctx, or nil when none is set.
func StopTrackerFrom(ctx context.Context) *StopTracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(stopTrackerKey{}).(*StopTracker)
	return t
}

// LastStopReason returns the latest provider stop reason recorded on ctx, or ""
// when no StopTracker is attached or no model call has completed.
func LastStopReason(ctx context.Context) string {
	return StopTrackerFrom(ctx).LastReason()
}

// refusalStopHooks wraps a harness.HookRunner so that after a provider refusal,
// Stop lets the turn terminate immediately instead of triggering idle-turn
// continuation nudges.
type refusalStopHooks struct {
	inner harness.HookRunner
}

func (h refusalStopHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	return h.inner.PreToolUse(ctx, name, input)
}

func (h refusalStopHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	h.inner.PostToolUse(ctx, name, input, result, isErr)
}

func (h refusalStopHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	if StopTrackerFrom(ctx).Refused() {
		return false, nil, ""
	}
	return h.inner.Stop(ctx, messages)
}
