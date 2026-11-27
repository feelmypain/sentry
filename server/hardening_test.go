package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCSRFCookieSessionGuard(t *testing.T) {
	s := &Server{
		m:      &Manager{dir: t.TempDir(), tasks: map[string]*Task{}},
		jwtKey: []byte("0123456789abcdef0123456789abcdef"),
	}
	tok, err := signJWT(s.jwtKey, "Sentry", "owner")
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	h := s.requireAuth(inner)

	// 1. Cookie-authenticated POST without Origin or Sec-Fetch-Site -> 403.
	req := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8787"
	req.AddCookie(&http.Cookie{Name: "sentry_token", Value: tok})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cookie POST without Origin/Sec-Fetch-Site: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// 2. Cookie-authenticated POST from foreign Origin -> 403.
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Origin", "http://evil.example")
	req.AddCookie(&http.Cookie{Name: "sentry_token", Value: tok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cookie POST from foreign Origin: got %d, want 403", rec.Code)
	}

	// 3. Cookie-authenticated POST with Sec-Fetch-Site: same-origin -> 200.
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: "sentry_token", Value: tok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie POST same-origin: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 4. Cookie-authenticated POST with matching Origin -> 200.
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.AddCookie(&http.Cookie{Name: "sentry_token", Value: tok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie POST matching Origin: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 5. Bearer-authenticated POST without Origin -> 200 (not cookie CSRF).
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer POST: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 6. Cookie-authenticated GET without Origin -> 200.
	req = httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Host = "127.0.0.1:8787"
	req.AddCookie(&http.Cookie{Name: "sentry_token", Value: tok})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie GET: got %d, want 200", rec.Code)
	}
}

func TestReadyAndSecurityHeadersAndBodyLimit(t *testing.T) {
	s := &Server{
		m:      &Manager{dir: t.TempDir(), tasks: map[string]*Task{}},
		engine: NewEngine(&Manager{}),
		jwtKey: []byte("0123456789abcdef0123456789abcdef"),
	}
	handler := s.Handler()

	// GET /api/ready without PG -> 503 (unauthenticated probe allowed).
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/ready", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/ready without PG: got %d, want 503 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options=%q, want SAMEORIGIN", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy=%q, want same-origin", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options=%q, want nosniff", got)
	}

	// Body over 32 MiB returns 413 Request Entity Too Large.
	big := bytes.Repeat([]byte("a"), decodeMaxBytes+1024)
	body := append([]byte(`{"username":"x","password":"`), big...)
	body = append(body, []byte(`"}`)...)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize JSON POST: got %d, want 413 (%s)", rec.Code, rec.Body.String())
	}
}

func TestScrubSecretEnv(t *testing.T) {
	t.Setenv("SENTRY_PG_DSN", "postgres://user:pass@localhost/db")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("OPENAI_API_KEY", "sk-openai-test")
	t.Setenv("SENTRY_LLM_PROXY", "http://u:p@127.0.0.1:8080")
	ScrubSecretEnv()
	for _, k := range []string{"SENTRY_PG_DSN", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "SENTRY_LLM_PROXY"} {
		if v := os.Getenv(k); v != "" {
			t.Fatalf("expected %s to be scrubbed, still %q", k, v)
		}
	}
}

func TestWorkspaceDeniesPlatformInternalData(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"traffic/_ca/ca.key",
		"traffic/_ca/ca.crt",
		"traffic/_index/traffic.db",
		"traffic/_blobs/ab/deadbeef",
		"notes.txt",
	} {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "traffic/_ca/ca.key"), filepath.Join(root, "ca-alias.key")); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: &Manager{dir: root, tasks: map[string]*Task{}}}
	ownerReq := httptest.NewRequest(http.MethodGet, "/api/workspace/read", nil)
	ownerReq = ownerReq.WithContext(context.WithValue(
		context.WithValue(ownerReq.Context(), ctxUsername, "Sentry"),
		ctxRole, "owner",
	))

	for _, denied := range []string{
		"traffic/_ca",
		"traffic/_ca/ca.key",
		"traffic/_ca/ca.crt",
		"traffic/_index/traffic.db",
		"traffic/_blobs/ab/deadbeef",
		"ca-alias.key",
	} {
		if _, ok := s.wsResolve(ownerReq, denied); ok {
			t.Fatalf("wsResolve unexpectedly allowed denied path %q", denied)
		}
	}
	if _, ok := s.wsResolve(ownerReq, "notes.txt"); !ok {
		t.Fatal("wsResolve rejected legitimate workspace file notes.txt")
	}

	// Deleting parent directory "traffic" must be blocked because it holds denied subtrees.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/workspace/delete?path=traffic", nil)
	delReq = delReq.WithContext(ownerReq.Context())
	rec := httptest.NewRecorder()
	s.wsDelete(rec, delReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE traffic: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "traffic/_ca/ca.key")); err != nil {
		t.Fatalf("ca.key was deleted despite protection: %v", err)
	}
}

func TestSkillSymlinkConfinement(t *testing.T) {
	skillRoot := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(skillRoot, "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: demo\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(skillDir, "leak.txt")); err != nil {
		t.Fatal(err)
	}

	if _, _, err := resolveSkillFile(skillRoot, "demo-skill", "leak.txt"); err == nil {
		t.Fatal("resolveSkillFile allowed escaping symlink leak.txt")
	}
	exists, cp, err := resolveSkillFile(skillRoot, "demo-skill", "SKILL.md")
	if err != nil || !exists || !cp.exists {
		t.Fatalf("resolveSkillFile rejected valid SKILL.md: exists=%v cp=%+v err=%v", exists, cp, err)
	}
}
