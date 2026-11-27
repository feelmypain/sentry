package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/feelmypain/sentry/agent"
	"github.com/feelmypain/sentry/db"
	"github.com/golang-jwt/jwt/v5"
)

func withAuthPermsCtx(r *http.Request, username, role string, perms []string) *http.Request {
	ctx := context.WithValue(r.Context(), ctxUsername, username)
	ctx = context.WithValue(ctx, ctxRole, role)
	ctx = context.WithValue(ctx, ctxPerms, perms)
	return r.WithContext(ctx)
}

func TestHasPermAndRequirePerm(t *testing.T) {
	t.Parallel()
	s := &Server{}

	// Owner bypasses permission checks even with an empty perms slice.
	ownerReq := withAuthPermsCtx(httptest.NewRequest(http.MethodGet, "/api/admin/users", nil), "Sentry", "owner", nil)
	if !hasPerm(ownerReq, db.PermUsersManage) {
		t.Fatal("owner must bypass permission checks")
	}

	// Standard user with explicit permission succeeds.
	grantedReq := withAuthPermsCtx(httptest.NewRequest(http.MethodGet, "/api/logs", nil), "alice", "user", []string{db.PermLogsView})
	if !hasPerm(grantedReq, db.PermLogsView) {
		t.Fatal("expected granted permission to pass")
	}
	if hasPerm(grantedReq, db.PermUsersManage) {
		t.Fatal("expected ungranted permission to be denied")
	}

	called := false
	guarded := s.requirePerm(db.PermLogsView, func(w http.ResponseWriter, r *http.Request) {
		called = true
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	// Missing permission returns 403 with permission name.
	deniedReq := withAuthPermsCtx(httptest.NewRequest(http.MethodGet, "/api/logs", nil), "alice", "user", []string{db.PermTasksRun})
	deniedRec := httptest.NewRecorder()
	guarded(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusForbidden || called || !strings.Contains(deniedRec.Body.String(), db.PermLogsView) {
		t.Fatalf("denied response: code=%d called=%v body=%s, want 403 mentioning %s",
			deniedRec.Code, called, deniedRec.Body.String(), db.PermLogsView)
	}

	// Granted permission reaches handler.
	okRec := httptest.NewRecorder()
	guarded(okRec, grantedReq)
	if okRec.Code != http.StatusOK || !called {
		t.Fatalf("granted response: code=%d called=%v, want 200/true", okRec.Code, called)
	}

	// Owner reaches handler even without perms in context.
	called = false
	ownerRec := httptest.NewRecorder()
	guarded(ownerRec, ownerReq)
	if ownerRec.Code != http.StatusOK || !called {
		t.Fatalf("owner response: code=%d called=%v, want 200/true", ownerRec.Code, called)
	}
}

func TestAuthenticateRequestAndRequireAuthImmediateRevocation(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")
	root := t.TempDir()
	profileID := int64(42)
	s := &Server{
		m:      &Manager{dir: root, tasks: map[string]*Task{}},
		engine: NewEngine(nil),
		jwtKey: key,
		userCache: map[string]cachedUser{
			"alice": {
				user: &db.AppUser{
					Username:           "alice",
					Role:               "user",
					Enabled:            true,
					Permissions:        []string{db.PermTasksRun, db.PermLogsView},
					LLMProfileID:       &profileID,
					MaxConcurrentTasks: 2,
				},
				expires: time.Now().Add(time.Minute),
			},
			"banned": {
				user: &db.AppUser{
					Username: "banned",
					Role:     "user",
					Enabled:  false,
				},
				expires: time.Now().Add(time.Minute),
			},
		},
	}

	aliceTok, err := signJWT(key, "alice", "user")
	if err != nil {
		t.Fatal(err)
	}
	bannedTok, err := signJWT(key, "banned", "user")
	if err != nil {
		t.Fatal(err)
	}

	// Missing token -> 401.
	if _, code, _ := s.authenticateRequest(httptest.NewRequest(http.MethodGet, "/api/tasks", nil)); code != http.StatusUnauthorized {
		t.Fatalf("missing token code=%d, want 401", code)
	}

	// Invalid token -> 401.
	badReq := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	badReq.Header.Set("Authorization", "Bearer not-a-jwt")
	if _, code, _ := s.authenticateRequest(badReq); code != http.StatusUnauthorized {
		t.Fatalf("invalid token code=%d, want 401", code)
	}

	// Valid cached user hydrates context & /api/auth/me payload.
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+aliceTok)
	meRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me status=%d body=%s, want 200", meRec.Code, meRec.Body.String())
	}
	var me struct {
		Username           string   `json:"username"`
		Role               string   `json:"role"`
		Enabled            bool     `json:"enabled"`
		Permissions        []string `json:"permissions"`
		LLMProfileID       *int64   `json:"llm_profile_id"`
		MaxConcurrentTasks int      `json:"max_concurrent_tasks"`
		WorkspaceRoot      string   `json:"workspace_root"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode /api/auth/me: %v", err)
	}
	if me.Username != "alice" || me.Role != "user" || !me.Enabled ||
		me.LLMProfileID == nil || *me.LLMProfileID != 42 ||
		me.MaxConcurrentTasks != 2 || me.WorkspaceRoot != "users/alice" || len(me.Permissions) != 2 {
		t.Fatalf("unexpected /api/auth/me payload: %+v", me)
	}

	// Disabled cached user is immediately rejected with 401 by both requireAuth and /api/auth/me.
	for _, path := range []string{"/api/tasks", "/api/auth/me"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bannedTok)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "account is disabled") {
			t.Fatalf("disabled user on %s: code=%d body=%s, want 401 account is disabled",
				path, rec.Code, rec.Body.String())
		}
	}

	// Invalidate cache clears the disabled entry cleanly.
	s.invalidateUserCache("banned")
	if u, found, err := s.lookupUserLive("banned"); err != nil || found || u != nil {
		t.Fatalf("expected invalidated user absent from cache: u=%+v found=%v err=%v", u, found, err)
	}
}

func TestUserWorkDirAndRelPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := &Server{
		m: &Manager{dir: root},
		userCache: map[string]cachedUser{
			"Admin2": {
				user:    &db.AppUser{Username: "Admin2", Role: "owner", Enabled: true},
				expires: time.Now().Add(time.Minute),
			},
			"Alice": {
				user:    &db.AppUser{Username: "Alice", Role: "user", Enabled: true},
				expires: time.Now().Add(time.Minute),
			},
		},
	}

	// Owners and empty legacy owner map to root and "/".
	if got := s.userWorkDirForRole("Sentry", "owner"); got != filepath.Clean(root) {
		t.Fatalf("owner dir=%q, want %q", got, filepath.Clean(root))
	}
	if got := s.userWorkDir("Admin2"); got != filepath.Clean(root) {
		t.Fatalf("cached owner Admin2 dir=%q, want %q", got, filepath.Clean(root))
	}
	if got := s.userWorkDir(""); got != filepath.Clean(root) {
		t.Fatalf("empty owner dir=%q, want %q", got, filepath.Clean(root))
	}
	if got := s.userWorkRelPath("Sentry", "owner"); got != "/" {
		t.Fatalf("owner rel path=%q, want /", got)
	}

	// Standard users map to data/users/<lower> and "users/<lower>".
	wantAlice := filepath.Join(filepath.Clean(root), "users", "alice")
	if got := s.userWorkDir("Alice"); got != wantAlice {
		t.Fatalf("Alice dir=%q, want %q", got, wantAlice)
	}
	if fi, err := os.Stat(wantAlice); err != nil || !fi.IsDir() {
		t.Fatalf("expected isolated user dir %q to be created: err=%v", wantAlice, err)
	}
	if got := s.userWorkRelPath("Alice", "user"); got != "users/alice" {
		t.Fatalf("Alice rel path=%q, want users/alice", got)
	}

	// Invalid / traversal usernames fail closed.
	for _, bad := range []string{"", "..", "../etc", "a/b", "bad user"} {
		if got := s.userWorkDirForRole(bad, "user"); got != "" {
			t.Fatalf("userWorkDirForRole(%q, user) = %q, want empty (fail closed)", bad, got)
		}
		if got := s.userWorkRelPath(bad, "user"); got != "" {
			t.Fatalf("userWorkRelPath(%q, user) = %q, want empty", bad, got)
		}
	}
	if got := s.userWorkDir("../escape"); got != "" {
		t.Fatalf("userWorkDir(../escape) = %q, want empty", got)
	}
}

func TestWsDirStatsAndListEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "huge.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "zeta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "Alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Alpha", "nested.txt"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("ab"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink to outside file must NOT be counted or listed.
	if err := os.Symlink(filepath.Join(outside, "huge.bin"), filepath.Join(dir, "escape.bin")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	files, bytes := wsDirStats(dir)
	if files != 3 || bytes != int64(len("hello")+len("1234567890")+len("ab")) {
		t.Fatalf("wsDirStats = (%d, %d), want (3, 17)", files, bytes)
	}

	entries := wsListEntries(dir, 100)
	if len(entries) != 4 {
		t.Fatalf("wsListEntries len=%d (%+v), want 4 (dirs first, symlink skipped)", len(entries), entries)
	}
	wantNames := []string{"Alpha", "zeta", "a.txt", "b.txt"}
	wantDirs := []bool{true, true, false, false}
	for i := range wantNames {
		if entries[i].Name != wantNames[i] || entries[i].Dir != wantDirs[i] {
			t.Fatalf("entry[%d]=%+v, want name=%q dir=%v", i, entries[i], wantNames[i], wantDirs[i])
		}
	}

	// Non-existent dir returns safe zero stats and empty non-nil slice.
	f0, b0 := wsDirStats(filepath.Join(dir, "missing"))
	if f0 != 0 || b0 != 0 {
		t.Fatalf("missing dir stats=(%d,%d), want (0,0)", f0, b0)
	}
	if empty := wsListEntries(filepath.Join(dir, "missing"), 10); empty == nil || len(empty) != 0 {
		t.Fatalf("missing dir entries=%#v, want non-nil empty slice", empty)
	}
}

func TestTaskNotifyWorkCoalescingAndRequeueTriggers(t *testing.T) {
	t.Parallel()
	// Nil-safe on zero-value Task.
	var nilTask *Task
	nilTask.NotifyWork()
	(&Task{}).NotifyWork()

	task := &Task{
		ID:         "1",
		notify:     make(chan struct{}, 1),
		workNotify: make(chan struct{}, 1),
	}

	// Multiple rapid NotifyWork calls coalesce into one buffered signal without blocking.
	for i := 0; i < 10; i++ {
		task.NotifyWork()
	}
	select {
	case <-task.workNotify:
	default:
		t.Fatal("expected coalesced signal on workNotify")
	}
	select {
	case <-task.workNotify:
		t.Fatal("workNotify should have coalesced to a single signal")
	default:
	}

	// requeueTriggers prepends old triggers ahead of newly arrived ones and caps at maxPendingTriggers.
	task.NotifyDone(10)
	task.NotifyFinding(11, "sqli")
	drained := task.drainTriggers()
	if len(drained) != 2 {
		t.Fatalf("drained len=%d, want 2", len(drained))
	}
	task.NotifyDone(12)
	task.requeueTriggers(drained)
	all := task.drainTriggers()
	if len(all) != 3 || all[0].IntentID != 10 || all[1].IntentID != 11 || all[2].IntentID != 12 {
		t.Fatalf("requeued order=%+v, want [10, 11, 12]", all)
	}

	// Cap enforcement.
	many := make([]agent.TriggerEvent, maxPendingTriggers+10)
	for i := range many {
		many[i] = agent.TriggerEvent{Kind: "done", IntentID: int64(i + 1)}
	}
	task.requeueTriggers(many)
	capped := task.drainTriggers()
	if len(capped) != maxPendingTriggers {
		t.Fatalf("capped len=%d, want %d", len(capped), maxPendingTriggers)
	}
	if capped[len(capped)-1].IntentID != int64(maxPendingTriggers+10) {
		t.Fatalf("expected newest triggers retained, last=%+v", capped[len(capped)-1])
	}
}

func TestWorkerLoopSkipsAgentResolverWhenPausedOrTerminal(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		paused bool
		status string
	}{
		{name: "paused task", paused: true, status: "running"},
		{name: "terminal done task", paused: false, status: "done"},
		{name: "terminal timeout task", paused: false, status: "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			task := &Task{
				ID:         "77",
				Status:     tc.status,
				notify:     make(chan struct{}, 1),
				workNotify: make(chan struct{}, 1),
			}
			m := &Manager{tasks: map[string]*Task{task.ID: task}}
			e := NewEngine(m)
			if tc.paused {
				e.Pause(task.ID, agent.AbortPausedByUser)
			}
			var resolveCalls atomic.Int64
			e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
				resolveCalls.Add(1)
				return nil, nil
			})

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				e.workerLoop(ctx, task, "work#1", make(chan struct{}))
			}()

			// Wake worker multiple times while paused/terminal.
			for i := 0; i < 5; i++ {
				task.NotifyWork()
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("workerLoop did not exit on context cancel")
			}
			if got := resolveCalls.Load(); got != 0 {
				t.Fatalf("snapshotFor/resolver called %d times while %s, want 0", got, tc.name)
			}
		})
	}
}

func TestCheckUserTaskQuotaAndDefaultProfileLookup(t *testing.T) {
	t.Parallel()
	pid := int64(9)
	m := &Manager{
		tasks: map[string]*Task{
			"1": {ID: "1", Owner: "alice", Status: "running"},
			"2": {ID: "2", Owner: "alice", Status: "running", Paused: true},
			"3": {ID: "3", Owner: "alice", Status: "done"},
			"4": {ID: "4", Owner: "bob", Status: "running"},
		},
	}
	s := &Server{
		m:      m,
		engine: NewEngine(m),
		userCache: map[string]cachedUser{
			"alice": {
				user: &db.AppUser{
					Username:           "alice",
					Role:               "user",
					Enabled:            true,
					LLMProfileID:       &pid,
					MaxConcurrentTasks: 1,
				},
				expires: time.Now().Add(time.Minute),
			},
		},
	}

	if got := s.userDefaultProfileID("alice"); got == nil || *got != 9 {
		t.Fatalf("userDefaultProfileID(alice)=%v, want 9", got)
	}
	if got := s.userDefaultProfileID("unknown"); got != nil {
		t.Fatalf("userDefaultProfileID(unknown)=%v, want nil", got)
	}

	// Alice already has 1 active running task (#1), so creating a new one exceeds quota=1.
	err := s.checkUserTaskQuota("alice", "")
	var quotaErr *userTaskQuotaError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("expected userTaskQuotaError, got %v", err)
	}

	// Excluding task #1 (e.g. resuming #1 itself) is within quota.
	if err := s.checkUserTaskQuota("alice", "1"); err != nil {
		t.Fatalf("excluding active task should pass quota, got %v", err)
	}
}

func TestEngineOnStopTaskCallbackReceivesExpID(t *testing.T) {
	t.Parallel()
	e := NewEngine(nil)
	e.taskExpIDs.Store("55", int64(909))

	var gotTaskID string
	var gotExpID int64
	e.SetOnStopTask(func(taskID string, expID int64) {
		gotTaskID = taskID
		gotExpID = expID
	})
	e.StopTask("55")
	if gotTaskID != "55" || gotExpID != 909 {
		t.Fatalf("onStopTask got (%q, %d), want (\"55\", 909)", gotTaskID, gotExpID)
	}
}

func TestTaskLLMRuntimeUsesCachedStateAndUserDefaultProfile(t *testing.T) {
	t.Parallel()
	userProfID := int64(77)
	userProv := &scriptedLLMProvider{}
	globalProv := &scriptedLLMProvider{}
	task := &Task{ID: "15", Owner: "alice"}
	m := &Manager{tasks: map[string]*Task{task.ID: task}}
	s := &Server{
		m:       m,
		llmOn:   true,
		llmProv: globalProv,
		llmCfg:  agent.Config{Model: "global-model", ContextWindowK: 100},
		provByProfile: map[int64]*provEntry{
			userProfID: {
				prov: userProv,
				cfg:  agent.Config{Model: "alice-model", ContextWindowK: 64},
			},
		},
		userCache: map[string]cachedUser{
			"alice": {
				user: &db.AppUser{
					Username:     "alice",
					Role:         "user",
					Enabled:      true,
					LLMProfileID: &userProfID,
				},
				expires: time.Now().Add(time.Minute),
			},
		},
	}

	rt := &taskLLMRuntime{s: s, taskID: task.ID, agentKey: "worker"}
	sel, err := rt.current()
	if err != nil {
		t.Fatalf("current() unexpected err: %v", err)
	}
	if sel.provider != userProv || sel.profileID != 0 {
		t.Fatalf("expected user default provider (profileID=0), got prov=%v profileID=%d", sel.provider, sel.profileID)
	}
	cfg, ok := rt.activeCfg()
	if !ok || cfg.Model != "alice-model" {
		t.Fatalf("activeCfg()=(%q, %v), want (alice-model, true)", cfg.Model, ok)
	}
	if !s.taskRuntimeAvailable(task, "worker") {
		t.Fatal("taskRuntimeAvailable should be true with user default profile")
	}

	// Clearing global provider still leaves alice's task runnable via her user profile.
	s.llmOn = false
	s.llmProv = nil
	if !s.taskRuntimeAvailable(task, "worker") {
		t.Fatal("taskRuntimeAvailable should still be true via user default profile when global is off")
	}
}

func TestStageTaskFilesForOwnerCleansIsolatedWorkspace(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	isoFile := filepath.Join(dataDir, "users", "alice", "tasks", "88", "proof.txt")
	if err := os.MkdirAll(filepath.Dir(isoFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(isoFile, []byte("poc"), 0o644); err != nil {
		t.Fatal(err)
	}

	stage, err := stageTaskFilesForOwner(dataDir, "88", 123, "Alice")
	if err != nil {
		t.Fatalf("stageTaskFilesForOwner: %v", err)
	}
	if !stage.deleted {
		t.Fatal("expected isolated task workspace to be staged")
	}
	if _, err := os.Lstat(isoFile); !os.IsNotExist(err) {
		t.Fatalf("expected isolated task file staged away, err=%v", err)
	}
	if err := stage.rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(isoFile); err != nil {
		t.Fatalf("expected isolated task file restored after rollback: %v", err)
	}
}

func TestAuthenticateRequestTokenVersionRevocation(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")

	// Legacy token without "tv" claim parses with tv=0.
	legacyTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":      "alice",
		"username": "alice",
		"role":     "user",
		"iat":      time.Now().Unix(),
		"exp":      time.Now().Add(time.Hour).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	if u, r, tv, ok := claimsWithVersionFromToken(legacyTok, key); !ok || u != "alice" || r != "user" || tv != 0 {
		t.Fatalf("legacy claims=(%q,%q,%d,%v), want (alice,user,0,true)", u, r, tv, ok)
	}

	// Malformed "tv" claims must be rejected.
	for _, badTV := range []any{"1", -1, 1.5} {
		badTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":      "alice",
			"username": "alice",
			"role":     "user",
			"tv":       badTV,
			"iat":      time.Now().Unix(),
			"exp":      time.Now().Add(time.Hour).Unix(),
		}).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, ok := claimsWithVersionFromToken(badTok, key); ok {
			t.Fatalf("expected malformed tv=%v to fail token parsing", badTV)
		}
	}

	v1Tok, err := signJWTWithVersion(key, "alice", "user", 1)
	if err != nil {
		t.Fatal(err)
	}
	v2Tok, err := signJWTWithVersion(key, "alice", "user", 2)
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{
		m:      &Manager{dir: t.TempDir(), tasks: map[string]*Task{}},
		engine: NewEngine(nil),
		jwtKey: key,
		userCache: map[string]cachedUser{
			"alice": {
				user: &db.AppUser{
					Username:     "alice",
					Role:         "user",
					Enabled:      true,
					TokenVersion: 1,
				},
				expires: time.Now().Add(time.Minute),
			},
		},
	}

	check := func(tok string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		_, code, msg := s.authenticateRequest(req)
		return code, msg
	}

	// At TokenVersion=1: legacy tv=0 and matching tv=1 succeed; mismatched tv=2 fails with 401.
	if code, msg := check(legacyTok); code != 0 {
		t.Fatalf("v1 with legacy token: code=%d msg=%q, want allowed", code, msg)
	}
	if code, msg := check(v1Tok); code != 0 {
		t.Fatalf("v1 with tv=1 token: code=%d msg=%q, want allowed", code, msg)
	}
	if code, msg := check(v2Tok); code != http.StatusUnauthorized || !strings.Contains(msg, "session revoked") {
		t.Fatalf("v1 with tv=2 token: code=%d msg=%q, want 401 session revoked", code, msg)
	}

	// Bump alice to TokenVersion=2: legacy tv=0 and old tv=1 are revoked; tv=2 succeeds.
	s.userCacheMu.Lock()
	s.userCache["alice"] = cachedUser{
		user: &db.AppUser{
			Username:     "alice",
			Role:         "user",
			Enabled:      true,
			TokenVersion: 2,
		},
		expires: time.Now().Add(time.Minute),
	}
	s.userCacheMu.Unlock()

	if code, msg := check(legacyTok); code != http.StatusUnauthorized || !strings.Contains(msg, "session revoked") {
		t.Fatalf("v2 with legacy token: code=%d msg=%q, want 401 session revoked", code, msg)
	}
	if code, msg := check(v1Tok); code != http.StatusUnauthorized || !strings.Contains(msg, "session revoked") {
		t.Fatalf("v2 with tv=1 token: code=%d msg=%q, want 401 session revoked", code, msg)
	}
	if code, msg := check(v2Tok); code != 0 {
		t.Fatalf("v2 with tv=2 token: code=%d msg=%q, want allowed", code, msg)
	}
}

func TestWsResolveInBaseAndAdminWorkspaceHelpers(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("outside-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Empty base fails closed.
	if _, ok := wsResolveInBase("", "a.txt"); ok {
		t.Fatal("wsResolveInBase must fail closed on empty base")
	}
	if got := wsRelInBase("", filepath.Join(base, "a.txt")); got != "" {
		t.Fatalf("wsRelInBase empty base=%q, want empty", got)
	}

	// Populate user workspace tree.
	subDir := filepath.Join(base, "sub")
	innerDir := filepath.Join(subDir, "Inner")
	if err := os.MkdirAll(innerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "notes.txt"), []byte("hello admin"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "bin.dat"), []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "huge.txt"), make([]byte, maxWorkspaceRead+1), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlinks escaping workspace (file, dir, dangling).
	if err := os.Symlink(secretFile, filepath.Join(subDir, "escape.txt")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "escape_dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing.txt"), filepath.Join(base, "dangling.txt")); err != nil {
		t.Fatal(err)
	}

	// Traversal stays confined inside base.
	trav, ok := wsResolveInBase(base, "../../etc/passwd")
	if !ok || !isWithinDir(trav, base) {
		t.Fatalf("wsResolveInBase traversal=(%q,%v), must remain within %q", trav, ok, base)
	}
	if _, ok := wsResolveInBase(base, "sub/escape.txt"); ok {
		t.Fatal("wsResolveInBase allowed escaping file symlink")
	}
	if _, ok := wsResolveInBase(base, "escape_dir/child.txt"); ok {
		t.Fatal("wsResolveInBase allowed child under escaping directory symlink")
	}
	if _, ok := wsResolveInBase(base, "dangling.txt"); ok {
		t.Fatal("wsResolveInBase allowed dangling symlink")
	}
	validAbs, ok := wsResolveInBase(base, "sub/notes.txt")
	if !ok || wsRelInBase(base, validAbs) != "sub/notes.txt" {
		t.Fatalf("valid resolution=(%q,%v) rel=%q", validAbs, ok, wsRelInBase(base, validAbs))
	}

	// Owner-only workspace inspection guard: delegated non-owner cannot inspect owner workspace.
	nonOwnerAdmin := withAuthPermsCtx(httptest.NewRequest(http.MethodGet, "/", nil), "mod", "user", []string{db.PermUsersManage})
	ownerCaller := withAuthPermsCtx(httptest.NewRequest(http.MethodGet, "/", nil), "Sentry", "owner", nil)
	ownerTarget := &db.AppUser{Username: "Sentry", Role: "owner", Enabled: true}
	userTarget := &db.AppUser{Username: "alice", Role: "user", Enabled: true}
	denyRec := httptest.NewRecorder()
	if authorizeAdminWorkspaceTarget(denyRec, nonOwnerAdmin, ownerTarget) || denyRec.Code != http.StatusForbidden {
		t.Fatalf("non-owner inspecting owner target: code=%d, want 403", denyRec.Code)
	}
	if !authorizeAdminWorkspaceTarget(httptest.NewRecorder(), ownerCaller, ownerTarget) {
		t.Fatal("owner inspecting owner target should be allowed")
	}
	if !authorizeAdminWorkspaceTarget(httptest.NewRecorder(), nonOwnerAdmin, userTarget) {
		t.Fatal("delegated admin inspecting standard user target should be allowed")
	}

	// serveAdminWorkspaceList: non-existent root returns empty entries; subfolder sorts dirs-first and skips symlinks.
	missingBase := filepath.Join(t.TempDir(), "not-created-yet")
	rec := httptest.NewRecorder()
	serveAdminWorkspaceList(rec, missingBase, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("missing root list status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Path    string    `json:"path"`
		Entries []wsEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || listResp.Path != "" || len(listResp.Entries) != 0 {
		t.Fatalf("missing root list payload=%+v err=%v", listResp, err)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceList(rec, base, "sub")
	if rec.Code != http.StatusOK {
		t.Fatalf("sub list status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Path != "sub" || len(listResp.Entries) != 4 {
		t.Fatalf("sub list got path=%q entries=%+v, want path=sub and 4 non-symlink entries", listResp.Path, listResp.Entries)
	}
	if !listResp.Entries[0].Dir || listResp.Entries[0].Name != "Inner" || listResp.Entries[0].Path != "sub/Inner" {
		t.Fatalf("expected dirs-first entry sub/Inner, got %+v", listResp.Entries[0])
	}
	for _, e := range listResp.Entries {
		if e.Name == "escape.txt" {
			t.Fatal("symlink entry escape.txt should have been skipped")
		}
	}

	// serveAdminWorkspaceRead: text, binary, too_large, directory (400), escaping symlink (400).
	rec = httptest.NewRecorder()
	serveAdminWorkspaceRead(rec, base, "sub/notes.txt")
	if rec.Code != http.StatusOK {
		t.Fatalf("read text status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var readResp struct {
		Path     string `json:"path"`
		Size     int64  `json:"size"`
		Content  string `json:"content"`
		Binary   bool   `json:"binary"`
		TooLarge bool   `json:"too_large"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &readResp); err != nil {
		t.Fatal(err)
	}
	if readResp.Path != "sub/notes.txt" || readResp.Content != "hello admin" || readResp.Binary || readResp.TooLarge {
		t.Fatalf("unexpected text read payload: %+v", readResp)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceRead(rec, base, "sub/bin.dat")
	readResp = struct {
		Path     string `json:"path"`
		Size     int64  `json:"size"`
		Content  string `json:"content"`
		Binary   bool   `json:"binary"`
		TooLarge bool   `json:"too_large"`
	}{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &readResp) != nil || !readResp.Binary || readResp.Content != "" {
		t.Fatalf("binary read code=%d payload=%+v, want 200 binary=true empty content", rec.Code, readResp)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceRead(rec, base, "sub/huge.txt")
	readResp = struct {
		Path     string `json:"path"`
		Size     int64  `json:"size"`
		Content  string `json:"content"`
		Binary   bool   `json:"binary"`
		TooLarge bool   `json:"too_large"`
	}{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &readResp) != nil || !readResp.TooLarge || readResp.Content != "" {
		t.Fatalf("too_large read code=%d payload=%+v, want 200 too_large=true empty content", rec.Code, readResp)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceRead(rec, base, "sub")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("read directory status=%d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceRead(rec, base, "sub/escape.txt")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("read escaping symlink status=%d, want 400", rec.Code)
	}

	// serveAdminWorkspaceDownload: regular file, directory (400), escaping symlink (400).
	dlReq := httptest.NewRequest(http.MethodGet, "/api/admin/users/alice/workspace/download?path=sub/notes.txt", nil)
	rec = httptest.NewRecorder()
	serveAdminWorkspaceDownload(rec, dlReq, base, "sub/notes.txt")
	if rec.Code != http.StatusOK || rec.Body.String() != "hello admin" {
		t.Fatalf("download file status=%d body=%q, want 200 hello admin", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `attachment; filename="notes.txt"`) {
		t.Fatalf("Content-Disposition=%q, want attachment filename=notes.txt", cd)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceDownload(rec, dlReq, base, "sub")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("download directory status=%d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	serveAdminWorkspaceDownload(rec, dlReq, base, "sub/escape.txt")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("download escaping symlink status=%d, want 400", rec.Code)
	}
}
