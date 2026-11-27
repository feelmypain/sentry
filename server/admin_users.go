package server

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/sidequestion"
	"golang.org/x/crypto/bcrypt"
)

// recordAdminAudit persists an administrative audit entry on a best-effort basis.
// It logs DB errors without aborting the completed mutation and skips safely when PG is nil.
func (s *Server) recordAdminAudit(r *http.Request, action, target string, detail map[string]any) {
	if s == nil || s.m == nil {
		return
	}
	pg := s.m.PG()
	if pg == nil {
		return
	}
	actor := usernameFrom(r)
	ip := clientIP(r)
	if err := pg.RecordAdminAudit(actor, action, target, detail, ip); err != nil {
		log.Printf("[admin-audit] record %s on %s by %s failed: %v", action, target, actor, err)
	}
}

type adminUserDTO struct {
	Username           string   `json:"username"`
	Role               string   `json:"role"`
	Enabled            bool     `json:"enabled"`
	Permissions        []string `json:"permissions"`
	LLMProfileID       *int64   `json:"llm_profile_id"`
	MaxConcurrentTasks int      `json:"max_concurrent_tasks"`
	Notes              string   `json:"notes"`
	CreatedAt          string   `json:"created_at"`
	UpdatedAt          string   `json:"updated_at"`
	LastLoginAt        *string  `json:"last_login_at"`
	WorkspacePath      string   `json:"workspace_path"`
	WorkspaceFiles     int      `json:"workspace_files"`
	WorkspaceBytes     int64    `json:"workspace_bytes"`
	TasksTotal         int      `json:"tasks_total"`
	TasksRunning       int      `json:"tasks_running"`
	TasksPaused        int      `json:"tasks_paused"`
	FindingsTotal      int      `json:"findings_total"`
	ConversationsTotal int      `json:"conversations_total"`
	TokensTotal        int64    `json:"tokens_total"`
}

type userTaskQuotaError struct {
	limit  int
	active int
}

func (e *userTaskQuotaError) Error() string {
	return fmt.Sprintf("concurrent task quota exceeded (%d/%d active tasks)", e.active, e.limit)
}

// taskOwnedByUser reports whether task t belongs to username/role.
// Legacy tasks with an empty owner belong to the built-in "Sentry" owner account.
func taskOwnedByUser(t *Task, username, role string) bool {
	if t == nil || username == "" {
		return false
	}
	owner := t.ownerName()
	if owner == username {
		return true
	}
	return owner == "" && role == "owner" && username == "Sentry"
}

// checkUserTaskQuota enforces AppUser.MaxConcurrentTasks (>0) on task creation
// and task resume. Returns *userTaskQuotaError when the user is at or over quota.
func (s *Server) checkUserTaskQuota(owner string, excludeTaskID string) error {
	if s == nil || s.m == nil || owner == "" {
		return nil
	}
	u, found, err := s.lookupUserLive(owner)
	if err != nil || !found || u == nil || u.MaxConcurrentTasks <= 0 {
		return nil
	}
	active := 0
	for _, task := range s.m.List() {
		if task.ID == excludeTaskID || !taskOwnedByUser(task, u.Username, u.Role) {
			continue
		}
		lc := task.lifecycleSnapshot()
		if lc.Paused || lc.Queued || isTerminalStatus(lc.Status) {
			continue
		}
		if s.engine != nil && s.engine.IsPaused(task.ID) {
			continue
		}
		active++
	}
	if active >= u.MaxConcurrentTasks {
		return &userTaskQuotaError{limit: u.MaxConcurrentTasks, active: active}
	}
	return nil
}

type userLiveTaskCounts struct {
	total   int
	running int
	paused  int
}

func (s *Server) liveTaskCountsForUser(tasks []*Task, username, role string) userLiveTaskCounts {
	var counts userLiveTaskCounts
	for _, t := range tasks {
		if !taskOwnedByUser(t, username, role) {
			continue
		}
		counts.total++
		status := s.resolvedTaskStatus(t)
		switch status {
		case "paused":
			counts.paused++
		case "running", "queued":
			counts.running++
		}
	}
	return counts
}

