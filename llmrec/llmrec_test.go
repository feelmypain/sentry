package llmrec

import (
	"context"
	"errors"
	"iter"
	"os"
	"testing"

	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

type completeProvider struct{}

func (completeProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(func(llm.StreamEvent, error) bool) {}
}

func (completeProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: llm.BlockThinking, Thinking: "reasoning"},
			llm.TextBlock("answer"),
		},
	}, "stop", llm.Usage{InputTokens: 7, OutputTokens: 3}, nil
}

func TestTaskIDContextUsesExplicitRegistryID(t *testing.T) {
	ctx := WithTaskID(context.Background(), " 42 ")
	if got := TaskIDFrom(ctx); got != "42" {
		t.Fatalf("TaskIDFrom()=%q want 42", got)
	}
	if got := TaskIDFrom(WithTaskID(ctx, "   ")); got != "42" {
		t.Fatalf("blank task id should preserve parent context, got %q", got)
	}
	if got := TaskIDFrom(nil); got != "" {
		t.Fatalf("nil context returned %q", got)
	}
}

func TestParseSessionFallbackIsExplorationScoped(t *testing.T) {
	taskID, worker := parseSession("exp12-worker-i99")
	if taskID != "12" || worker != "worker" {
		t.Fatalf("parseSession()=(%q,%q)", taskID, worker)
	}
	if taskID, worker := parseSession("not-a-task"); taskID != "" || worker != "" {
		t.Fatalf("unexpected non-session parse: (%q,%q)", taskID, worker)
	}
}

func TestCompleteForwardsAtomicResponse(t *testing.T) {
	recorder := Wrap(completeProvider{}, nil, "model", "profile", "", "", func() bool { return false })
	msg, stopReason, usage, err := recorder.Complete(context.Background(), llm.CompletionRequest{})
	if err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	if got := msg.Text(); got != "answer" {
		t.Fatalf("Complete() text=%q want answer", got)
	}
	if stopReason != "stop" {
		t.Fatalf("Complete() stop reason=%q want stop", stopReason)
	}
	if usage.InputTokens != 7 || usage.OutputTokens != 3 {
		t.Fatalf("Complete() usage=%+v", usage)
	}
}

type meteredStreamProvider struct{ completeProvider }

func (meteredStreamProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 23}}, nil) {
			return
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, Usage: llm.Usage{OutputTokens: 5}}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

type refusalStreamProvider struct{ completeProvider }

func (refusalStreamProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 41}}, nil) {
			return
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "refusal", Usage: llm.Usage{OutputTokens: 2}}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

type failingProvider struct{}

func (failingProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("upstream error"))
	}
}

func (failingProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, errors.New("upstream error")
}

func TestWithStopSinkReceivesStopReason(t *testing.T) {
	var got []string
	ctx := WithStopSink(context.Background(), func(stopReason string) {
		got = append(got, stopReason)
	})

	recorder := Wrap(refusalStreamProvider{}, nil, "model", "profile", "", "", func() bool { return false })
	for _, err := range recorder.Stream(ctx, llm.CompletionRequest{}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := recorder.Complete(ctx, llm.CompletionRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "refusal" || got[1] != "stop" {
		t.Fatalf("stop sink saw %q, want [refusal stop]", got)
	}

	// Errors must not invoke the stop sink.
	errRec := Wrap(failingProvider{}, nil, "model", "profile", "", "", func() bool { return false })
	for range errRec.Stream(ctx, llm.CompletionRequest{}) {
	}
	_, _, _, _ = errRec.Complete(ctx, llm.CompletionRequest{})
	if len(got) != 2 {
		t.Fatalf("stop sink invoked on failed calls: %q", got)
	}

	// Missing sink is a safe no-op.
	for _, err := range recorder.Stream(context.Background(), llm.CompletionRequest{}) {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestEarlyStreamConsumerExitMarksUsageError(t *testing.T) {
	for _, tc := range []struct {
		name       string
		breakOn    llm.StreamEventType
		cancelCtx  bool
		wantStatus string
		wantSink   bool
	}{
		{name: "full completion", wantStatus: "ok", wantSink: true},
		{name: "abandon before message_stop with live ctx", breakOn: llm.SEMessageDelta, cancelCtx: false, wantStatus: "error", wantSink: false},
		{name: "cancel before message_stop", breakOn: llm.SEMessageDelta, cancelCtx: true, wantStatus: "error", wantSink: false},
		{name: "break on message_stop with live ctx", breakOn: llm.SEMessageStop, cancelCtx: false, wantStatus: "ok", wantSink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var statuses []string
			var usages []llm.Usage
			var stops []string

			ctx, cancel := context.WithCancel(WithStopSink(context.Background(), func(s string) {
				stops = append(stops, s)
			}))
			defer cancel()

			recorder := Wrap(refusalStreamProvider{}, nil, "fixture", "prof", "", "", func() bool { return false })
			recorder.onUsage = func(status string, usage llm.Usage) {
				statuses = append(statuses, status)
				usages = append(usages, usage)
			}

			for ev, err := range recorder.Stream(ctx, llm.CompletionRequest{}) {
				if err != nil {
					t.Fatal(err)
				}
				if tc.breakOn != "" && ev.Type == tc.breakOn {
					if tc.cancelCtx {
						cancel()
					}
					break
				}
			}

			if len(statuses) != 1 || statuses[0] != tc.wantStatus {
				t.Fatalf("recorded statuses=%q, want [%q]", statuses, tc.wantStatus)
			}
			if usages[0].InputTokens != 41 || usages[0].OutputTokens != 2 {
				t.Fatalf("recorded usage=%+v, want 41/2", usages[0])
			}
			if tc.wantSink && (len(stops) != 1 || stops[0] != "refusal") {
				t.Fatalf("stop sink=%q, want [refusal]", stops)
			}
			if !tc.wantSink && len(stops) != 0 {
				t.Fatalf("stop sink unexpectedly fired on incomplete stream: %q", stops)
			}
		})
	}
}

func TestSideUsageRecordedOnceOnConsumerCancellation(t *testing.T) {
	dsn := os.Getenv("SENTRY_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated SENTRY_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	for _, mode := range []string{"full", "cancel", "abandon"} {
		profile := "btw-metering-" + uuid.NewString()
		ctx, cancel := context.WithCancel(transcript.WithSessionID(t.Context(), "exp0-btw-test"))
		recorder := Wrap(meteredStreamProvider{}, pg, "fixture", profile, "", "", func() bool { return false })
		for event, err := range recorder.Stream(ctx, llm.CompletionRequest{}) {
			if err != nil {
				t.Fatal(err)
			}
			if mode != "full" && event.Type == llm.SEMessageDelta {
				if mode == "cancel" {
					cancel()
				}
				break // Consumer exits before the provider can return a cancellation event.
			}
		}
		cancel()
		var count, input, output int
		var worker, status string
		err = pg.QueryRow(`SELECT count(*),max(input_tokens),max(output_tokens),max(worker),max(status)
FROM llm_usage WHERE profile_name=$1`, profile).Scan(&count, &input, &output, &worker, &status)
		_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus := "ok"
		if mode != "full" {
			wantStatus = "error"
		}
		if count != 1 || input != 23 || output != 5 || worker != "btw" || status != wantStatus {
			t.Fatalf("mode=%s: count=%d usage=%d/%d worker=%q status=%q", mode, count, input, output, worker, status)
		}
	}
}
