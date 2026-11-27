package agent

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/feelmypain/sentry/llmrec"
)

type stopTestProvider struct{ stop string }

func (p stopTestProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 41}}, nil) {
			return
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: p.stop}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (p stopTestProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{Role: llm.RoleAssistant}, p.stop, llm.Usage{InputTokens: 41}, nil
}

func streamStopUnder(t *testing.T, ctx context.Context, stop string) {
	t.Helper()
	rec := llmrec.Wrap(stopTestProvider{stop: stop}, nil, "model", "profile", "", "", func() bool { return false })
	for _, err := range rec.Stream(ctx, llm.CompletionRequest{}) {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestIsRefusalReason(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"refusal":          true,
		"REFUSAL":          true,
		"content_filter":   true,
		"Content_Filter":   true,
		"safety":           true,
		"SAFETY":           true,
		"recitation":       true,
		" Recitation ":     true,
		"end_turn":         false,
		"tool_use":         false,
		"max_tokens":       false,
		"stop":             false,
		"length":           false,
		"":                 false,
		"unknown_provider": false,
	}
	for reason, want := range cases {
		if got := IsRefusalReason(reason); got != want {
			t.Errorf("IsRefusalReason(%q) = %v, want %v", reason, got, want)
		}
		if got := IsRefusalStop(reason); got != want {
			t.Errorf("IsRefusalStop(%q) = %v, want %v", reason, got, want)
		}
	}
}

func TestStopTrackerFedByRecorder(t *testing.T) {
	t.Parallel()
	ctx, tracker := WithStopTracker(context.Background())
	if tracker.LastReason() != "" || tracker.Refused() {
		t.Fatalf("fresh tracker = (%q, %v)", tracker.LastReason(), tracker.Refused())
	}
	if StopTrackerFrom(ctx) != tracker {
		t.Fatal("StopTrackerFrom did not return attached tracker")
	}

	streamStopUnder(t, ctx, "refusal")
	if tracker.LastReason() != "refusal" || !tracker.Refused() || LastStopReason(ctx) != "refusal" {
		t.Fatalf("after refusal: last=%q refused=%v", tracker.LastReason(), tracker.Refused())
	}

	// Complete path also feeds the stop sink.
	rec := llmrec.Wrap(stopTestProvider{stop: "SAFETY"}, nil, "model", "profile", "", "", func() bool { return false })
	if _, _, _, err := rec.Complete(ctx, llm.CompletionRequest{}); err != nil {
		t.Fatal(err)
	}
	if tracker.LastReason() != "SAFETY" || !tracker.Refused() {
		t.Fatalf("after Complete SAFETY: last=%q refused=%v", tracker.LastReason(), tracker.Refused())
	}

	// Subsequent normal completion clears refusal state.
	streamStopUnder(t, ctx, "end_turn")
	if tracker.LastReason() != "end_turn" || tracker.Refused() {
		t.Fatalf("after end_turn: last=%q refused=%v", tracker.LastReason(), tracker.Refused())
	}

	// Nested tracker stays isolated from outer tracker.
	innerCtx, inner := WithStopTracker(ctx)
	streamStopUnder(t, innerCtx, "content_filter")
	if !inner.Refused() || inner.LastReason() != "content_filter" {
		t.Fatalf("inner tracker = (%q, %v)", inner.LastReason(), inner.Refused())
	}
	if tracker.Refused() || tracker.LastReason() != "end_turn" {
		t.Fatalf("outer tracker polluted: (%q, %v)", tracker.LastReason(), tracker.Refused())
	}

	// Nil / missing tracker safety.
	var nilTracker *StopTracker
	if nilTracker.LastReason() != "" || nilTracker.Refused() {
		t.Fatal("nil StopTracker must be safe and report not refused")
	}
	if LastStopReason(context.Background()) != "" {
		t.Fatal("background context without tracker must report empty reason")
	}
}

type stubStopHooks struct {
	stopCalls int
}

func (s *stubStopHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}

func (s *stubStopHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}

func (s *stubStopHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	s.stopCalls++
	return false, []string{"nudge idle turn"}, ""
}

func TestRefusalStopHooksSkipsIdleTurnRetries(t *testing.T) {
	t.Parallel()
	inner := &stubStopHooks{}
	wrapped := refusalStopHooks{inner: inner}

	ctx, _ := WithStopTracker(context.Background())
	streamStopUnder(t, ctx, "refusal")
	prevent, blocking, msg := wrapped.Stop(ctx, nil)
	if prevent || len(blocking) != 0 || msg != "" {
		t.Fatalf("refused turn should not nudge: prevent=%v blocking=%v msg=%q", prevent, blocking, msg)
	}
	if inner.stopCalls != 0 {
		t.Fatalf("inner Stop hook called %d times after refusal, want 0", inner.stopCalls)
	}

	// Non-refusal turn delegates to inner hook.
	streamStopUnder(t, ctx, "end_turn")
	_, blocking, _ = wrapped.Stop(ctx, nil)
	if len(blocking) != 1 || inner.stopCalls != 1 {
		t.Fatalf("non-refusal turn did not delegate: blocking=%v calls=%d", blocking, inner.stopCalls)
	}
}

func TestTerminalTextReportsProviderRefusal(t *testing.T) {
	t.Parallel()
	trace := &runTrace{startedAt: time.Now()}
	for _, stop := range []string{"refusal", "content_filter", "safety", "recitation"} {
		ctx, _ := WithStopTracker(context.Background())
		streamStopUnder(t, ctx, stop)
		summary, detail := terminalText(ctx, &harness.Terminal{Reason: harness.ReasonCompleted}, trace)
		if !strings.Contains(summary, "provider refusal (stop_reason "+stop+")") {
			t.Fatalf("%s: summary missing refusal label: %q", stop, summary)
		}
		if !strings.Contains(detail, "stop_reason `"+stop+"`") {
			t.Fatalf("%s: detail missing stop_reason:\n%s", stop, detail)
		}
	}

	// Normal end_turn keeps completed wording.
	ctx, _ := WithStopTracker(context.Background())
	streamStopUnder(t, ctx, "end_turn")
	summary, _ := terminalText(ctx, &harness.Terminal{Reason: harness.ReasonCompleted}, trace)
	if strings.Contains(summary, "provider refusal") {
		t.Fatalf("ordinary end_turn misreported as refusal: %q", summary)
	}
}
