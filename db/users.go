package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Multi-user login support. The install used to have a single hard-coded owner
// ("Sentry") whose bcrypt hash lived in settings.auth.password_hash. Usernames now
// live in app_users so additional accounts can be created without touching the
// settings row. The legacy setting is kept in sync for "Sentry" so existing
// installs and the setup page keep working unchanged.

// Canonical RBAC permission keys stored in app_users.permissions.
const (
	PermTasksRun         = "tasks:run"
	PermChatUse          = "chat:use"
	PermFindingsManage   = "findings:manage"
	PermAssetsManage     = "assets:manage"
	PermWorkspaceWrite   = "workspace:write"
	PermTrafficView      = "traffic:view"
	PermLogsView         = "logs:view"
	PermModelsManage     = "models:manage"
	PermAgentsManage     = "agents:manage"
	PermGuardrailsManage = "guardrails:manage"
	PermSettingsManage   = "settings:manage"
	PermUsersManage      = "users:manage"
)

var canonicalPermissions = [...]string{
	PermTasksRun,
	PermChatUse,
	PermFindingsManage,
	PermAssetsManage,
	PermWorkspaceWrite,
	PermTrafficView,
	PermLogsView,
	PermModelsManage,
	PermAgentsManage,
	PermGuardrailsManage,
	PermSettingsManage,
	PermUsersManage,
}

var validPermissionSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(canonicalPermissions))
	for _, p := range canonicalPermissions {
		m[p] = struct{}{}
	}
	return m
}()

// AllPermissions returns a fresh slice of all 12 canonical permissions in canonical order.
func AllPermissions() []string {
	out := make([]string, len(canonicalPermissions))
	copy(out, canonicalPermissions[:])
	return out
}

// DefaultUserPermissions returns the default permission set granted to role="user" accounts.
func DefaultUserPermissions() []string {
	return []string{
		PermTasksRun,
		PermChatUse,
		PermFindingsManage,
		PermAssetsManage,
		PermWorkspaceWrite,
	}
}

// ValidPermission reports whether p is one of the canonical permissions.
func ValidPermission(p string) bool {
	_, ok := validPermissionSet[p]
	return ok
}