func (s *Server) buildAdminUserDTO(u db.AppUser, summary db.UserActivitySummary, allTasks []*Task) adminUserDTO {
	perms := u.Permissions
	if u.Role == "owner" {
		perms = db.AllPermissions()
	} else if perms == nil {
		perms = []string{}
	}
	var lastLogin *string
	if u.LastLoginAt != nil {
		ts := rfc3339(*u.LastLoginAt)
		lastLogin = &ts
	}
	wsRel := s.userWorkRelPath(u.Username, u.Role)
	wsAbs := s.userWorkDirForRoleNoCreate(u.Username, u.Role)
	files, totalBytes := wsDirStats(wsAbs)
	live := s.liveTaskCountsForUser(allTasks, u.Username, u.Role)
	tasksTotal := summary.TasksTotal
	if live.total > tasksTotal {
		tasksTotal = live.total
	}
	return adminUserDTO{
		Username:           u.Username,
		Role:               u.Role,
		Enabled:            u.Enabled,
		Permissions:        perms,
		LLMProfileID:       cloneInt64Ptr(u.LLMProfileID),
		MaxConcurrentTasks: u.MaxConcurrentTasks,
		Notes:              u.Notes,
		CreatedAt:          rfc3339(u.CreatedAt),
		UpdatedAt:          rfc3339(u.UpdatedAt),
		LastLoginAt:        lastLogin,
		WorkspacePath:      wsRel,
		WorkspaceFiles:     files,
		WorkspaceBytes:     totalBytes,
		TasksTotal:         tasksTotal,
		TasksRunning:       live.running,
		TasksPaused:        live.paused,
		FindingsTotal:      summary.FindingsTotal,
		ConversationsTotal: summary.ConversationsTotal,
		TokensTotal:        summary.TokensTotal,
	}
}

// pauseAllTasksForUser pauses every non-paused, non-terminal task owned by
// username/role and returns how many tasks were paused.
func (s *Server) pauseAllTasksForUser(username, role string) int {
	if s == nil || s.m == nil {
		return 0
	}
	paused := 0
	for _, t := range s.m.List() {
		if !taskOwnedByUser(t, username, role) {
			continue
		}
		lc := t.lifecycleSnapshot()
		if lc.Paused || isTerminalStatus(lc.Status) {
			continue
		}
		if _, err := s.applyTaskControl(t, "pause"); err == nil {
			paused++
		}
	}
	return paused
}

