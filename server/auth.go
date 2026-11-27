package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/feelmypain/sentry/db"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

var (
	taskPathRe      = regexp.MustCompile(`^/api/tasks/([^/]+)`)
	validUsernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,31}$`)
)

// validUsername reports whether u is a safe, valid account name (2-32 ASCII
// alnum/_/- starting with a letter or digit; rejects ".", "..", slashes, spaces).
func validUsername(u string) bool {
	return validUsernameRe.MatchString(u)
}

const (
	jwtKeyFilename = "jwt.key"
	authPassKey    = "auth.password_hash"
	jwtTTL         = 7 * 24 * time.Hour
	keyChars       = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	// The lower bound matches the setup page's frontend check — validating only on
	// the frontend is no validation at all, since hitting the API directly bypasses
	// it. The upper bound is bcrypt's hard limit: beyond 72 bytes
	// GenerateFromPassword returns ErrPasswordTooLong, and rejecting early beats
	// handing the user an opaque "failed to hash password".
	minPasswordRunes = 8
	maxPasswordBytes = 72
)

// errDataSourceUnavailable is the uniform reply when a password-related read fails.
// These handlers must never treat "could not read" as "not set": authInit once did
// exactly that on a database error, letting an unauthenticated request overwrite
// the existing admin password.
const errDataSourceUnavailable = "data source temporarily unavailable, please try again later"

// validatePassword returns "" when the password is acceptable, otherwise a reason
// that can be shown to the user as-is.
func validatePassword(pw string) string {
	if utf8.RuneCountInString(pw) < minPasswordRunes {
		return fmt.Sprintf("password must be at least %d characters", minPasswordRunes)
	}
	if len(pw) > maxPasswordBytes {
		return fmt.Sprintf("password must not exceed %d bytes", maxPasswordBytes)
	}
	return ""
}

// loadOrCreateJWTKey reads the 32-byte signing key from keyDir/jwt.key. keyDir is
// the project base dir (next to the executable), NOT the browsable workspace root
// (dataDir) — the signing key must never be listable/downloadable via the file
// manager. Legacy installs kept it at dataDir/jwt.key; if present there and not yet
// at the new location, it is migrated (key preserved, so sessions stay valid) and
// the old file removed so it disappears from the workspace. On first run a random
// key is generated and persisted.
func loadOrCreateJWTKey(keyDir, dataDir string) ([]byte, error) {
	path := filepath.Join(keyDir, jwtKeyFilename)
	// one-time migration out of the old in-workspace location.
	if legacy := filepath.Join(dataDir, jwtKeyFilename); legacy != path {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if data, rerr := os.ReadFile(legacy); rerr == nil {
				if werr := os.WriteFile(path, data, 0o600); werr == nil {
					_ = os.Remove(legacy)
					log.Printf("[auth] JWT key migrated from %s to %s (moved out of the browsable workspace)", legacy, path)
				}
			}
		}
	}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) >= 32 {
		return []byte(strings.TrimSpace(string(data))), nil
	}
	buf := make([]byte, 32)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(keyChars))))
		if err != nil {
			return nil, fmt.Errorf("generate jwt key: %w", err)
		}
		buf[i] = keyChars[n.Int64()]
	}
	if err := os.WriteFile(path, buf, 0600); err != nil {
		return nil, fmt.Errorf("write jwt key: %w", err)
	}
	log.Printf("[auth] new JWT key written to %s", path)
	return buf, nil
}

// signJWT issues a 7-day HS256 token for user Sentry with default token_version=1.
func signJWT(key []byte, username, role string) (string, error) {
	return signJWTWithVersion(key, username, role, 1)
}

// signJWTWithVersion issues a 7-day HS256 token embedding token_version ("tv").
// Non-positive versions default to 1.
func signJWTWithVersion(key []byte, username, role string, tokenVersion int) (string, error) {
	if tokenVersion <= 0 {
		tokenVersion = 1
	}
	now := time.Now()
	claims := jwt.MapClaims{
		"sub":      username,
		"username": username,
		"role":     role,
		"tv":       tokenVersion,
		"iat":      now.Unix(),
		"exp":      now.Add(jwtTTL).Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
}

// claimsWithVersionFromToken returns username, role, and optional numeric token
// version ("tv") of a valid token. Legacy tokens without "tv" return tv=0.
func claimsWithVersionFromToken(tokenStr string, key []byte) (username, role string, tv int, ok bool) {
	t, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return key, nil
	})
	if err != nil || !t.Valid {
		return "", "", 0, false
	}
	mc, ok2 := t.Claims.(jwt.MapClaims)
	if !ok2 {
		return "", "", 0, false
	}
	u, _ := mc["username"].(string)
	r, _ := mc["role"].(string)
	if u == "" {
		u, _ = mc["sub"].(string)
	}
	if u == "" {
		return "", "", 0, false
	}
	if r == "" {
		r = "user"
	}
	if raw, exists := mc["tv"]; exists && raw != nil {
		switch v := raw.(type) {
		case float64:
			if math.Trunc(v) != v || v < 0 || v > float64(math.MaxInt32) {
				return "", "", 0, false
			}
			tv = int(v)
		case int:
			if v < 0 {
				return "", "", 0, false
			}
			tv = v
		case int64:
			if v < 0 || v > math.MaxInt32 {
				return "", "", 0, false
			}
			tv = int(v)
		case json.Number:
			n, err := v.Int64()
			if err != nil || n < 0 || n > math.MaxInt32 {
				return "", "", 0, false
			}
			tv = int(n)
		default:
			return "", "", 0, false
		}
	}
	return u, r, tv, true
}

// claimsFromToken returns the username/role of a valid token.
func claimsFromToken(tokenStr string, key []byte) (username, role string, ok bool) {
	u, r, _, ok := claimsWithVersionFromToken(tokenStr, key)
	return u, r, ok
}

// tokenVersionValid reports whether a JWT's "tv" claim matches the user's live
// token_version. Legacy tokens (tv == 0) stay valid only while userTV <= 1.
func tokenVersionValid(tokenTV, userTV int) bool {
	if userTV <= 0 {
		return true
	}
	if tokenTV == 0 {
		return userTV <= 1
	}
	return tokenTV == userTV
}

// verifyJWT returns true when tokenStr is a valid, non-expired HS256 token.
func verifyJWT(tokenStr string, key []byte) bool {
	t, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return key, nil
	})
	return err == nil && t.Valid
}

// extractToken reads the JWT from Authorization: Bearer header,
// sentry_token cookie, or ?token= query param (for SSE connections).
func extractToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	if c, err := r.Cookie("sentry_token"); err == nil && c.Value != "" {
		return c.Value
	}
	return r.URL.Query().Get("token")
}

// requireAuth wraps h with JWT validation.
// /api/auth/* and /api/health are exempt.
type ctxKey string

const (
	ctxUsername           ctxKey = "username"
	ctxRole               ctxKey = "role"
	ctxPerms              ctxKey = "perms"
	ctxLLMProfileID       ctxKey = "llm_profile_id"
	ctxMaxConcurrentTasks ctxKey = "max_concurrent_tasks"

	userCacheTTL = 5 * time.Second
)

type cachedUser struct {
	user    *db.AppUser
	expires time.Time
}

func cloneAppUser(u *db.AppUser) *db.AppUser {
	if u == nil {
		return nil
	}
	cp := *u
	if u.Permissions != nil {
		cp.Permissions = append([]string(nil), u.Permissions...)
	}
	cp.LLMProfileID = cloneInt64Ptr(u.LLMProfileID)
	if u.LastLoginAt != nil {
		ts := *u.LastLoginAt
		cp.LastLoginAt = &ts
	}
	return &cp
}

// lookupUserLive loads a user record using a short 5s TTL in-memory cache so
// disabled/deleted accounts and permission/profile changes take effect rapidly
// without hitting PostgreSQL on every request or LLM turn.
func (s *Server) lookupUserLive(username string) (*db.AppUser, bool, error) {
	if username == "" || s == nil {
		return nil, false, nil
	}
	now := time.Now()
	s.userCacheMu.RLock()
	if s.userCache != nil {
		if entry, ok := s.userCache[username]; ok && now.Before(entry.expires) {
			u := cloneAppUser(entry.user)
			s.userCacheMu.RUnlock()
			return u, u != nil, nil
		}
	}
	s.userCacheMu.RUnlock()

	if s.m == nil || s.m.PG() == nil {
		return nil, false, nil
	}
	u, err := s.m.PG().GetUser(username)
	if err != nil {
		return nil, false, err
	}
	if u == nil {
		return nil, false, nil
	}
	s.userCacheMu.Lock()
	if s.userCache == nil {
		s.userCache = map[string]cachedUser{}
	}
	s.userCache[username] = cachedUser{user: cloneAppUser(u), expires: now.Add(userCacheTTL)}
	s.userCacheMu.Unlock()
	return u, true, nil
}

// invalidateUserCache removes one cached user entry, or clears the entire cache
// when username is empty.
func (s *Server) invalidateUserCache(username string) {
	if s == nil {
		return
	}
	s.userCacheMu.Lock()
	defer s.userCacheMu.Unlock()
	if s.userCache == nil {
		return
	}
	if username == "" {
		s.userCache = map[string]cachedUser{}
		return
	}
	delete(s.userCache, username)
}

// usernameFrom returns the caller's account name (empty when unauthenticated).
func usernameFrom(r *http.Request) string {
	v, _ := r.Context().Value(ctxUsername).(string)
	return v
}

// roleFrom returns the caller's role from request context.
func roleFrom(r *http.Request) string {
	v, _ := r.Context().Value(ctxRole).(string)
	return v
}

// permsFrom returns the caller's granted permissions from request context.
func permsFrom(r *http.Request) []string {
	v, _ := r.Context().Value(ctxPerms).([]string)
	if v == nil {
		return []string{}
	}
	return append([]string(nil), v...)
}

// llmProfileIDFrom returns the caller's bound LLM profile id from request context.
func llmProfileIDFrom(r *http.Request) *int64 {
	v, _ := r.Context().Value(ctxLLMProfileID).(*int64)
	return cloneInt64Ptr(v)
}

// maxConcurrentTasksFrom returns the caller's task concurrency quota from context.
func maxConcurrentTasksFrom(r *http.Request) int {
	v, _ := r.Context().Value(ctxMaxConcurrentTasks).(int)
	return v
}

// isOwner reports whether the caller holds the owner role (sees everything).
func isOwner(r *http.Request) bool {
	return roleFrom(r) == "owner"
}

// hasPerm reports whether the caller holds the given canonical permission.
// Owner accounts implicitly hold all permissions.
func hasPerm(r *http.Request, perm string) bool {
	if isOwner(r) {
		return true
	}
	perms, _ := r.Context().Value(ctxPerms).([]string)
	for _, p := range perms {
		if p == perm {
			return true
		}
	}
	return false
}

// requirePerm restricts an HTTP handler to callers holding perm (or role="owner").
func (s *Server) requirePerm(perm string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hasPerm(r, perm) {
			writeErr(w, http.StatusForbidden, "permission denied: "+perm)
			return
		}
		h(w, r)
	}
}

// ownerScope returns "" when the caller holds the owner role (unscoped access),
// or the caller's username for non-owner tenant-scoped queries.
func ownerScope(r *http.Request) string {
	if isOwner(r) {
		return ""
	}
	return usernameFrom(r)
}

// ownerOnly restricts an HTTP handler to callers with the "owner" role.
func ownerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isOwner(r) {
			writeErr(w, http.StatusForbidden, "owner role required")
			return
		}
		h(w, r)
	}
}

// ownerOnly restricts an HTTP handler to callers with the "owner" role.
func (s *Server) ownerOnly(h http.HandlerFunc) http.HandlerFunc {
	return ownerOnly(h)
}

// authorizeTaskID reports whether the caller may access the task with numeric id.
// Owners always pass; non-owners check cached in-memory Owner first then DB, and
// unowned tasks (owner == "") are never accessible to non-owners.
func (s *Server) authorizeTaskID(r *http.Request, id int64) bool {
	if isOwner(r) {
		return true
	}
	u := usernameFrom(r)
	if u == "" || id <= 0 || s == nil || s.m == nil {
		return false
	}
	if t, ok := s.m.Task(strconv.FormatInt(id, 10)); ok && t != nil {
		if owner := t.ownerName(); owner != "" {
			return owner == u
		}
	}
	pg := s.m.PG()
	if pg == nil {
		return false
	}
	owner, err := pg.TaskOwner(id)
	if err != nil {
		return false
	}
	return owner != "" && owner == u
}

// authorizeTask reports whether the caller may access t.
func (s *Server) authorizeTask(r *http.Request, t *Task) bool {
	if isOwner(r) {
		return true
	}
	if t == nil {
		return false
	}
	u := usernameFrom(r)
	if u == "" {
		return false
	}
	if owner := t.ownerName(); owner != "" {
		return owner == u
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil || id <= 0 {
		return false
	}
	return s.authorizeTaskID(r, id)
}

// resolveAuthorizedTask resolves a task by ref (or the active task when ref is
// ""/"active") and verifies ownership, writing 404 when missing or unauthorized.
func (s *Server) resolveAuthorizedTask(w http.ResponseWriter, r *http.Request, ref string) (*Task, bool) {
	t := s.m.ResolveTask(ref)
	if t == nil || !s.authorizeTask(r, t) {
		writeErr(w, http.StatusNotFound, "task not found")
		return nil, false
	}
	return t, true
}

// authorizeFinding reports whether the caller may access finding f.
func (s *Server) authorizeFinding(r *http.Request, f *db.DBFinding) bool {
	if isOwner(r) {
		return true
	}
	if f == nil || f.TaskID == nil {
		return false
	}
	return s.authorizeTaskID(r, *f.TaskID)
}

// authorizeConversation reports whether the caller may access conversation c.
func (s *Server) authorizeConversation(r *http.Request, c *db.Conversation) bool {
	if isOwner(r) {
		return true
	}
	u := usernameFrom(r)
	return u != "" && c != nil && c.Owner != "" && c.Owner == u
}

// authorizeConversationID reports whether the caller may access conversation id.
func (s *Server) authorizeConversationID(r *http.Request, id int64) bool {
	if isOwner(r) {
		return true
	}
	u := usernameFrom(r)
	if u == "" || id <= 0 || s == nil || s.m == nil {
		return false
	}
	pg := s.m.PG()
	if pg == nil {
		return false
	}
	owner, err := pg.ConversationOwner(id)
	if err != nil {
		return false
	}
	return owner != "" && owner == u
}

// authorizeExplorationID reports whether the caller owns the task for expID.
func (s *Server) authorizeExplorationID(r *http.Request, expID int64) bool {
	if isOwner(r) {
		return true
	}
	u := usernameFrom(r)
	if u == "" || expID <= 0 || s == nil || s.m == nil {
		return false
	}
	for _, t := range s.m.List() {
		if t.ExpID == expID {
			return s.authorizeTask(r, t)
		}
	}
	if pg := s.m.PG(); pg != nil {
		var owner sql.NullString
		if err := pg.QueryRow(`SELECT owner FROM tasks WHERE exploration_id=$1 LIMIT 1`, expID).Scan(&owner); err == nil {
			return owner.Valid && owner.String != "" && owner.String == u
		}
	}
	return false
}

// taskOwnerAllows is the central isolation gate: a task-scoped path is only
// served when the caller owns the task, or is the owner account.
func (s *Server) taskOwnerAllows(r *http.Request) bool {
	if isOwner(r) {
		return true
	}
	u := usernameFrom(r)
	if u == "" {
		return false
	}
	m := taskPathRe.FindStringSubmatch(r.URL.Path)
	if m == nil {
		return true
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return true // non-numeric (batch endpoints etc.) handled elsewhere
	}
	return s.authorizeTaskID(r, id)
}

// authenticateRequest verifies the request's JWT and hydrates live user metadata
// (enabled state, role, permissions, default LLM profile, task concurrency quota)
// onto the returned request context. Returns status=0 on success, or an HTTP
// error status and message on failure.
func (s *Server) authenticateRequest(r *http.Request) (*http.Request, int, string) {
	tok := extractToken(r)
	if tok == "" {
		return nil, http.StatusUnauthorized, "unauthorized"
	}
	var key []byte
	if s != nil {
		key = s.jwtKey
	}
	user, role, tv, okTok := claimsWithVersionFromToken(tok, key)
	if !okTok {
		return nil, http.StatusUnauthorized, "invalid or expired token"
	}

	attach := func(username, rRole string, perms []string, llmProfileID *int64, maxTasks int) *http.Request {
		if rRole == "owner" {
			perms = db.AllPermissions()
		} else if perms == nil {
			perms = []string{}
		}
		ctx := r.Context()
		ctx = context.WithValue(ctx, ctxUsername, username)
		ctx = context.WithValue(ctx, ctxRole, rRole)
		ctx = context.WithValue(ctx, ctxPerms, perms)
		ctx = context.WithValue(ctx, ctxLLMProfileID, cloneInt64Ptr(llmProfileID))
		ctx = context.WithValue(ctx, ctxMaxConcurrentTasks, maxTasks)
		return r.WithContext(ctx)
	}

	if s != nil && s.m != nil && s.m.PG() != nil {
		u, found, err := s.lookupUserLive(user)
		if err != nil {
			return nil, http.StatusServiceUnavailable, errDataSourceUnavailable
		}
		if found {
			if !u.Enabled {
				return nil, http.StatusUnauthorized, "account is disabled"
			}
			if !tokenVersionValid(tv, u.TokenVersion) {
				return nil, http.StatusUnauthorized, "session revoked, please sign in again"
			}
			return attach(u.Username, u.Role, u.Permissions, u.LLMProfileID, u.MaxConcurrentTasks), 0, ""
		}
		// Legacy fallback ONLY for the built-in owner "Sentry" when auth.password_hash
		// is configured (pre-app_users installs).
		if user == "Sentry" {
			legacy, okLegacy, lerr := s.m.PG().GetSetting(authPassKey)
			if lerr != nil {
				return nil, http.StatusServiceUnavailable, errDataSourceUnavailable
			}
			if okLegacy && legacy != "" {
				return attach("Sentry", "owner", db.AllPermissions(), nil, 0), 0, ""
			}
		}
		return nil, http.StatusUnauthorized, "account no longer exists"
	}

	// PG-less unit tests: honor explicitly cached user entries when present
	// (enabling non-PG tests for immediate revocation / custom perms), otherwise
	// fall back to JWT claims with default permissions for the role.
	if s != nil {
		if u, found, _ := s.lookupUserLive(user); found {
			if !u.Enabled {
				return nil, http.StatusUnauthorized, "account is disabled"
			}
			if !tokenVersionValid(tv, u.TokenVersion) {
				return nil, http.StatusUnauthorized, "session revoked, please sign in again"
			}
			return attach(u.Username, u.Role, u.Permissions, u.LLMProfileID, u.MaxConcurrentTasks), 0, ""
		}
	}
	perms := db.DefaultUserPermissions()
	if role == "owner" {
		perms = db.AllPermissions()
	}
	return attach(user, role, perms, nil, 0), 0, ""
}

// cookieAuthenticated reports whether extractToken takes the session from the
// sentry_token cookie (automatically attached by browsers across origins) rather
// than an explicit Authorization: Bearer header.
func cookieAuthenticated(r *http.Request) bool {
	if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		return false
	}
	c, err := r.Cookie("sentry_token")
	return err == nil && c.Value != ""
}

// sameOrigin reports whether the browser declares that the request originates
// from this server's own origin: Sec-Fetch-Site: same-origin, or Origin matching
// the request's scheme, host, and port. Requests carrying neither header are
// treated as cross-origin for cookie-authenticated mutations.
func sameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	o, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || o.Host == "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); proto == "https" || proto == "http" {
		scheme = proto
	}
	return strings.EqualFold(o.Scheme, scheme) && hostWithPort(o.Host, scheme) == hostWithPort(r.Host, scheme)
}

func hostWithPort(host, scheme string) string {
	u := url.URL{Host: host}
	port := u.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(scheme, "https") {
			port = "443"
		}
	}
	return strings.ToLower(u.Hostname()) + ":" + port
}

func csrfBlocked(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return cookieAuthenticated(r) && !sameOrigin(r)
	default:
		return false
	}
}

const errCSRFBlocked = "cross-origin request refused: cookie-authenticated mutations require a same-origin request or Authorization: Bearer token"

func (s *Server) requireAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/auth/") || p == "/api/health" || p == "/api/ready" {
			h.ServeHTTP(w, r)
			return
		}
		authed, code, msg := s.authenticateRequest(r)
		if code != 0 {
			writeErr(w, code, msg)
			return
		}
		if csrfBlocked(r) {
			writeErr(w, http.StatusForbidden, errCSRFBlocked)
			return
		}
		if !s.taskOwnerAllows(authed) {
			writeErr(w, 404, "not found")
			return
		}
		h.ServeHTTP(w, authed)
	})
}

// GET /api/auth/me — returns the authenticated caller's live account profile,
// permissions, quotas, and isolated workspace root.
func (s *Server) authMe(w http.ResponseWriter, r *http.Request) {
	authed, code, msg := s.authenticateRequest(r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	username := usernameFrom(authed)
	role := roleFrom(authed)
	perms := permsFrom(authed)
	if role == "owner" {
		perms = db.AllPermissions()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":             username,
		"role":                 role,
		"enabled":              true,
		"permissions":          perms,
		"llm_profile_id":       llmProfileIDFrom(authed),
		"max_concurrent_tasks": maxConcurrentTasksFrom(authed),
		"workspace_root":       s.userWorkRelPath(username, role),
	})
}

// GET /api/auth/status — reports whether the admin password has been initialised.
// A read failure must return 503, not initialized:false: on initialized:false the
// frontend sends the user to /setup to set a password (login/page.tsx), so dressing
// a database fault up as a 200 pushes the user toward overwriting an existing password.
func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	hash, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	writeJSON(w, 200, map[string]any{"initialized": hash != ""})
}

// POST /api/auth/init — sets the password for the first time; rejected if already set.
func (s *Server) authInit(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	existing, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	if existing != "" {
		writeErr(w, 403, "password already set")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil || req.Password == "" {
		writeErr(w, 400, "password must not be empty")
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "failed to hash password")
		return
	}
	// Use INSERT ... ON CONFLICT DO NOTHING rather than an upsert: the GetSetting
	// above is only a fail-fast path; the real "settable only once" guarantee rests
	// on the primary-key constraint. bcrypt takes tens of milliseconds, during which
	// another request may well set the password first, and the read check itself
	// can also be defeated by a fault.
	inserted, err := pg.InsertSettingIfAbsent(authPassKey, string(hash))
	if err != nil {
		writeErr(w, 500, "save failed: "+err.Error())
		return
	}
	if !inserted {
		writeErr(w, 403, "password already set")
		return
	}
	if err := pg.UpsertUser("Sentry", string(hash), "owner"); err != nil {
		log.Printf("[auth] seed owner account: %v", err)
	}
	s.invalidateUserCache("Sentry")
	tok, err := signJWT(s.jwtKey, "Sentry", "owner")
	if err != nil {
		writeErr(w, 500, "failed to generate token")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok})
}

// POST /api/auth/change-password — changes the caller's password. Requires a valid
// live account token (this route is under /api/auth/* which requireAuth exempts, so
// authenticateRequest runs here) AND the current password.
func (s *Server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	if csrfBlocked(r) {
		writeErr(w, http.StatusForbidden, errCSRFBlocked)
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	authed, code, msg := s.authenticateRequest(r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	caller := usernameFrom(authed)
	ip := clientIP(r)
	limiter := s.getLoginLimiter()
	if allowed, retryAfter := limiter.allow(ip, caller); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed password attempts, try again in %ds", secs))
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "malformed request")
		return
	}
	if req.NewPassword == "" {
		writeErr(w, 400, "new password must not be empty")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, found, err := pg.GetUserAuthHash(caller)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	if !found || hash == "" {
		writeErr(w, 403, "password not initialized, please set a password first")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.OldPassword)); err != nil {
		limiter.recordFailure(ip, caller)
		writeErr(w, 401, "current password is incorrect")
		return
	}
	limiter.recordSuccess(ip, caller)
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "failed to hash password")
		return
	}
	if err := pg.SetUserPassword(caller, string(newHash)); err != nil {
		writeErr(w, 500, "save failed: "+err.Error())
		return
	}
	// The legacy setting stays authoritative for the setup page / fresh installs.
	if caller == "Sentry" {
		if err := pg.SetSetting(authPassKey, string(newHash)); err != nil {
			log.Printf("[auth] sync legacy password setting: %v", err)
		}
	}
	s.invalidateUserCache(caller)
	tv := 1
	role := roleFrom(authed)
	if u, err := pg.GetUser(caller); err == nil && u != nil {
		if u.TokenVersion > 0 {
			tv = u.TokenVersion
		}
		if u.Role != "" {
			role = u.Role
		}
	}
	newTok, err := signJWTWithVersion(s.jwtKey, caller, role, tv)
	if err != nil {
		writeErr(w, 500, "failed to generate token")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": newTok})
}

// POST /api/auth/login — validates username/password and returns a JWT.
func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "malformed request")
		return
	}
	ip := clientIP(r)
	limiter := s.getLoginLimiter()
	if allowed, retryAfter := limiter.allow(ip, req.Username); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed login attempts, try again in %ds", secs))
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	u, hash, found, err := pg.GetUserAuthFull(req.Username)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	role := ""
	tokenVersion := 1
	if found {
		if !u.Enabled {
			limiter.recordFailure(ip, req.Username)
			writeErr(w, http.StatusForbidden, "account is disabled")
			return
		}
		role = u.Role
		if u.TokenVersion > 0 {
			tokenVersion = u.TokenVersion
		}
	} else {
		// legacy install before the accounts table was seeded: only the owner exists
		if req.Username != "Sentry" {
			limiter.recordFailure(ip, req.Username)
			writeErr(w, 401, "incorrect username or password")
			return
		}
		legacy, okLegacy, err := pg.GetSetting(authPassKey)
		if err != nil {
			writeErr(w, 503, errDataSourceUnavailable)
			return
		}
		if !okLegacy || legacy == "" {
			writeErr(w, 403, "password not initialized, please set a password first")
			return
		}
		hash = legacy
		role = "owner"
		if err := pg.SeedOwnerUser(legacy); err != nil {
			log.Printf("[auth] seed owner account: %v", err)
		}
	}
	if hash == "" {
		writeErr(w, 403, "password not initialized, please set a password first")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)); err != nil {
		limiter.recordFailure(ip, req.Username)
		writeErr(w, 401, "incorrect username or password")
		return
	}
	limiter.recordSuccess(ip, req.Username)
	if role == "" {
		if req.Username == "Sentry" {
			role = "owner"
		} else {
			role = "user"
		}
	}
	_ = pg.TouchUserLogin(req.Username)
	s.invalidateUserCache(req.Username)
	tok, err := signJWTWithVersion(s.jwtKey, req.Username, role, tokenVersion)
	if err != nil {
		writeErr(w, 500, "failed to generate token")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok})
}

// POST /api/auth/users — creates an account. Requires users:manage permission (or owner).
func (s *Server) authCreateUser(w http.ResponseWriter, r *http.Request) {
	if csrfBlocked(r) {
		writeErr(w, http.StatusForbidden, errCSRFBlocked)
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	authed, code, msg := s.authenticateRequest(r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if !hasPerm(authed, db.PermUsersManage) {
		writeErr(w, http.StatusForbidden, "permission denied: "+db.PermUsersManage)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "malformed request")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) {
		writeErr(w, 400, "username must be 2-32 characters starting with a letter or digit (letters, digits, _, - only)")
		return
	}
	req.Role = strings.TrimSpace(req.Role)
	if req.Role == "" {
		req.Role = "user"
	}
	if req.Role != "user" && req.Role != "owner" {
		writeErr(w, 400, "role must be user or owner")
		return
	}
	if req.Role == "owner" && !isOwner(authed) {
		writeErr(w, http.StatusForbidden, "owner role required to create owner account")
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "failed to hash password")
		return
	}
	created, err := pg.CreateUserIfAbsent(req.Username, string(hash), req.Role)
	if err != nil {
		writeErr(w, 500, "save failed: "+err.Error())
		return
	}
	if !created {
		writeErr(w, 409, "user already exists")
		return
	}
	if req.Role != "owner" {
		_ = s.userWorkDirForRole(req.Username, req.Role)
	}
	s.invalidateUserCache(req.Username)
	writeJSON(w, 200, map[string]any{"ok": true, "username": req.Username, "role": req.Role})
}

// GET /api/auth/users — lists accounts. Requires users:manage permission (or owner).
func (s *Server) authListUsers(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	authed, code, msg := s.authenticateRequest(r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if !hasPerm(authed, db.PermUsersManage) {
		writeErr(w, http.StatusForbidden, "permission denied: "+db.PermUsersManage)
		return
	}
	users, err := pg.ListUsers()
	if err != nil {
		writeErr(w, 500, "read failed: "+err.Error())
		return
	}
	details, err := pg.ListUsersDetail()
	if err != nil {
		writeErr(w, 500, "read failed: "+err.Error())
		return
	}
	if users == nil {
		users = []string{}
	}
	if details == nil {
		details = []db.AppUser{}
	}
	writeJSON(w, 200, map[string]any{"users": users, "details": details})
}
