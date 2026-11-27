package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/feelmypain/sentry/agent"
	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
)

type fakeMCPClient struct {
	tools      []actool.CoreTool
	toolsErr   error
	toolsCalls atomic.Int32
	closeCalls atomic.Int32
}

func (f *fakeMCPClient) Tools(context.Context) ([]actool.CoreTool, error) {
	f.toolsCalls.Add(1)
	if f.toolsErr != nil {
		return nil, f.toolsErr
	}
	return f.tools, nil
}

func (f *fakeMCPClient) Close() error {
	f.closeCalls.Add(1)
	return nil
}

func TestLazyMCPServerAndTool(t *testing.T) {
	srvMeta := &db.MCPServer{ID: 7, Name: "browser", Transport: "stdio", Command: "npx"}

	t.Run("never connected Close is a no-op and blocks subsequent connect", func(t *testing.T) {
		var connectCalls atomic.Int32
		lazy := newLazyMCPServer(srvMeta, func(context.Context, *db.MCPServer) (mcpClient, error) {
			connectCalls.Add(1)
			return &fakeMCPClient{}, nil
		})
		lt := &lazyMCPTool{srv: lazy, name: "mcp__browser__open", desc: "cached open desc"}

		if got := lt.Name(); got != "mcp__browser__open" {
			t.Fatalf("Name() = %q, want mcp__browser__open", got)
		}
		if got := lt.Description(); got != "cached open desc" {
			t.Fatalf("Description() = %q, want cached open desc", got)
		}
		if got := lt.Prompt(); got != "" {
			t.Fatalf("Prompt() = %q, want empty before connect", got)
		}
		schema := lt.InputSchema()
		if schema["type"] != "object" {
			t.Fatalf("InputSchema() before connect = %#v, want object stub", schema)
		}
		if lt.IsReadOnly(nil) || lt.IsConcurrencySafe(nil) {
			t.Fatal("expected fail-closed flags before connect")
		}
		dec := lt.CheckPermissions(context.Background(), nil, permission.Context{})
		if dec.Behavior != permission.Ask {
			t.Fatalf("CheckPermissions before connect = %+v, want Ask", dec)
		}
		if connectCalls.Load() != 0 {
			t.Fatalf("connectFn called %d times before unlock/call, want 0", connectCalls.Load())
		}

		if err := lazy.Close(); err != nil {
			t.Fatalf("Close() error: %v", err)
		}
		if err := lazy.Close(); err != nil {
			t.Fatalf("second Close() error: %v", err)
		}
		if connectCalls.Load() != 0 {
			t.Fatalf("Close() must not dial; connectCalls=%d", connectCalls.Load())
		}
		if err := lazy.ensureConnected(context.Background()); err == nil {
			t.Fatal("expected error connecting closed lazyMCPServer")
		}
	})

	t.Run("ensureConnected dials once and upgrades schema/desc/call", func(t *testing.T) {
		var connectCalls atomic.Int32
		var execCalls atomic.Int32
		realSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{"type": "string"},
			},
			"required": []any{"url"},
		}
		realTool := actool.Build(actool.Spec{
			Name:        "mcp__browser__open",
			Description: "live open description",
			Prompt:      "live prompt",
			Schema:      realSchema,
			ReadOnly:    func(json.RawMessage) bool { return true },
			Concurrent:  func(json.RawMessage) bool { return true },
			Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
				return permission.Allowed()
			},
			Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
				execCalls.Add(1)
				return actool.Text("opened:" + string(in)), nil
			},
		})
		client := &fakeMCPClient{tools: []actool.CoreTool{realTool}}
		lazy := newLazyMCPServer(srvMeta, func(context.Context, *db.MCPServer) (mcpClient, error) {
			connectCalls.Add(1)
			return client, nil
		})
		lt := &lazyMCPTool{srv: lazy, name: "mcp__browser__open", desc: "cached open desc"}

		// Concurrent ensureConnected calls must dial exactly once.
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := lazy.ensureConnected(context.Background()); err != nil {
					t.Errorf("ensureConnected: %v", err)
				}
			}()
		}
		wg.Wait()

		if connectCalls.Load() != 1 || client.toolsCalls.Load() != 1 {
			t.Fatalf("connectCalls=%d toolsCalls=%d, want 1, 1", connectCalls.Load(), client.toolsCalls.Load())
		}
		if got := lt.Description(); got != "live open description" {
			t.Fatalf("Description() after connect = %q", got)
		}
		if got := lt.Prompt(); got != "live prompt" {
			t.Fatalf("Prompt() after connect = %q", got)
		}
		if props, _ := lt.InputSchema()["properties"].(map[string]any); props["url"] == nil {
			t.Fatalf("InputSchema() after connect = %#v, missing url prop", lt.InputSchema())
		}
		if !lt.IsReadOnly(nil) || !lt.IsConcurrencySafe(nil) {
			t.Fatal("expected real tool flags after connect")
		}
		if dec := lt.CheckPermissions(context.Background(), nil, permission.Context{}); dec.Behavior != permission.Allow {
			t.Fatalf("CheckPermissions after connect = %+v, want Allow", dec)
		}

		res, err := lt.Call(context.Background(), json.RawMessage(`{"url":"https://example.com"}`), nil)
		if err != nil {
			t.Fatalf("Call() err = %v", err)
		}
		if res.IsError || res.Flatten() != `opened:{"url":"https://example.com"}` {
			t.Fatalf("unexpected Call() result: %+v", res)
		}
		if execCalls.Load() != 1 || connectCalls.Load() != 1 {
			t.Fatalf("execCalls=%d connectCalls=%d, want 1, 1", execCalls.Load(), connectCalls.Load())
		}

		if err := lazy.Close(); err != nil {
			t.Fatalf("Close() err = %v", err)
		}
		if err := lazy.Close(); err != nil {
			t.Fatalf("second Close() err = %v", err)
		}
		if client.closeCalls.Load() != 1 {
			t.Fatalf("client.Close called %d times, want 1", client.closeCalls.Load())
		}
	})

	t.Run("direct Call connects lazily and Tools error closes client", func(t *testing.T) {
		badClient := &fakeMCPClient{toolsErr: errors.New("tools/list boom")}
		var calls atomic.Int32
		goodTool := actool.Build(actool.Spec{
			Name: "mcp__browser__ping",
			Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
				return actool.Text("pong"), nil
			},
		})
		goodClient := &fakeMCPClient{tools: []actool.CoreTool{goodTool}}
		lazy := newLazyMCPServer(srvMeta, func(context.Context, *db.MCPServer) (mcpClient, error) {
			if calls.Add(1) == 1 {
				return badClient, nil
			}
			return goodClient, nil
		})
		lt := &lazyMCPTool{srv: lazy, name: "mcp__browser__ping", desc: "ping"}

		// First attempt fails at Tools(): badClient must be closed to avoid leak.
		res, err := lt.Call(context.Background(), nil, nil)
		if err != nil {
			t.Fatalf("expected tool error result, got Go err %v", err)
		}
		if !res.IsError || !strings.Contains(res.Flatten(), "tools/list boom") {
			t.Fatalf("unexpected first Call result: %+v", res)
		}
		if badClient.closeCalls.Load() != 1 {
			t.Fatalf("badClient.Close called %d times, want 1", badClient.closeCalls.Load())
		}

		// Second attempt succeeds lazily and delegates to goodTool.
		res, err = lt.Call(context.Background(), nil, nil)
		if err != nil {
			t.Fatalf("second Call err = %v", err)
		}
		if res.IsError || res.Flatten() != "pong" {
			t.Fatalf("unexpected second Call result: %+v", res)
		}
		_ = lazy.Close()
		if goodClient.closeCalls.Load() != 1 {
			t.Fatalf("goodClient.Close called %d times, want 1", goodClient.closeCalls.Load())
		}
	})
}

func TestSkillDirCacheAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	skillPath := filepath.Join(dir, "alpha")
	if err := os.MkdirAll(skillPath, 0o755); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillPath, "SKILL.md")
	writeSkill := func(desc string) {
		t.Helper()
		content := "---\nname: alpha\ndescription: " + desc + "\nmcps: browser\n---\nstep 1"
		if err := os.WriteFile(skillFile, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSkill("v1")
	invalidateSkillDirCache(dir)
	t.Cleanup(func() { invalidateSkillDirCache(dir) })

	got1, err := cachedLoadSkillDir(dir)
	if err != nil {
		t.Fatalf("cachedLoadSkillDir v1: %v", err)
	}
	if len(got1) != 1 || got1[0].Description != "v1" {
		t.Fatalf("unexpected v1 skills: %+v", got1)
	}
	// Mutating returned snapshot must not corrupt cached data.
	got1[0].Description = "mutated"
	got1[0].MCPs[0] = "tampered"

	// Overwrite file on disk; cache should still return immutable v1 before invalidation.
	writeSkill("v2")
	got2, err := cachedLoadSkillDir(dir)
	if err != nil {
		t.Fatalf("cachedLoadSkillDir cached: %v", err)
	}
	if len(got2) != 1 || got2[0].Description != "v1" || len(got2[0].MCPs) != 1 || got2[0].MCPs[0] != "browser" {
		t.Fatalf("expected immutable cached v1 snapshot, got %+v", got2)
	}

	// Explicit invalidation forces reload from disk.
	invalidateSkillDirCache(dir)
	got3, err := cachedLoadSkillDir(dir)
	if err != nil {
		t.Fatalf("cachedLoadSkillDir v2: %v", err)
	}
	if len(got3) != 1 || got3[0].Description != "v2" {
		t.Fatalf("expected refreshed v2 after invalidation, got %+v", got3)
	}

	// Wildcard invalidation clears all cached directories.
	writeSkill("v3")
	invalidateSkillDirCache("")
	got4, err := cachedLoadSkillDir(dir)
	if err != nil {
		t.Fatalf("cachedLoadSkillDir v3: %v", err)
	}
	if len(got4) != 1 || got4[0].Description != "v3" {
		t.Fatalf("expected refreshed v3 after wildcard invalidation, got %+v", got4)
	}

	// TTL expiry verified deterministically with a controlled clock.
	now := time.Unix(1000, 0)
	store := newSkillDirCacheStore(func() time.Time { return now })
	var loads int
	loader := func(string) (*skill.Registry, error) {
		loads++
		return skill.NewRegistry(skill.Skill{Name: "s", Description: "d"}), nil
	}
	if _, err := store.load(dir, loader); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(dir, loader); err != nil {
		t.Fatal(err)
	}
	if loads != 1 {
		t.Fatalf("expected 1 load within TTL, got %d", loads)
	}
	now = now.Add(skillDirCacheTTL + time.Second)
	if _, err := store.load(dir, loader); err != nil {
		t.Fatal(err)
	}
	if loads != 2 {
		t.Fatalf("expected reload after TTL expiry, got %d", loads)
	}
}

func TestAgentCacheIsolationAndInvalidation(t *testing.T) {
	// Nil *db.DB safety on package-level helpers.
	if a, err := cachedAgentByKey(nil, "worker"); a != nil || err != nil {
		t.Fatalf("cachedAgentByKey(nil) = (%v, %v), want (nil, nil)", a, err)
	}
	if p, err := cachedCurrentPrompt(nil, 1); p != "" || err != nil {
		t.Fatalf("cachedCurrentPrompt(nil) = (%q, %v), want (\"\", nil)", p, err)
	}
	invalidateAgentCache(nil, "")

	now := time.Unix(2000, 0)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	store := newAgentCacheStore(clock)
	pgA := &db.DB{}
	pgB := &db.DB{}

	profA := int64(11)
	profB := int64(22)
	var fetchA, fetchB, promptA atomic.Int32

	a1, err := store.getAgent(pgA, "worker", func(key string) (*db.Agent, error) {
		fetchA.Add(1)
		p := profA
		return &db.Agent{ID: 1, Key: key, MaxTurns: 10, LLMProfileID: &p}, nil
	})
	if err != nil || a1 == nil || a1.MaxTurns != 10 || *a1.LLMProfileID != 11 {
		t.Fatalf("unexpected initial fetch: %+v err=%v", a1, err)
	}
	// Mutate returned copy — cached entry must remain untouched.
	a1.MaxTurns = 999
	*a1.LLMProfileID = 777

	// Second read hits cache and returns clean copy.
	a2, err := store.getAgent(pgA, "worker", func(string) (*db.Agent, error) {
		fetchA.Add(1)
		return nil, errors.New("should not fetch")
	})
	if err != nil || a2.MaxTurns != 10 || *a2.LLMProfileID != 11 {
		t.Fatalf("cached copy was mutated or missed: %+v err=%v", a2, err)
	}
	if fetchA.Load() != 1 {
		t.Fatalf("fetchA=%d, want 1", fetchA.Load())
	}

	// Second DB handle is completely isolated from pgA.
	b1, err := store.getAgent(pgB, "worker", func(key string) (*db.Agent, error) {
		fetchB.Add(1)
		p := profB
		return &db.Agent{ID: 2, Key: key, MaxTurns: 20, LLMProfileID: &p}, nil
	})
	if err != nil || b1.MaxTurns != 20 || *b1.LLMProfileID != 22 {
		t.Fatalf("pgB isolated fetch failed: %+v err=%v", b1, err)
	}

	// Cache another key on pgA plus prompt on pgA.
	_, _ = store.getAgent(pgA, "planner", func(key string) (*db.Agent, error) {
		return &db.Agent{ID: 3, Key: key, MaxTurns: 30}, nil
	})
	p1, err := store.getPrompt(pgA, 1, func(int64) (string, error) {
		promptA.Add(1)
		return "prompt-v1", nil
	})
	if err != nil || p1 != "prompt-v1" {
		t.Fatalf("prompt fetch: %q err=%v", p1, err)
	}

	// Key-specific invalidation evicts "worker" and prompts on pgA, preserves "planner" on pgA and "worker" on pgB.
	store.invalidate(pgA, "worker")
	a3, err := store.getAgent(pgA, "worker", func(key string) (*db.Agent, error) {
		fetchA.Add(1)
		return &db.Agent{ID: 1, Key: key, MaxTurns: 15}, nil
	})
	if err != nil || a3.MaxTurns != 15 || fetchA.Load() != 2 {
		t.Fatalf("expected fresh fetch after invalidate: %+v fetchA=%d", a3, fetchA.Load())
	}
	p2, err := store.getPrompt(pgA, 1, func(int64) (string, error) {
		promptA.Add(1)
		return "prompt-v2", nil
	})
	if err != nil || p2 != "prompt-v2" || promptA.Load() != 2 {
		t.Fatalf("expected prompt refresh after invalidate: %q count=%d", p2, promptA.Load())
	}
	pl, err := store.getAgent(pgA, "planner", func(string) (*db.Agent, error) {
		return nil, errors.New("planner should still be cached")
	})
	if err != nil || pl.MaxTurns != 30 {
		t.Fatalf("unrelated key on pgA was evicted: %+v err=%v", pl, err)
	}
	b2, err := store.getAgent(pgB, "worker", func(string) (*db.Agent, error) {
		return nil, errors.New("pgB should still be cached")
	})
	if err != nil || b2.MaxTurns != 20 {
		t.Fatalf("pgB entry was evicted by pgA invalidation: %+v err=%v", b2, err)
	}

	// Wildcard invalidation clears all keys on pgA without touching pgB.
	store.invalidate(pgA, "")
	pl2, err := store.getAgent(pgA, "planner", func(key string) (*db.Agent, error) {
		return &db.Agent{ID: 3, Key: key, MaxTurns: 35}, nil
	})
	if err != nil || pl2.MaxTurns != 35 {
		t.Fatalf("expected planner reload after wildcard invalidate: %+v err=%v", pl2, err)
	}
	if b3, err := store.getAgent(pgB, "worker", func(string) (*db.Agent, error) {
		return nil, errors.New("pgB should remain cached")
	}); err != nil || b3.MaxTurns != 20 {
		t.Fatalf("pgB affected by pgA wildcard invalidate: %+v err=%v", b3, err)
	}

	// DB errors are never cached.
	if _, err := store.getAgent(pgA, "broken", func(string) (*db.Agent, error) {
		return nil, errors.New("transient db error")
	}); err == nil {
		t.Fatal("expected error")
	}
	okAg, err := store.getAgent(pgA, "broken", func(key string) (*db.Agent, error) {
		return &db.Agent{ID: 9, Key: key}, nil
	})
	if err != nil || okAg == nil || okAg.ID != 9 {
		t.Fatalf("DB error was wrongly cached: %+v err=%v", okAg, err)
	}

	// Generation guard prevents an in-flight stale read from poisoning the cache after invalidation.
	fetchStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = store.getAgent(pgA, "racy", func(key string) (*db.Agent, error) {
			close(fetchStarted)
			<-releaseFetch
			return &db.Agent{ID: 50, Key: key, MaxTurns: 1}, nil
		})
	}()
	<-fetchStarted
	store.invalidate(pgA, "racy")
	close(releaseFetch)
	<-done

	fresh, err := store.getAgent(pgA, "racy", func(key string) (*db.Agent, error) {
		return &db.Agent{ID: 50, Key: key, MaxTurns: 2}, nil
	})
	if err != nil || fresh.MaxTurns != 2 {
		t.Fatalf("stale in-flight read poisoned cache after invalidate: %+v err=%v", fresh, err)
	}

	// TTL expiry reloads fresh values.
	advance(agentCacheTTL + time.Second)
	expired, err := store.getAgent(pgA, "racy", func(key string) (*db.Agent, error) {
		return &db.Agent{ID: 50, Key: key, MaxTurns: 3}, nil
	})
	if err != nil || expired.MaxTurns != 3 {
		t.Fatalf("expected reload after TTL expiry: %+v err=%v", expired, err)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestEngineReconcileWorkersScaling(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{
		ID:         "101",
		Status:     "running",
		notify:     make(chan struct{}, 1),
		workNotify: make(chan struct{}, 1),
	}

	// Track an in-flight resolver call to prove scale-down retires gracefully without
	// cancelling the task runtime context.
	var blockOnce sync.Once
	inFlightEntered := make(chan struct{})
	releaseInFlight := make(chan struct{})
	var blockEnabled atomic.Bool

	e.SetAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		if blockEnabled.Load() {
			blockOnce.Do(func() {
				close(inFlightEntered)
				<-releaseInFlight
			})
		}
		return nil, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Run(ctx, task)

	e.runtimeMu.Lock()
	rt := e.runtimes[task.ID]
	e.runtimeMu.Unlock()
	if rt == nil {
		t.Fatal("expected task runtime to be registered")
	}

	// Initial worker count defaults to defaultWorkers when Manager is nil.
	waitForCondition(t, 2*time.Second, "initial worker goroutines", func() bool {
		return int(rt.activeWorkers.Load()) == defaultWorkers
	})

	// Non-positive target is a no-op.
	e.ReconcileWorkers(0)
	e.ReconcileWorkers(-3)
	rt.workersMu.Lock()
	if len(rt.workers) != defaultWorkers {
		rt.workersMu.Unlock()
		t.Fatalf("non-positive target mutated workers: got %d", len(rt.workers))
	}
	rt.workersMu.Unlock()

	// Scale up from defaultWorkers (3) to 5 live worker slots.
	e.ReconcileWorkers(5)
	rt.workersMu.Lock()
	if len(rt.workers) != 5 {
		rt.workersMu.Unlock()
		t.Fatalf("after scale-up len(rt.workers) = %d, want 5", len(rt.workers))
	}
	rt.workersMu.Unlock()
	waitForCondition(t, 2*time.Second, "5 active worker goroutines", func() bool {
		return rt.activeWorkers.Load() == 5
	})

	// Hold one worker in-flight, then scale down to 1: task ctx stays alive, idle
	// retired workers exit promptly, and the in-flight worker exits after finishing.
	blockEnabled.Store(true)
	task.NotifyWork()
	select {
	case <-inFlightEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for worker to enter in-flight resolver")
	}

	e.ReconcileWorkers(1)
	if rt.ctx.Err() != nil {
		t.Fatalf("scale-down must not cancel task runtime ctx: %v", rt.ctx.Err())
	}
	rt.workersMu.Lock()
	if len(rt.workers) != 1 {
		rt.workersMu.Unlock()
		t.Fatalf("after scale-down len(rt.workers) = %d, want 1", len(rt.workers))
	}
	rt.workersMu.Unlock()

	close(releaseInFlight)
	waitForCondition(t, 2*time.Second, "scale-down to 1 active worker goroutine", func() bool {
		return rt.activeWorkers.Load() == 1
	})

	// Terminal tasks are ignored by ReconcileWorkers.
	task.updateLifecycle(func(s *taskLifecycleState) { s.Status = "done" })
	e.ReconcileWorkers(4)
	rt.workersMu.Lock()
	if len(rt.workers) != 1 {
		rt.workersMu.Unlock()
		t.Fatalf("terminal task should not scale, got %d workers", len(rt.workers))
	}
	rt.workersMu.Unlock()

	// StopTask drains every remaining goroutine cleanly.
	e.StopTask(task.ID)
	if got := rt.activeWorkers.Load(); got != 0 {
		t.Fatalf("after StopTask activeWorkers = %d, want 0", got)
	}
}