// GET /api/admin/users
func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	users, err := pg.ListUsersDetail()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list users failed: "+err.Error())
		return
	}
	summaries, err := pg.UserActivitySummaries()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user activity summaries failed: "+err.Error())
		return
	}
	allTasks := s.m.List()
	out := make([]adminUserDTO, 0, len(users))
	for _, u := range users {
		out = append(out, s.buildAdminUserDTO(u, summaries[u.Username], allTasks))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// POST /api/admin/users
func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Username           string   `json:"username"`
		Password           string   `json:"password"`
		Role               string   `json:"role"`
		Enabled            *bool    `json:"enabled"`
		Permissions        []string `json:"permissions"`
		LLMProfileID       *int64   `json:"llm_profile_id"`
		MaxConcurrentTasks int      `json:"max_concurrent_tasks"`
		Notes              string   `json:"notes"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed request")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) {
		writeErr(w, http.StatusBadRequest, "username must be 2-32 characters starting with a letter or digit (letters, digits, _, - only)")
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	req.Role = strings.TrimSpace(req.Role)
	if req.Role == "" {
		req.Role = "user"
	}
	if req.Role != "user" && req.Role != "owner" {
		writeErr(w, http.StatusBadRequest, "role must be user or owner")
		return
	}
	if req.Role == "owner" && !isOwner(r) {
		writeErr(w, http.StatusForbidden, "only an owner may create an owner account")
		return
	}
	if req.MaxConcurrentTasks < 0 {
		writeErr(w, http.StatusBadRequest, "max_concurrent_tasks must be >= 0")
		return
	}
	if req.LLMProfileID != nil {
		p, err := pg.ProfileByID(*req.LLMProfileID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "validate llm_profile_id failed: "+err.Error())
			return
		}
		if p == nil {
			writeErr(w, http.StatusBadRequest, "LLM profile does not exist")
			return
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var perms []string
	if req.Role == "owner" {
		perms = db.AllPermissions()
	} else if req.Permissions != nil {
		perms = db.NormalizePermissions(req.Permissions)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	created, err := pg.CreateUserFull(db.UserCreateInput{
		Username:           req.Username,
		PasswordHash:       string(hash),
		Role:               req.Role,
		Enabled:            enabled,
		Permissions:        perms,
		LLMProfileID:       req.LLMProfileID,
		MaxConcurrentTasks: req.MaxConcurrentTasks,
		Notes:              req.Notes,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "create user failed: "+err.Error())
		return
	}
	if !created {
		writeErr(w, http.StatusConflict, "user already exists")
		return
	}
	if req.Role != "owner" {
		_ = s.userWorkDirForRole(req.Username, req.Role)
	}
	s.invalidateUserCache(req.Username)
	u, err := pg.GetUser(req.Username)
	if err != nil || u == nil {
		writeErr(w, http.StatusInternalServerError, "failed to load created user")
		return
	}
	s.recordAdminAudit(r, "user.create", u.Username, map[string]any{
		"role":              u.Role,
		"enabled":           u.Enabled,
		"permissions_count": len(u.Permissions),
	})
	dto := s.buildAdminUserDTO(*u, db.UserActivitySummary{Username: u.Username}, s.m.List())
	writeJSON(w, http.StatusCreated, map[string]any{"user": dto})
}

// PATCH /api/admin/users/{username}
func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	if targetName == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return
	}
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	var req struct {
		Role               *string   `json:"role"`
		Enabled            *bool     `json:"enabled"`
		Permissions        *[]string `json:"permissions"`
		LLMProfileID       *int64    `json:"llm_profile_id"`
		SetLLMProfile      bool      `json:"set_llm_profile"`
		MaxConcurrentTasks *int      `json:"max_concurrent_tasks"`
		Notes              *string   `json:"notes"`
		Password           *string   `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed request")
		return
	}

	caller := usernameFrom(r)
	callerIsOwner := isOwner(r)

	// Only an owner caller may modify an owner target or grant the owner role.
	if target.Role == "owner" && !callerIsOwner {
		writeErr(w, http.StatusForbidden, "only an owner may modify an owner account")
		return
	}
	if req.Role != nil {
		trimmed := strings.TrimSpace(*req.Role)
		req.Role = &trimmed
		if trimmed != "owner" && trimmed != "user" {
			writeErr(w, http.StatusBadRequest, "role must be user or owner")
			return
		}
		if trimmed == "owner" && !callerIsOwner {
			writeErr(w, http.StatusForbidden, "only an owner may grant the owner role")
			return
		}
	}

	// Self-protection guards.
	if caller == target.Username {
		if req.Enabled != nil && !*req.Enabled {
			writeErr(w, http.StatusBadRequest, "cannot disable your own account")
			return
		}
		if req.Role != nil && target.Role == "owner" && *req.Role != "owner" {
			writeErr(w, http.StatusBadRequest, "cannot demote your own account")
			return
		}
		effRole := target.Role
		if req.Role != nil {
			effRole = *req.Role
		}
		if req.Permissions != nil && effRole != "owner" {
			norm := db.NormalizePermissions(*req.Permissions)
			if !slices.Contains(norm, db.PermUsersManage) {
				writeErr(w, http.StatusBadRequest, "cannot remove users:manage from your own account")
				return
			}
		}
	}

	// Last enabled owner guard.
	disablingOwner := target.Role == "owner" && target.Enabled &&
		((req.Enabled != nil && !*req.Enabled) || (req.Role != nil && *req.Role != "owner"))
	if disablingOwner {
		cnt, err := pg.CountEnabledOwners()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "count enabled owners failed: "+err.Error())
			return
		}
		if cnt <= 1 {
			writeErr(w, http.StatusBadRequest, "cannot disable or demote the last enabled owner")
			return
		}
	}

	if req.MaxConcurrentTasks != nil && *req.MaxConcurrentTasks < 0 {
		writeErr(w, http.StatusBadRequest, "max_concurrent_tasks must be >= 0")
		return
	}

	setLLM := req.SetLLMProfile || req.LLMProfileID != nil
	if setLLM && req.LLMProfileID != nil {
		p, err := pg.ProfileByID(*req.LLMProfileID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "validate llm_profile_id failed: "+err.Error())
			return
		}
		if p == nil {
			writeErr(w, http.StatusBadRequest, "LLM profile does not exist")
			return
		}
	}

	var passwordHash *string
	if req.Password != nil && *req.Password != "" {
		if msg := validatePassword(*req.Password); msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		h, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to hash password")
			return
		}
		hs := string(h)
		passwordHash = &hs
	}

	patch := db.UserUpdatePatch{
		Role:               req.Role,
		Enabled:            req.Enabled,
		SetLLMProfile:      setLLM,
		LLMProfileID:       req.LLMProfileID,
		MaxConcurrentTasks: req.MaxConcurrentTasks,
		Notes:              req.Notes,
		PasswordHash:       passwordHash,
	}
	effRole := target.Role
	if req.Role != nil {
		effRole = *req.Role
	}
	if req.Permissions != nil {
		var p []string
		if effRole == "owner" {
			p = db.AllPermissions()
		} else {
			p = db.NormalizePermissions(*req.Permissions)
		}
		patch.Permissions = &p
	} else if req.Role != nil && *req.Role == "owner" {
		all := db.AllPermissions()
		patch.Permissions = &all
	} else if req.Role != nil && target.Role == "owner" && *req.Role == "user" {
		def := db.DefaultUserPermissions()
		patch.Permissions = &def
	}

	updated, err := pg.UpdateUser(targetName, patch)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "update user failed: "+err.Error())
		return
	}
	if passwordHash != nil && targetName == "Sentry" {
		if err := pg.SetSetting(authPassKey, *passwordHash); err != nil {
			log.Printf("[admin-users] sync legacy password setting: %v", err)
		}
	}
	if updated.Role != "owner" {
		_ = s.userWorkDirForRole(updated.Username, updated.Role)
	}
	s.invalidateUserCache(targetName)

	// Automatically pause running tasks when disabling a user account.
	if req.Enabled != nil && !*req.Enabled {
		s.pauseAllTasksForUser(updated.Username, updated.Role)
	}
	if setLLM {
		go s.reconcileConcurrency()
	}

	changed := map[string]any{}
	if req.Role != nil {
		changed["role"] = updated.Role
	}
	if req.Enabled != nil {
		changed["enabled"] = updated.Enabled
	}
	if patch.Permissions != nil {
		changed["permissions_count"] = len(updated.Permissions)
	}
	if setLLM {
		changed["llm_profile_id"] = updated.LLMProfileID
	}
	if req.MaxConcurrentTasks != nil {
		changed["max_concurrent_tasks"] = updated.MaxConcurrentTasks
	}
	if req.Notes != nil {
		changed["notes_updated"] = true
	}
	if passwordHash != nil {
		changed["password_reset"] = true
	}
	s.recordAdminAudit(r, "user.update", updated.Username, changed)
	if passwordHash != nil {
		s.recordAdminAudit(r, "user.password_reset", updated.Username, map[string]any{
			"token_version": updated.TokenVersion,
		})
	}

	summaries, _ := pg.UserActivitySummaries()
	dto := s.buildAdminUserDTO(*updated, summaries[updated.Username], s.m.List())
	writeJSON(w, http.StatusOK, map[string]any{"user": dto})
}

