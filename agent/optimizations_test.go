package agent

import (
	"context"
	"testing"
	"time"
)

func TestWithChatWorkDirFallbackAndOverride(t *testing.T) {
	base := context.Background()
	if got := chatWorkDirFrom(base, "/data"); got != "/data" {
		t.Fatalf("chatWorkDirFrom(base) = %q, want /data", got)
	}
	if got := chatWorkDirFrom(WithChatWorkDir(base, "   "), "/data"); got != "/data" {
		t.Fatalf("chatWorkDirFrom(blank) = %q, want /data", got)
	}
	ctx := WithChatWorkDir(base, "/data/users/alice")
	if got := chatWorkDirFrom(ctx, "/data"); got != "/data/users/alice" {
		t.Fatalf("chatWorkDirFrom(override) = %q, want /data/users/alice", got)
	}
}

func TestWithTaskLifecycleContext(t *testing.T) {
	lifecycle, cancel := context.WithCancel(context.Background())
	defer cancel()

	roundCtx, roundCancel := context.WithCancel(context.Background())
	ctx := WithTaskLifecycleContext(roundCtx, lifecycle)
	if got := taskLifecycleFrom(ctx); got != lifecycle {
		t.Fatalf("taskLifecycleFrom did not return attached lifecycle context")
	}

	// Simulate OnPlannerRound's background compaction context: outlives roundCtx,
	// cancels immediately when lifecycle cancels.
	bg, bgCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer bgCancel()
	stop := context.AfterFunc(taskLifecycleFrom(ctx), bgCancel)
	defer stop()

	roundCancel()
	if bg.Err() != nil {
		t.Fatalf("bg cancelled when single planner round ended: %v", bg.Err())
	}

	cancel()
	select {
	case <-bg.Done():
	case <-time.After(time.Second):
		t.Fatal("bg was not cancelled when task lifecycle context was cancelled")
	}
}

func TestPlannerForgetTaskEvictsTodoAndCompactorState(t *testing.T) {
	c := NewCompactor(nil, "test-model")
	c.mu.Lock()
	c.running[42] = true
	c.lastRun[42] = time.Now()
	c.mu.Unlock()

	p := NewPlanner(nil, "test-model", "/tmp", nil, 0, 0)
	p.SetCompactor(c)
	_ = p.todoFor(42)

	p.ForgetTask(42)

	p.todoMu.Lock()
	_, todoExists := p.todos[42]
	p.todoMu.Unlock()
	if todoExists {
		t.Fatal("planner.todos retained expID 42 after ForgetTask")
	}
	c.mu.Lock()
	_, runningExists := c.running[42]
	_, lastRunExists := c.lastRun[42]
	c.mu.Unlock()
	if runningExists || lastRunExists {
		t.Fatalf("compactor state retained after ForgetTask: running=%v lastRun=%v", runningExists, lastRunExists)
	}
}