// NormalizePermissions filters in to valid canonical permissions, deduplicates,
// and returns a fresh non-nil slice in canonical order.
func NormalizePermissions(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	for _, p := range in {
		if ValidPermission(p) {
			seen[p] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for _, p := range canonicalPermissions {
		if _, ok := seen[p]; ok {
			out = append(out, p)
		}
	}
	return out
}

// AppUser is one login account with its role, permissions, quotas, and metadata.
type AppUser struct {
	Username           string     `json:"username"`
	Role               string     `json:"role"`
	Enabled            bool       `json:"enabled"`
	Permissions        []string   `json:"permissions"`
	LLMProfileID       *int64     `json:"llm_profile_id,omitempty"`
	MaxConcurrentTasks int        `json:"max_concurrent_tasks"`
	Notes              string     `json:"notes"`
	TokenVersion       int        `json:"token_version"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
}

// UserUpdatePatch specifies partial updates to apply to an existing AppUser.
type UserUpdatePatch struct {
	Role               *string
	Enabled            *bool
	Permissions        *[]string // nil = don't modify; non-nil = replace with normalized slice
	SetLLMProfile      bool
	LLMProfileID       *int64
	MaxConcurrentTasks *int
	Notes              *string
	PasswordHash       *string
}

// UserCreateInput contains all fields for creating a new AppUser.
type UserCreateInput struct {
	Username           string
	PasswordHash       string
	Role               string
	Enabled            bool
	Permissions        []string // nil -> DefaultUserPermissions() for role="user"
	LLMProfileID       *int64
	MaxConcurrentTasks int
	Notes              string
}

// UserActivitySummary holds per-user resource and token counts for admin views.
type UserActivitySummary struct {
	Username           string `json:"username"`
	TasksTotal         int    `json:"tasks_total"`
	FindingsTotal      int    `json:"findings_total"`
	ConversationsTotal int    `json:"conversations_total"`
	TokensTotal        int64  `json:"tokens_total"`
}

const appUserCols = `username, role, enabled, permissions, llm_profile_id, max_concurrent_tasks, notes, token_version, created_at, updated_at, last_login_at`

func hydrateAppUser(u *AppUser, rawPerms []byte, pid sql.NullInt64, lastLogin sql.NullTime) {
	if pid.Valid {
		v := pid.Int64
		u.LLMProfileID = &v
	}
	if lastLogin.Valid {
		ts := lastLogin.Time
		u.LastLoginAt = &ts
	}
	if u.Role == "owner" {
		u.Permissions = AllPermissions()
		return
	}
	var perms []string
	if len(rawPerms) > 0 {
		_ = json.Unmarshal(rawPerms, &perms)
	}
	u.Permissions = NormalizePermissions(perms)
}

func scanAppUser(sc interface{ Scan(...any) error }) (*AppUser, error) {
	var u AppUser
	var rawPerms []byte
	var pid sql.NullInt64
	var lastLogin sql.NullTime
	if err := sc.Scan(
		&u.Username,
		&u.Role,
		&u.Enabled,
		&rawPerms,
		&pid,
		&u.MaxConcurrentTasks,
		&u.Notes,
		&u.TokenVersion,
		&u.CreatedAt,
		&u.UpdatedAt,
		&lastLogin,
	); err != nil {
		return nil, err
	}
	hydrateAppUser(&u, rawPerms, pid, lastLogin)
	return &u, nil
}

// GetUserAuth returns the stored bcrypt hash and role for username, and ok=false
// when the account does not exist.
func (d *DB) GetUserAuth(username string) (hash, role string, ok bool, err error) {
	err = d.QueryRow(`SELECT password_hash, role FROM app_users WHERE username=$1`, username).Scan(&hash, &role)
	if err == sql.ErrNoRows {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return hash, role, true, nil
}

// GetUserAuthFull returns the full AppUser record and stored bcrypt hash for
// username, and ok=false when the account does not exist.
func (d *DB) GetUserAuthFull(username string) (u *AppUser, hash string, ok bool, err error) {
	var user AppUser
	var rawPerms []byte
	var pid sql.NullInt64
	var lastLogin sql.NullTime
	err = d.QueryRow(`SELECT password_hash, `+appUserCols+` FROM app_users WHERE username=$1`, username).Scan(
		&hash,
		&user.Username,
		&user.Role,
		&user.Enabled,
		&rawPerms,
		&pid,
		&user.MaxConcurrentTasks,
		&user.Notes,
		&user.TokenVersion,
		&user.CreatedAt,
		&user.UpdatedAt,
		&lastLogin,
	)
	if err == sql.ErrNoRows {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	hydrateAppUser(&user, rawPerms, pid, lastLogin)
	return &user, hash, true, nil
}

// GetUser returns the AppUser for username, or (nil, nil) when not found.
func (d *DB) GetUser(username string) (*AppUser, error) {
	u, err := scanAppUser(d.QueryRow(`SELECT `+appUserCols+` FROM app_users WHERE username=$1`, username))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

// GetUserAuthHash returns the stored bcrypt hash for username and ok=false when
// the account does not exist.
func (d *DB) GetUserAuthHash(username string) (hash string, ok bool, err error) {
	hash, _, ok, err = d.GetUserAuth(username)
	return hash, ok, err
}

// CreateUserFull atomically creates an account with full metadata only when
// username does not already exist. Returns created=true if inserted.
func (d *DB) CreateUserFull(in UserCreateInput) (created bool, err error) {
	role := in.Role
	if role == "" {
		role = "user"
	}
	var perms []string
	switch {
	case role == "owner":
		perms = AllPermissions()
	case in.Permissions == nil:
		perms = DefaultUserPermissions()
	default:
		perms = NormalizePermissions(in.Permissions)
	}
	permsJSON, err := json.Marshal(perms)
	if err != nil {
		return false, err
	}
	maxTasks := in.MaxConcurrentTasks
	if maxTasks < 0 {
		maxTasks = 0
	}
	res, err := d.Exec(`
INSERT INTO app_users(username, password_hash, role, enabled, permissions, llm_profile_id, max_concurrent_tasks, notes)
VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8)
ON CONFLICT (username) DO NOTHING`,
		in.Username, in.PasswordHash, role, in.Enabled, string(permsJSON), in.LLMProfileID, maxTasks, in.Notes)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// CreateUserIfAbsent atomically creates an account only when username does not
// already exist. Returns created=true if inserted, false if already present.
func (d *DB) CreateUserIfAbsent(username, hash, role string) (created bool, err error) {
	return d.CreateUserFull(UserCreateInput{
		Username:     username,
		PasswordHash: hash,
		Role:         role,
		Enabled:      true,
	})
}

// UpdateUser updates only the provided fields in patch plus updated_at=now() and
// returns the updated AppUser. Returns (nil, sql.ErrNoRows) when username does not exist.
func (d *DB) UpdateUser(username string, patch UserUpdatePatch) (*AppUser, error) {
	sets := make([]string, 0, 8)
	args := []any{username}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s=$%d", col, len(args)))
	}
	if patch.Role != nil {
		add("role", *patch.Role)
	}
	if patch.Enabled != nil {
		add("enabled", *patch.Enabled)
	}
	if patch.Permissions != nil {
		permsJSON, err := json.Marshal(NormalizePermissions(*patch.Permissions))
		if err != nil {
			return nil, err
		}
		args = append(args, string(permsJSON))
		sets = append(sets, fmt.Sprintf("permissions=$%d::jsonb", len(args)))
	}
	if patch.SetLLMProfile {
		add("llm_profile_id", patch.LLMProfileID)
	}
	if patch.MaxConcurrentTasks != nil {
		v := *patch.MaxConcurrentTasks
		if v < 0 {
			v = 0
		}
		add("max_concurrent_tasks", v)
	}
	if patch.Notes != nil {
		add("notes", *patch.Notes)
	}
	if patch.PasswordHash != nil {
		add("password_hash", *patch.PasswordHash)
		sets = append(sets, "token_version=token_version+1")
	}
	sets = append(sets, "updated_at=now()")

	query := `UPDATE app_users SET ` + strings.Join(sets, ", ") + ` WHERE username=$1 RETURNING ` + appUserCols
	u, err := scanAppUser(d.QueryRow(query, args...))
	if err == sql.ErrNoRows {
		return nil, sql.ErrNoRows
	}
	return u, err
}

// DeleteUser removes username from app_users and reports whether a row was deleted.
func (d *DB) DeleteUser(username string) (bool, error) {
	res, err := d.Exec(`DELETE FROM app_users WHERE username=$1`, username)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// CountEnabledOwners returns the number of enabled owner accounts.
func (d *DB) CountEnabledOwners() (int, error) {
	var n int
	err := d.QueryRow(`SELECT count(*) FROM app_users WHERE role='owner' AND enabled=TRUE`).Scan(&n)
	return n, err
}

// TouchUserLogin updates last_login_at=now() for username.
func (d *DB) TouchUserLogin(username string) error {
	_, err := d.Exec(`UPDATE app_users SET last_login_at=now() WHERE username=$1`, username)
	return err
}

// UpsertUser creates the account or replaces its hash and role.
func (d *DB) UpsertUser(username, hash, role string) error {
	if role == "" {
		role = "user"
	}
	_, err := d.Exec(`
INSERT INTO app_users(username, password_hash, role) VALUES ($1, $2, $3)
ON CONFLICT (username) DO UPDATE SET password_hash = EXCLUDED.password_hash, role = EXCLUDED.role, updated_at = now()`,
		username, hash, role)
	return err
}

// SetUserPassword changes the hash of an existing account and bumps token_version
// so existing JWT sessions are invalidated.
func (d *DB) SetUserPassword(username, hash string) error {
	_, err := d.Exec(`UPDATE app_users SET password_hash=$2, token_version=token_version+1, updated_at=NOW() WHERE username=$1`, username, hash)
	return err
}

// BumpUserTokenVersion increments token_version for username to revoke existing
// sessions and returns the new version, or (0, sql.ErrNoRows) when not found.
func (d *DB) BumpUserTokenVersion(username string) (int, error) {
	var ver int
	err := d.QueryRow(
		`UPDATE app_users SET token_version = token_version + 1, updated_at = NOW() WHERE username=$1 RETURNING token_version`,
		username,
	).Scan(&ver)
	if err == sql.ErrNoRows {
		return 0, sql.ErrNoRows
	}
	if err != nil {
		return 0, err
	}
	return ver, nil
}

// GetUserLLMProfile returns the user's bound LLM profile id (nil when unset or absent).
func (d *DB) GetUserLLMProfile(username string) (*int64, error) {
	var pid sql.NullInt64
	err := d.QueryRow(`SELECT llm_profile_id FROM app_users WHERE username=$1`, username).Scan(&pid)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !pid.Valid {
		return nil, nil
	}
	v := pid.Int64
	return &v, nil
}

// SetUserLLMProfile binds (or clears when profileID is nil) an LLM profile for username.
func (d *DB) SetUserLLMProfile(username string, profileID *int64) error {
	_, err := d.Exec(`UPDATE app_users SET llm_profile_id=$2, updated_at=now() WHERE username=$1`, username, profileID)
	return err
}

// UserExists reports whether the account is present.
func (d *DB) UserExists(username string) (bool, error) {
	var n int
	err := d.QueryRow(`SELECT count(*) FROM app_users WHERE username=$1`, username).Scan(&n)
	return n > 0, err
}

// ListUsers returns the account names, owner first then alphabetical.
func (d *DB) ListUsers() ([]string, error) {
	rows, err := d.Query(`SELECT username FROM app_users ORDER BY (role='owner') DESC, username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ListUsersDetail returns accounts with all fields populated, owner first then
// alphabetical by username. Owner accounts always receive AllPermissions().
func (d *DB) ListUsersDetail() ([]AppUser, error) {
	rows, err := d.Query(`SELECT ` + appUserCols + ` FROM app_users ORDER BY (role='owner') DESC, username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AppUser{}
	for rows.Next() {
		u, err := scanAppUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// UserActivitySummaries aggregates per-user task, finding, conversation, and token
// totals across 4 grouped SQL queries (keyed by username).
func (d *DB) UserActivitySummaries() (map[string]UserActivitySummary, error) {
	out := map[string]UserActivitySummary{}
	ensure := func(owner string) UserActivitySummary {
		s, ok := out[owner]
		if !ok {
			s.Username = owner
		}
		return s
	}

	// 1. Live tasks per owner.
	rows, err := d.Query(`
SELECT owner, COUNT(*)
FROM tasks
WHERE deleted_at IS NULL AND COALESCE(owner, '') <> ''
GROUP BY owner`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner string
		var cnt int
		if err := rows.Scan(&owner, &cnt); err != nil {
			rows.Close()
			return nil, err
		}
		s := ensure(owner)
		s.TasksTotal = cnt
		out[owner] = s
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 2. Findings per owner (joined via tasks).
	rows, err = d.Query(`
SELECT t.owner, COUNT(*)
FROM findings f
JOIN tasks t ON t.id = f.task_id
WHERE COALESCE(t.owner, '') <> ''
GROUP BY t.owner`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner string
		var cnt int
		if err := rows.Scan(&owner, &cnt); err != nil {
			rows.Close()
			return nil, err
		}
		s := ensure(owner)
		s.FindingsTotal = cnt
		out[owner] = s
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 3. Conversations per owner.
	rows, err = d.Query(`
SELECT owner, COUNT(*)
FROM conversations
WHERE COALESCE(owner, '') <> ''
GROUP BY owner`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner string
		var cnt int
		if err := rows.Scan(&owner, &cnt); err != nil {
			rows.Close()
			return nil, err
		}
		s := ensure(owner)
		s.ConversationsTotal = cnt
		out[owner] = s
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 4. Token totals per owner (terminal kind='result' rows joined via tasks.exploration_id).
	rows, err = d.Query(`
SELECT t.owner, COALESCE(SUM(COALESCE(a.input_tokens, 0) + COALESCE(a.output_tokens, 0)), 0)
FROM activity a
JOIN tasks t ON t.exploration_id = a.exploration_id
WHERE a.kind = 'result' AND COALESCE(t.owner, '') <> ''
GROUP BY t.owner`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner string
		var tokens int64
		if err := rows.Scan(&owner, &tokens); err != nil {
			rows.Close()
			return nil, err
		}
		s := ensure(owner)
		s.TokensTotal = tokens
		out[owner] = s
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	return out, nil
}

// ReassignUserResources moves ownership of all tasks, conversations, and task
// archives from fromUser to toUser in a single transaction.
func (d *DB) ReassignUserResources(fromUser, toUser string) error {
	if fromUser == "" || toUser == "" {
		return fmt.Errorf("fromUser and toUser must be non-empty")
	}
	if fromUser == toUser {
		return nil
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tasks SET owner=$2 WHERE owner=$1`, fromUser, toUser); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE conversations SET owner=$2 WHERE owner=$1`, fromUser, toUser); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE task_archives SET owner=$2 WHERE owner=$1`, fromUser, toUser); err != nil {
		return err
	}
	return tx.Commit()
}

// SeedOwnerUser materialises the legacy settings password as a real account so the
// login path has exactly one source of truth. It never overwrites an existing row
// and does nothing when the table already has accounts or no legacy password is set.
func (d *DB) SeedOwnerUser(hash string) error {
	if hash == "" {
		return nil
	}
	_, err := d.Exec(`
INSERT INTO app_users(username, password_hash, role)
SELECT 'Sentry', $1, 'owner'
WHERE NOT EXISTS (SELECT 1 FROM app_users)`, hash)
	return err
}