// DELETE /api/admin/users/{username}?delete_workspace=true|false&delete_tasks=true|false
func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	if targetName == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return
	}
	caller := usernameFrom(r)
	if targetName == caller {
		writeErr(w, http.StatusBadRequest, "cannot delete your own account")
		return
	}
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if target.Role == "owner" && !isOwner(r) {
		writeErr(w, http.StatusForbidden, "only an owner may delete an owner account")
		return
	}
	if target.Role == "owner" && target.Enabled {
		cnt, err := pg.CountEnabledOwners()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "count enabled owners failed: "+err.Error())
			return
		}
		if cnt <= 1 {
			writeErr(w, http.StatusBadRequest, "cannot delete the last enabled owner")
			return
		}
	}

	deleteWorkspace := r.URL.Query().Get("delete_workspace") == "true"
	deleteTasks := r.URL.Query().Get("delete_tasks") == "true"

	// Pause all active tasks owned by the user first.
	s.pauseAllTasksForUser(target.Username, target.Role)

	if deleteTasks {
		for _, t := range s.m.List() {
			if !taskOwnedByUser(t, target.Username, target.Role) {
				continue
			}
			_, _, delErr := s.deleteTaskWithBarrier(r.Context(), t.ID, DeleteTaskOptions{
				DeleteFiles:      true,
				DeleteFindings:   true,
				DeleteLLMRecords: true,
			})
			if delErr != nil {
				var committed *taskDeleteCommittedError
				if !errors.As(delErr, &committed) {
					log.Printf("[admin-users] delete task %s for user %s failed: %v", t.ID, target.Username, delErr)
				}
			}
		}
		if convs, err := pg.ListConversationsForOwner(target.Username); err == nil && len(convs) > 0 {
			ids := make([]int64, 0, len(convs))
			for _, c := range convs {
				s.cancelConversation(c.ID)
				s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == c.ID })
				ids = append(ids, c.ID)
			}
			if _, err := pg.DeleteConversations(ids); err != nil {
				log.Printf("[admin-users] delete conversations for user %s failed: %v", target.Username, err)
			}
		}
	} else {
		if err := pg.ReassignUserResources(target.Username, caller); err != nil {
			writeErr(w, http.StatusInternalServerError, "reassign user resources failed: "+err.Error())
			return
		}
		for _, t := range s.m.List() {
			if t.ownerName() == target.Username {
				t.setOwner(caller)
			}
		}
	}

	if deleteWorkspace && target.Role != "owner" && validUsername(target.Username) {
		root := filepath.Clean(s.m.dir)
		usersDir := filepath.Join(root, "users")
		wsDir := filepath.Join(usersDir, strings.ToLower(target.Username))
		if wsDir != root && wsDir != usersDir && isWithinDir(wsDir, usersDir) {
			if err := os.RemoveAll(wsDir); err != nil {
				log.Printf("[admin-users] remove workspace %s: %v", wsDir, err)
			}
		}
	}

	if _, err := pg.DeleteUser(target.Username); err != nil {
		writeErr(w, http.StatusInternalServerError, "delete user failed: "+err.Error())
		return
	}
	s.invalidateUserCache(target.Username)
	s.recordAdminAudit(r, "user.delete", target.Username, map[string]any{
		"delete_workspace": deleteWorkspace,
		"delete_tasks":     deleteTasks,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GET /api/admin/users/{username}/activity
func (s *Server) adminUserActivity(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}

	summaries, _ := pg.UserActivitySummaries()
	allTasks := s.m.List()
	userDTO := s.buildAdminUserDTO(*target, summaries[target.Username], allTasks)

	// Tasks (exact same DTO shape as GET /api/tasks).
	metrics, _ := pg.TaskListMetricsAll()
	archiveBlockers, _ := pg.TaskArchiveBlockers()
	taskDTOs := []TaskDTO{}
	for _, t := range allTasks {
		if !taskOwnedByUser(t, target.Username, target.Role) {
			continue
		}
		dto := taskDTO(t, s.resolvedTaskStatus(t))
		applyTaskArchiveBlocker(&dto, archiveBlockers)
		metric := metrics[t.ExpID]
		dto.Tokens = tokenTotalDTO(metric.Tokens)
		dto.LastActivity = metric.LastActivity
		if live := s.engine.LastActivity(t.ID); live > dto.LastActivity {
			dto.LastActivity = live
		}
		dto.GoalsTotal = metric.Goals.Total
		dto.GoalsMet = metric.Goals.Met
		dto.InFlight = metric.RunningIntents
		dto.Findings = FindingSeverityDTO{
			Critical: metric.Findings.Critical,
			High:     metric.Findings.High,
			Medium:   metric.Findings.Medium,
			Low:      metric.Findings.Low,
		}
		taskDTOs = append(taskDTOs, dto)
	}

	// Findings.
	findingDTOs := []FindingDTO{}
	if fs, err := pg.ListFindingsForOwner(target.Username, 200); err == nil && len(fs) > 0 {
		assets := s.resolveFindingAssets(fs)
		findingDTOs = make([]FindingDTO, 0, len(fs))
		for _, f := range fs {
			findingDTOs = append(findingDTOs, findingFromDB(f, assets))
		}
	}

	// Conversations with live running state.
	convItems := []conversationListItem{}
	if cs, err := pg.ListConversationsForOwner(target.Username); err == nil && len(cs) > 0 {
		convItems = make([]conversationListItem, 0, len(cs))
		s.chatMu.Lock()
		for _, c := range cs {
			convItems = append(convItems, conversationListItem{
				Conversation: c,
				Running:      s.chatBusy[s.convBusyKey(c.ID)],
			})
		}
		s.chatMu.Unlock()
	}

	wsRel := s.userWorkRelPath(target.Username, target.Role)
	wsAbs := s.userWorkDirForRoleNoCreate(target.Username, target.Role)
	files, totalBytes := wsDirStats(wsAbs)
	entries := wsListEntries(wsAbs, 200)

	writeJSON(w, http.StatusOK, map[string]any{
		"user":          userDTO,
		"tasks":         taskDTOs,
		"findings":      findingDTOs,
		"conversations": convItems,
		"workspace": map[string]any{
			"path":    wsRel,
			"files":   files,
			"bytes":   totalBytes,
			"entries": entries,
		},
	})
}

// POST /api/admin/users/{username}/tasks/{id}/control
func (s *Server) adminControlUserTask(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	taskID, ok := canonicalTaskID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	t, exists := s.m.Task(taskID)
	if !exists || !taskOwnedByUser(t, target.Username, target.Role) {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" {
		writeErr(w, http.StatusBadRequest, "action must be pause|resume")
		return
	}
	result, err := s.applyTaskControl(t, req.Action)
	if err != nil {
		var quotaErr *userTaskQuotaError
		if errors.As(err, &quotaErr) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.recordAdminAudit(r, "user.task_control", target.Username, map[string]any{
		"task_id": taskID,
		"action":  req.Action,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status": result.Status,
		"queued": result.Queued,
	})
}

// POST /api/admin/users/{username}/tasks/pause-all
func (s *Server) adminPauseAllUserTasks(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	paused := s.pauseAllTasksForUser(target.Username, target.Role)
	s.recordAdminAudit(r, "user.tasks_pause_all", target.Username, map[string]any{
		"paused": paused,
	})
	writeJSON(w, http.StatusOK, map[string]any{"paused": paused})
}

// DELETE /api/admin/users/{username}/workspace
func (s *Server) adminClearUserWorkspace(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if target.Role == "owner" {
		writeErr(w, http.StatusBadRequest, "cannot clear owner root workspace")
		return
	}
	if !validUsername(target.Username) {
		writeErr(w, http.StatusBadRequest, "invalid username")
		return
	}
	root := filepath.Clean(s.m.dir)
	usersDir := filepath.Join(root, "users")
	wsAbs := filepath.Join(usersDir, strings.ToLower(target.Username))
	if wsAbs == root || wsAbs == usersDir || !isWithinDir(wsAbs, usersDir) {
		writeErr(w, http.StatusBadRequest, "invalid workspace path")
		return
	}
	if ents, err := os.ReadDir(wsAbs); err == nil {
		for _, e := range ents {
			if err := os.RemoveAll(filepath.Join(wsAbs, e.Name())); err != nil {
				writeErr(w, http.StatusInternalServerError, "clear workspace failed: "+err.Error())
				return
			}
		}
	} else if !os.IsNotExist(err) {
		writeErr(w, http.StatusInternalServerError, "read workspace failed: "+err.Error())
		return
	}
	if err := os.MkdirAll(wsAbs, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "recreate workspace directory failed: "+err.Error())
		return
	}
	s.recordAdminAudit(r, "user.workspace_clear", target.Username, map[string]any{})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// POST /api/admin/users/{username}/revoke-sessions
func (s *Server) adminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	targetName := strings.TrimSpace(r.PathValue("username"))
	if targetName == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return
	}
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if target.Role == "owner" && !isOwner(r) {
		writeErr(w, http.StatusForbidden, "only an owner may revoke sessions of an owner account")
		return
	}
	tv, err := pg.BumpUserTokenVersion(target.Username)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "revoke sessions failed: "+err.Error())
		return
	}
	s.invalidateUserCache(target.Username)
	s.recordAdminAudit(r, "user.revoke_sessions", target.Username, map[string]any{
		"token_version": tv,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"token_version": tv,
	})
}

