package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/golang-jwt/jwt/v5"
)

func withAuthCtx(r *http.Request, username, role string) *http.Request {
	ctx := context.WithValue(r.Context(), ctxUsername, username)
	ctx = context.WithValue(ctx, ctxRole, role)
	return r.WithContext(ctx)
}

func TestClaimsFromTokenMissingRoleDefaultsToUser(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	// Token with no role claim must default to least-privilege "user", never "owner".
	noRoleTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":      "alice",
		"username": "alice",
		"iat":      time.Now().Unix(),
		"exp":      time.Now().Add(time.Hour).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	user, role, ok := claimsFromToken(noRoleTok, key)
	if !ok || user != "alice" || role != "user" {
		t.Fatalf("missing role claim: got user=%q role=%q ok=%v, want alice/user/true", user, role, ok)
	}

	// Token with empty role claim must also default to "user".
	emptyRoleTok, err := signJWT(key, "bob", "")
	if err != nil {
		t.Fatal(err)
	}
	user, role, ok = claimsFromToken(emptyRoleTok, key)
	if !ok || user != "bob" || role != "user" {
		t.Fatalf("empty role claim: got user=%q role=%q ok=%v, want bob/user/true", user, role, ok)
	}

	// Explicit owner role stays owner.
	ownerTok, err := signJWT(key, "Sentry", "owner")
	if err != nil {
		t.Fatal(err)
	}
	user, role, ok = claimsFromToken(ownerTok, key)
	if !ok || user != "Sentry" || role != "owner" {
		t.Fatalf("owner claim: got user=%q role=%q ok=%v, want Sentry/owner/true", user, role, ok)
	}
}

func TestValidUsername(t *testing.T) {
	valid := []string{"ab", "alice", "Bob_123", "user-01", "9lives", strings.Repeat("a", 32)}
	for _, u := range valid {
		if !validUsername(u) {
			t.Errorf("validUsername(%q) = false, want true", u)
		}
	}
	invalid := []string{
		"",
		"a",
		".",
		"..",
		"../etc",
		"a/b",
		`a\b`,
		"alice bob",
		"alice\tbob",
		"-alice",
		"_alice",
		"alice.bob",
		strings.Repeat("a", 33),
	}
	for _, u := range invalid {
		if validUsername(u) {
			t.Errorf("validUsername(%q) = true, want false", u)
		}
	}
}