// GET /api/admin/audit
func (s *Server) adminAuditLogs(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	items, total, err := pg.ListAdminAudit(db.AdminAuditFilter{
		Actor:  q.Get("actor"),
		Target: q.Get("target"),
		Action: q.Get("action"),
		Query:  q.Get("q"),
		Limit:  atoiDefault(q.Get("limit"), 0),
		Offset: atoiDefault(q.Get("offset"), 0),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list admin audit failed: "+err.Error())
		return
	}
	if items == nil {
		items = []db.AdminAuditLog{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func authorizeAdminWorkspaceTarget(w http.ResponseWriter, r *http.Request, target *db.AppUser) bool {
	if target == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return false
	}
	if target.Role == "owner" && !isOwner(r) {
		writeErr(w, http.StatusForbidden, "only an owner may inspect an owner workspace")
		return false
	}
	return true
}

func (s *Server) resolveAdminUserWorkspaceBase(w http.ResponseWriter, r *http.Request, username string) (string, bool) {
	pg := s.pg(w)
	if pg == nil {
		return "", false
	}
	targetName := strings.TrimSpace(username)
	if targetName == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return "", false
	}
	target, err := pg.GetUser(targetName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load user failed: "+err.Error())
		return "", false
	}
	if !authorizeAdminWorkspaceTarget(w, r, target) {
		return "", false
	}
	base := s.userWorkDirForRoleNoCreate(target.Username, target.Role)
	if base == "" {
		writeErr(w, http.StatusBadRequest, "invalid workspace path")
		return "", false
	}
	return base, true
}

func serveAdminWorkspaceList(w http.ResponseWriter, base, rel string) {
	abs, ok := wsResolveInBase(base, rel)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}
	relPath := wsRelInBase(base, abs)
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) && relPath == "" {
			writeJSON(w, http.StatusOK, map[string]any{"path": "", "entries": []wsEntry{}})
			return
		}
		writeErr(w, http.StatusNotFound, "path does not exist")
		return
	}
	if !fi.IsDir() {
		writeErr(w, http.StatusBadRequest, "not a directory")
		return
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries := make([]wsEntry, 0, len(ents))
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		entries = append(entries, wsEntry{
			Name:  e.Name(),
			Path:  wsRelInBase(base, filepath.Join(abs, e.Name())),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    relPath,
		"entries": entries,
	})
}