func TestWorkspaceIsolationSymlinkEscapeAndRootDelete(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{m: &Manager{dir: root}}

	// Empty or traversal usernames for non-owners must fail closed (never fall back to root).
	for _, badUser := range []string{"", "..", ".", "../other", "a/b", "bad user"} {
		req := withAuthCtx(httptest.NewRequest(http.MethodGet, "/api/workspace/list", nil), badUser, "user")
		if got := s.wsBase(req); got != "" {
			t.Fatalf("wsBase(%q) = %q, want empty (fail closed)", badUser, got)
		}
		if _, ok := s.wsResolve(req, "file.txt"); ok {
			t.Fatalf("wsResolve succeeded for invalid username %q", badUser)
		}
	}

	aliceReq := withAuthCtx(httptest.NewRequest(http.MethodGet, "/api/workspace/list", nil), "Alice", "user")
	aliceBase := s.wsBase(aliceReq)
	wantBase := filepath.Join(root, "users", "alice")
	if aliceBase != wantBase {
		t.Fatalf("wsBase(Alice) = %q, want %q", aliceBase, wantBase)
	}

	// Traversal via ".." stays confined inside alice's base directory.
	resolved, ok := s.wsResolve(aliceReq, "../../etc/passwd")
	if !ok || !isWithinDir(resolved, aliceBase) {
		t.Fatalf("wsResolve traversal returned (%q, %v), must remain within %q", resolved, ok, aliceBase)
	}

	// Symlink to outside file must be rejected.
	fileLink := filepath.Join(aliceBase, "escape.txt")
	if err := os.Symlink(secretFile, fileLink); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.wsResolve(aliceReq, "escape.txt"); ok {
		t.Fatal("wsResolve allowed direct symlink escaping user workspace")
	}

	// Symlink to outside directory must reject children (even non-existent ones).
	dirLink := filepath.Join(aliceBase, "escape_dir")
	if err := os.Symlink(outside, dirLink); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.wsResolve(aliceReq, "escape_dir/newfile.txt"); ok {
		t.Fatal("wsResolve allowed child path under escaping directory symlink")
	}

	// Dangling symlink pointing outside must be rejected.
	dangling := filepath.Join(aliceBase, "dangling.txt")
	if err := os.Symlink(filepath.Join(outside, "nonexistent.txt"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.wsResolve(aliceReq, "dangling.txt"); ok {
		t.Fatal("wsResolve allowed dangling symlink pointing outside workspace")
	}

	// In-workspace regular file and internal symlink remain allowed.
	goodFile := filepath.Join(aliceBase, "notes.txt")
	if err := os.WriteFile(goodFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.wsResolve(aliceReq, "notes.txt"); !ok {
		t.Fatal("wsResolve rejected valid file inside user workspace")
	}

	// Non-owner must NOT be able to delete their own workspace root (path="" or "/").
	for _, path := range []string{"", "/", "."} {
		delReq := withAuthCtx(httptest.NewRequest(http.MethodDelete, "/api/workspace/delete?path="+path, nil), "Alice", "user")
		rec := httptest.NewRecorder()
		s.wsDelete(rec, delReq)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("wsDelete(path=%q) status=%d body=%s, want 400", path, rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(aliceBase); err != nil {
			t.Fatalf("alice workspace root was deleted: %v", err)
		}
	}

	// Non-owner must NOT be able to write/mkdir over workspace root itself.
	wReq := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/workspace/write", strings.NewReader(`{"path":"","content":"x"}`)), "Alice", "user")
	wRec := httptest.NewRecorder()
	s.wsWrite(wRec, wReq)
	if wRec.Code != http.StatusBadRequest {
		t.Fatalf("wsWrite root status=%d, want 400", wRec.Code)
	}
	mReq := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/workspace/mkdir", strings.NewReader(`{"path":""}`)), "Alice", "user")
	mRec := httptest.NewRecorder()
	s.wsMkdir(mRec, mReq)
	if mRec.Code != http.StatusBadRequest {
		t.Fatalf("wsMkdir root status=%d, want 400", mRec.Code)
	}
}

func TestOwnerOnlyMiddleware(t *testing.T) {
	called := false
	guarded := ownerOnly(func(w http.ResponseWriter, r *http.Request) {
		called = true
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	// Non-owner gets 403.
	userReq := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/settings", nil), "alice", "user")
	userRec := httptest.NewRecorder()
	guarded(userRec, userReq)
	if userRec.Code != http.StatusForbidden || called {
		t.Fatalf("non-owner: status=%d called=%v body=%s, want 403/false", userRec.Code, called, userRec.Body.String())
	}

	// Unauthenticated (no role in context) gets 403.
	anonReq := httptest.NewRequest(http.MethodPost, "/api/settings", nil)
	anonRec := httptest.NewRecorder()
	guarded(anonRec, anonReq)
	if anonRec.Code != http.StatusForbidden || called {
		t.Fatalf("unauth: status=%d called=%v, want 403/false", anonRec.Code, called)
	}

	// Owner gets 200.
	ownerReq := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/settings", nil), "Sentry", "owner")
	ownerRec := httptest.NewRecorder()
	guarded(ownerRec, ownerReq)
	if ownerRec.Code != http.StatusOK || !called {
		t.Fatalf("owner: status=%d called=%v, want 200/true", ownerRec.Code, called)
	}
}

func TestCORSAllowsPatchAndAuthorization(t *testing.T) {
	h := cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/api/tasks/1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status=%d, want 204", rec.Code)
	}
	methods := rec.Header().Get("Access-Control-Allow-Methods")
	if !strings.Contains(methods, "PATCH") {
		t.Fatalf("Access-Control-Allow-Methods=%q missing PATCH", methods)
	}
	headers := rec.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(headers, "Authorization") {
		t.Fatalf("Access-Control-Allow-Headers=%q missing Authorization", headers)
	}
}

func TestFallbackChatCaseInsensitivePrefixes(t *testing.T) {
	s := &Server{}
	task := &Task{ID: "1"}

	for _, tc := range []struct {
		in   string
		want string
	}{
		{"Intent Check /admin SSRF", "Injected a high-priority intent: Check /admin SSRF"},
		{"INTENT   Scan GraphQL", "Injected a high-priority intent: Scan GraphQL"},
		{"意图 测试登录接口", "Injected a high-priority intent: 测试登录接口"},
		{"HINT Focus on JWT kid", "Hint recorded; the planner will read it next time: Focus on JWT kid"},
		{"Hint   Try OAuth callback", "Hint recorded; the planner will read it next time: Try OAuth callback"},
		{"提示 关注上传接口", "Hint recorded; the planner will read it next time: 关注上传接口"},
	} {
		got := s.fallbackChat(task, tc.in)
		if got != tc.want {
			t.Errorf("fallbackChat(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAuthorizeTaskAndSideSessionKeyIsolation(t *testing.T) {
	m := &Manager{
		tasks: map[string]*Task{
			"10": {ID: "10", Owner: "alice"},
			"20": {ID: "20", Owner: "bob"},
			"30": {ID: "30", Owner: ""}, // unowned legacy task
		},
		active: "20",
	}
	s := &Server{m: m}

	aliceReq := withAuthCtx(httptest.NewRequest(http.MethodGet, "/api/tasks/10", nil), "alice", "user")
	ownerReq := withAuthCtx(httptest.NewRequest(http.MethodGet, "/api/tasks/20", nil), "Sentry", "owner")

	// Alice owns 10, cannot access 20 (bob) or 30 (unowned).
	if !s.authorizeTask(aliceReq, m.tasks["10"]) {
		t.Fatal("alice should access own task 10")
	}
	if s.authorizeTask(aliceReq, m.tasks["20"]) {
		t.Fatal("alice must not access bob's task 20")
	}
	if s.authorizeTask(aliceReq, m.tasks["30"]) {
		t.Fatal("alice must not access unowned task 30")
	}
	if !s.authorizeTask(ownerReq, m.tasks["20"]) || !s.authorizeTask(ownerReq, m.tasks["30"]) {
		t.Fatal("owner should access all tasks")
	}

	// resolveAuthorizedTask must NOT leak bob's active task when alice requests ref=""/"active".
	rec := httptest.NewRecorder()
	if got, ok := s.resolveAuthorizedTask(rec, aliceReq, ""); ok || got != nil || rec.Code != http.StatusNotFound {
		t.Fatalf("alice active task: got=%v ok=%v code=%d, want nil/false/404", got, ok, rec.Code)
	}

	// taskOwnerAllows must NOT match /api/task-archives/{id} (archive id != task id).
	archiveReq := withAuthCtx(httptest.NewRequest(http.MethodGet, "/api/task-archives/20", nil), "alice", "user")
	if !s.taskOwnerAllows(archiveReq) {
		t.Fatal("taskOwnerAllows should not treat /api/task-archives/{id} as a task id")
	}

	// authorizeFinding blocks non-owners on unowned/other-user findings.
	tid10, tid20 := int64(10), int64(20)
	if !s.authorizeFinding(aliceReq, &db.DBFinding{TaskID: &tid10}) {
		t.Fatal("alice should access finding of own task 10")
	}
	if s.authorizeFinding(aliceReq, &db.DBFinding{TaskID: &tid20}) {
		t.Fatal("alice must not access finding of bob's task 20")
	}
	if s.authorizeFinding(aliceReq, &db.DBFinding{TaskID: nil}) {
		t.Fatal("alice must not access orphaned finding without task_id")
	}

	// authorizeSideSessionKey checks task parent keys accurately.
	if !s.authorizeSideSessionKey(aliceReq, "task-10-exp-5-main") {
		t.Fatal("alice should access own task side session")
	}
	if s.authorizeSideSessionKey(aliceReq, "task-20-exp-6-worker-i99") {
		t.Fatal("alice must not access bob's worker side session")
	}
	if !s.authorizeSideSessionKey(ownerReq, "task-20-exp-6-worker-i99") {
		t.Fatal("owner should access any side session")
	}
}

func TestDecodeRespectsLimitAndMaxBytesError(t *testing.T) {
	// Smaller http.MaxBytesReader must still surface *http.MaxBytesError.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"v":"`+strings.Repeat("a", 64)+`"}`))
	req.Body = http.MaxBytesReader(rec, req.Body, 16)
	var out struct {
		V string `json:"v"`
	}
	err := decode(req, &out)
	if err == nil {
		t.Fatal("expected error for body exceeding MaxBytesReader")
	}
	if _, ok := err.(*http.MaxBytesError); !ok && !strings.Contains(err.Error(), "request body too large") {
		t.Fatalf("expected MaxBytesError, got %T: %v", err, err)
	}
}

func TestHandlerOwnerOnlyRoutesRejectNonOwner(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	m := &Manager{dir: t.TempDir(), tasks: map[string]*Task{}}
	s := &Server{
		m:      m,
		engine: NewEngine(m),
		ctx:    context.Background(),
		jwtKey: key,
	}
	h := s.Handler()
	userTok, err := signJWT(key, "alice", "user")
	if err != nil {
		t.Fatal(err)
	}

	// Routes restricted to owner or admin permissions not granted to default users.
	adminRoutes := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/admin/users"},
		{http.MethodGet, "/api/update/check"},
		{http.MethodPost, "/api/update/apply"},
		{http.MethodPut, "/api/settings"},
		{http.MethodPost, "/api/settings/web-search/test"},
		{http.MethodPost, "/api/settings/python/detect"},
		{http.MethodPost, "/api/llm"},
		{http.MethodPost, "/api/llm/test"},
		{http.MethodPost, "/api/llm/profiles"},
		{http.MethodDelete, "/api/llm/profiles/1"},
		{http.MethodPost, "/api/agents"},
		{http.MethodPut, "/api/tools/bash"},
		{http.MethodPost, "/api/tools/custom"},
		{http.MethodPost, "/api/mcp"},
		{http.MethodPost, "/api/skills"},
		{http.MethodPost, "/api/visibility/toggle"},
		{http.MethodPost, "/api/intercept/rules"},
		{http.MethodPost, "/api/asset-intercept/rules"},
		{http.MethodPost, "/api/notify/channels"},
		{http.MethodGet, "/api/traffic"},
		{http.MethodDelete, "/api/traffic/all"},
		{http.MethodGet, "/api/logs"},
		{http.MethodPost, "/api/gc"},
		{http.MethodPost, "/api/task-categories"},
		{http.MethodPost, "/api/task-templates"},
	}
	for _, rt := range adminRoutes {
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+userTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as default non-owner: status=%d body=%s, want 403", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}

	// Asset-management routes are gated by assets:manage: a non-owner without that
	// permission must also receive 403.
	s.userCache = map[string]cachedUser{
		"observer": {
			user: &db.AppUser{
				Username:    "observer",
				Role:        "user",
				Enabled:     true,
				Permissions: []string{db.PermTrafficView},
			},
			expires: time.Now().Add(time.Minute),
		},
	}
	obsTok, err := signJWT(key, "observer", "user")
	if err != nil {
		t.Fatal(err)
	}
	assetRoutes := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/sync/scopesentry/status"},
		{http.MethodPost, "/api/companies"},
		{http.MethodDelete, "/api/assets"},
	}
	for _, rt := range assetRoutes {
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+obsTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s without assets:manage: status=%d body=%s, want 403", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
}

func TestSetActiveDoesNotClobberGlobalActiveForNonOwner(t *testing.T) {
	m := &Manager{
		tasks: map[string]*Task{
			"10": {ID: "10", Owner: "alice", Queued: true},
			"20": {ID: "20", Owner: "bob", Queued: true},
		},
		active: "20",
	}
	s := &Server{m: m, engine: NewEngine(m), ctx: context.Background()}

	// Alice cannot activate bob's task.
	reqBob := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/active", strings.NewReader(`{"id":"20"}`)), "alice", "user")
	recBob := httptest.NewRecorder()
	s.setActive(recBob, reqBob)
	if recBob.Code != http.StatusNotFound {
		t.Fatalf("alice activating bob task: status=%d, want 404", recBob.Code)
	}

	// Alice activating her own task succeeds but must not overwrite Manager.active.
	reqOwn := withAuthCtx(httptest.NewRequest(http.MethodPost, "/api/active", strings.NewReader(`{"id":"10"}`)), "alice", "user")
	recOwn := httptest.NewRecorder()
	s.setActive(recOwn, reqOwn)
	if recOwn.Code != http.StatusOK {
		t.Fatalf("alice activating own task: status=%d body=%s, want 200", recOwn.Code, recOwn.Body.String())
	}
	if m.ActiveTask().ID != "20" {
		t.Fatalf("non-owner overwrote global Manager.active to %q, want 20", m.ActiveTask().ID)
	}
}

func TestServerShutdownWaitsForArchiveWG(t *testing.T) {
	s := &Server{}
	s.archiveWG.Add(1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		s.archiveWG.Done()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s.Shutdown(ctx)
	if ctx.Err() != nil {
		t.Fatalf("Shutdown timed out unexpectedly: %v", ctx.Err())
	}
}