func serveAdminWorkspaceRead(w http.ResponseWriter, base, rel string) {
	abs, ok := wsResolveInBase(base, rel)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file does not exist")
		return
	}
	if fi.IsDir() {
		writeErr(w, http.StatusBadRequest, "path is a directory and cannot be read as a file")
		return
	}
	relPath := wsRelInBase(base, abs)
	if fi.Size() > maxWorkspaceRead {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":      relPath,
			"size":      fi.Size(),
			"content":   "",
			"too_large": true,
		})
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":    relPath,
			"size":    fi.Size(),
			"content": "",
			"binary":  true,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    relPath,
		"size":    fi.Size(),
		"content": string(data),
	})
}

func serveAdminWorkspaceDownload(w http.ResponseWriter, r *http.Request, base, rel string) {
	abs, ok := wsResolveInBase(base, rel)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "file does not exist")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fi.IsDir() {
		writeErr(w, http.StatusBadRequest, "path is a directory and cannot be downloaded")
		return
	}
	name := filepath.Base(abs)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(name)+"\"; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// GET /api/admin/users/{username}/workspace/list?path=<rel>
func (s *Server) adminUserWorkspaceList(w http.ResponseWriter, r *http.Request) {
	base, ok := s.resolveAdminUserWorkspaceBase(w, r, r.PathValue("username"))
	if !ok {
		return
	}
	serveAdminWorkspaceList(w, base, r.URL.Query().Get("path"))
}

// GET /api/admin/users/{username}/workspace/read?path=<rel>
func (s *Server) adminUserWorkspaceRead(w http.ResponseWriter, r *http.Request) {
	base, ok := s.resolveAdminUserWorkspaceBase(w, r, r.PathValue("username"))
	if !ok {
		return
	}
	serveAdminWorkspaceRead(w, base, r.URL.Query().Get("path"))
}

// GET /api/admin/users/{username}/workspace/download?path=<rel>
func (s *Server) adminUserWorkspaceDownload(w http.ResponseWriter, r *http.Request) {
	base, ok := s.resolveAdminUserWorkspaceBase(w, r, r.PathValue("username"))
	if !ok {
		return
	}
	serveAdminWorkspaceDownload(w, r, base, r.URL.Query().Get("path"))
}
