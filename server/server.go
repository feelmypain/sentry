package server

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"

	"github.com/feelmypain/sentry/agent"
	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/egress"
	"github.com/feelmypain/sentry/llmpool"
	"github.com/Autumn-27/norma/llm"
)

// BuildVersion is the backend application version, injected from cmd/sentry at
// startup (which in turn gets it from -ldflags "-X main.version=<tag>").
// Defaults to "dev" for local builds. Exposed to the frontend via GET /api/health.
var BuildVersion = "dev"

// Server exposes the Sentry backend over a JSON HTTP API for the shadcn/ui
// frontend.
type Server struct {
	m      *Manager
	engine *Engine
	ctx    context.Context

	skillDir     string // root directory for skill subdirectories
	jwtKey       []byte // HS256 signing key loaded from / generated into dataDir/jwt.key
	scrubSecrets bool   // drop startup secret env vars once read (binary only)
	readyPG      readyCache

	// Test-only seams for pgListModels SSRF checks (zero/nil in production).
	allowLoopbackModels bool
	modelLookupIP       func(ctx context.Context, host string) ([]netip.Addr, error)
	modelDialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	modelRootCAs        *x509.CertPool

	// Short-TTL (5s) cache of live app_users rows for auth & per-user LLM lookup.
	userCacheMu sync.RWMutex
	userCache   map[string]cachedUser

	loginLimiterOnce sync.Once
	loginLimiter     *loginLimiter

	// concMu serializes concurrency-cap decisions (admission + reconcile) so a
	// scheduler tick and an HTTP settings change / task creation can't both count
	// free slots off the same snapshot and over-promote past the limit.
	concMu sync.Mutex

	cfgMu     sync.Mutex
	chatAgent *agent.ChatAgent // conversational runner for the chat page; nil w/o LLM
	// llmProv is the fully-decorated global provider (recorder + failover chain)
	// installed by applyLLM. Task routers use it after an explicit chain is cleared.
	llmProv            llm.Provider
	llmDirect          llm.Provider // concrete global provider, before any failover pool
	llmCfg             agent.Config // current LLM config (key not exposed)
	llmHealthProfileID int64        // llm_profiles.id backing llmProv (0 when from env)
	llmOn              bool
	llmProf            string // active LLM profile name (for llmrec tagging)

	// chatBusy guards the per-task main-agent run: the chat handler launches the
	// agent on the server's background ctx (not the request ctx) and returns
	// immediately, so a page reload / proxy timeout can't abort a live run. This
	// map serializes turns per task — one main-agent run at a time per task, so
	// concurrent messages don't corrupt the shared exp<id>-main transcript.
	chatMu   sync.Mutex
	chatBusy map[string]bool
	// chatCancel holds the cancel func for each in-flight conversation run (keyed by
	// convBusyKey), so a manual stop can abort JUST that session's agent run. Set/
	// cleared alongside chatBusy under chatMu. Aborting a run does NOT touch the P3
	// trigger queue — the drain goroutine simply proceeds to the next queued fire.
	chatCancel map[string]context.CancelCauseFunc

	// triggerQ buffers P3 trigger fires PER AGENT. A per-agent "pump" launches runs up
	// to a concurrency limit derived from the agent's policy: serial → limit 1 (+ optional
	// merge); parallel → limit = trigger_max_parallel (0=∞), no merge. triggerActive
	// counts in-flight runs per agent (replaces a boolean drain flag); a run's
	// completion decrements it and re-pumps to fill the freed slot. triggerCfg caches
	// the agent's last-read policy so the pump never queries the DB while holding queueMu.
	// Distinct agents always run concurrently. Queue is in-memory (matches chatBusy); a
	// restart drops pending fires — the scheduler re-fires from watermarks next tick.
	queueMu       sync.Mutex
	triggerQ      map[string][]triggeredRun
	triggerActive map[string]int
	triggerCfg    map[string]triggerBehavior

	// profChatAgents caches a per-profile ChatAgent (chat page), keyed by profile id.
	// Built lazily on first use; invalidated when any profile is saved/activated/deleted
	// so edits take effect.
	profMu         sync.Mutex
	profChatAgents map[int64]*agent.ChatAgent // per-profile ChatAgent cache (chat page)

	// provByProfile caches ONE provider per LLM profile id so every agent bound or
	// pinned to the same profile shares a single provider instance — hence one rate
	// limiter. applyLLM also resolves the persisted global-active profile through this
	// cache, so global fallback and task chains do not accidentally double the
	// configured request rate. Cleared on profile edits, then repopulated by active reapply.
	provCacheMu   sync.Mutex
	provByProfile map[int64]*provEntry
	provCacheGen  uint64

	// llmHealth is the process-wide circuit-breaker state for LLM failover.
	// It deliberately lives OUTSIDE the provider caches: rebuilding the chain
	// (saving an unrelated profile, flipping a setting) must not erase what we
	// learned about which backends are out of credit / rate-limited.
	llmHealth *llmpool.Registry

	// Explicit task chains use one task-scoped dynamic provider shared by goals,
	// planner, workers, and the main agent. Bundles are stable; their runtime reads
	// the persisted current profile at every new LLM call.
	taskAgentMu sync.Mutex
	taskAgents  map[string]*taskAgentBundle

	// Cold task archives run through one persistent FIFO worker. The buffered wake
	// channel coalesces enqueue bursts; the database remains the source of truth.
	archiveWake chan struct{}
	archiveWG   sync.WaitGroup
	side        *sideQuestionState
}

// provEntry is a cached provider + its config for one LLM profile id.
type provEntry struct {
	prov llm.Provider
	cfg  agent.Config
}

// triggeredRun is one queued P3 trigger fire awaiting its turn for an agent.
// taskID + mergeable let the drainer coalesce several event triggers (finding/goal)
// from the SAME task into one conversation before it starts (interval fires don't merge).
type triggeredRun struct {
	agentKey  string
	title     string
	message   string // event body (trigger message + tool/input/output etc.); excludes the task description/goal header
	taskID    int64  // source task for finding/goal triggers; 0 for interval/none
	taskDesc  string // task description (task-level, identical within a task); rendered only once when merged
	taskGoal  string // task goal (task-level, identical within a task); rendered only once when merged
	mergeable bool   // true for finding/goal event triggers (merge by taskID)
}

func (s *Server) getLoginLimiter() *loginLimiter {
	if s == nil {
		return nil
	}
	s.loginLimiterOnce.Do(func() {
		if s.loginLimiter == nil {
			s.loginLimiter = newLoginLimiter()
		}
	})
	return s.loginLimiter
}

func New(ctx context.Context, m *Manager, skillDir string, dataDir string, keyDir string, opts ...Option) *Server {
	key, err := loadOrCreateJWTKey(keyDir, dataDir)
	if err != nil {
		log.Fatalf("[auth] JWT key: %v", err)
	}
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx, skillDir: skillDir, jwtKey: key,
		userCache:    map[string]cachedUser{},
		loginLimiter: newLoginLimiter(),
		chatBusy:     map[string]bool{},
		chatCancel: map[string]context.CancelCauseFunc{}, triggerQ: map[string][]triggeredRun{},
		triggerActive: map[string]int{}, triggerCfg: map[string]triggerBehavior{},
		profChatAgents: map[int64]*agent.ChatAgent{},
		provByProfile:  map[int64]*provEntry{}, llmHealth: newLLMHealthRegistry(m.pg),
		taskAgents: map[string]*taskAgentBundle{}, archiveWake: make(chan struct{}, 1)}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.initSideQuestions()
	// Evict per-task agent bundles and planner/compactor state whenever a task stops.
	s.engine.SetOnStopTask(func(taskID string, expID int64) {
		s.taskAgentMu.Lock()
		bundle := s.taskAgents[taskID]
		delete(s.taskAgents, taskID)
		s.taskAgentMu.Unlock()
		if bundle != nil && bundle.pl != nil && expID > 0 {
			bundle.pl.ForgetTask(expID)
		}
	})
	// Circuit-breaker threshold/cooldown are hot parameters on the failure path; push the global retry policy to the Registry once at startup,
	// then again on every policy save (saveLLMRetryPolicy).
	s.applyRetryPolicy()
	// Every task uses a stable task router. An empty explicit chain is resolved by
	// that router through Agent bindings and then the global provider, so adding a
	// first chain to a running task takes effect on its very next LLM call.
	s.engine.SetAuthoritativeAgentResolver(func(t *Task) (*agent.Planner, *agent.Worker) {
		if !s.taskRuntimeAvailable(t, "planner", "worker") {
			return nil, nil
		}
		b := s.agentsForTask(t)
		return b.pl, b.wk
	})
	// Global readiness (Ready()/llm_configured): a global active LLM provider is
	// installed. Task-level runnability is separate (ReadyFor → the resolver above).
	s.engine.SetReadiness(func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()
		return s.llmOn
	})
	// Wire DB-stored prompt templates into the agents (new design §3.3 / §5a). With no
	// override row, agents keep their built-in defaults — behavior is unchanged.
	if m.pg != nil {
		agent.PromptOverride = func(key string) (string, bool) {
			a, err := cachedAgentByKey(m.pg, key)
			if err != nil || a == nil {
				return "", false
			}
			t, err := cachedCurrentPrompt(m.pg, a.ID)
			if err != nil || t == "" {
				return "", false
			}
			return t, true
		}
		// Wire DB-stored wrap-up (settlement) prompts. Empty column → built-in default.
		agent.WrapupOverride = func(key string) (string, bool) {
			a, err := cachedAgentByKey(m.pg, key)
			if err != nil || a == nil || a.WrapupPrompt == "" {
				return "", false
			}
			return a.WrapupPrompt, true
		}
		// Wire DB-stored wrap-up turn budgets. 0 / missing → built-in per-agent default.
		agent.WrapupMaxTurnsOverride = func(key string) (int, bool) {
			a, err := cachedAgentByKey(m.pg, key)
			if err != nil || a == nil || a.WrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.WrapupMaxTurns, true
		}
		// Wire DB-stored TASK-TIMEOUT wrap-up prompt/turns (worker/planner). Empty/0 → default.
		agent.WrapupTaskTimeoutOverride = func(key string) (string, bool) {
			a, err := cachedAgentByKey(m.pg, key)
			if err != nil || a == nil || a.TaskTimeoutWrapupPrompt == "" {
				return "", false
			}
			return a.TaskTimeoutWrapupPrompt, true
		}
		agent.WrapupTaskTimeoutTurnsOverride = func(key string) (int, bool) {
			a, err := cachedAgentByKey(m.pg, key)
			if err != nil || a == nil || a.TaskTimeoutWrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.TaskTimeoutWrapupMaxTurns, true
		}
		wireAgentAugment(m.pg, s.skillDir, s.hostTools) // wire visible skills/MCP + traffic/orchestration host tools into the agent toolset
		domainReg := buildDomainReg(m.Assets(), m.pg)
		wireTools(m.pg, domainReg) // built-in tool table: per-agent filtering + description/schema overrides + default injection
		seedPrompts(m.pg)          // seed built-in agents' default prompt bodies into agent_prompts (only when empty)
		s.seedOrchestrationTools() // P2: seed cross-task orchestration tools into the tools table (bindable per agent)
		if err := s.seedFindingRetester(); err != nil {
			log.Printf("[retester] seed: %v", err)
		}
		go s.evidenceStore().RunGC(s.ctx)
		s.seedPythonInterpreter()     // custom script tools: detect the python interpreter at startup and store it (only when empty)
		go newScheduler(s).Run(s.ctx) // P3 trigger scheduling (schedule/finding/goal events), custom agents only
		// Vulnerability IM push delivery engine. Runs alongside the Scheduler but independently: push needs near-real-time latency (3s),
		// unlike the business cadence of triggers, and failures stay isolated — a stuck push must not affect agent triggers.
		go newNotifier(s).Run(s.ctx)
		logSink.SetDB(ctx, m.pg) // restore last 100 log rows and enable async persistence
		if err := egress.SetProfile(startupNoiseProfile(m.pg)); err != nil {
			log.Printf("[egress] apply startup noise profile: %v", err)
		}
	}
	// precedence: persisted DB config > env.
	if cfg, ok := s.loadLLMConfig(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] saved LLM config init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from DB: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else if cfg, ok := agent.FromEnv(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] env provider init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from env: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else {
		log.Printf("[engine] no LLM provider configured — engine idle until set via /api/llm or env")
	}
	// Startup env readers (NewManager for SENTRY_PG_DSN, agent.FromEnv for LLM
	// keys/proxy) have now completed. Scrub secret env vars before spawning
	// MCP stdio subprocesses or restoring worker loops that execute shells.
	if s.scrubSecrets {
		ScrubSecretEnv()
	}
	if m.pg != nil {
		// Fill the tool cache for any enabled MCP that has none yet (notably the
		// seeded browser MCP on first run). Async so it never blocks startup.
		go s.discoverEmptyMCPsOnStartup()
	}
	s.restoreTaskRuntimes()
	go s.reconcileConcurrency()
	s.startTaskArchiveWorker()
	s.wireInterceptReviewer() // LLM fallback approval: commands that match no interception rule are judged by the model
	return s
}

// Shutdown waits for background archive workers to finish, bounded by ctx.
func (s *Server) Shutdown(ctx context.Context) {
	if s == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		s.archiveWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Restored deadline and worker loops must inherit the same context as new tasks,
// including the side-question checkpoint publisher installed during startup.
func (s *Server) restoreTaskRuntimes() {
	m := s.m
	// reload tasks persisted on disk so the task list survives a restart, and
	// restore persisted paused state (so a task paused before restart stays paused).
	for _, t := range m.LoadExisting() {
		lifecycle := t.lifecycleSnapshot()
		// clear stale 'running' intents from a prior crash/restart (no live worker
		// owns them) so they re-claim instead of spinning forever in the UI.
		if n, _ := t.Store.ResetRunningIntents(); n > 0 {
			log.Printf("[engine] task %s reset %d stale running intents to open", t.ID, n)
		}
		if lifecycle.Paused {
			s.engine.Pause(t.ID, agent.AbortPausedOnReload)
		}
		// Task-level timeout: start a deadline coordinator for every non-terminal task with a timeout, independent of the planner/worker
		// loop — inactive tasks still get wrapped up on time after a restart (if the deadline has passed, wrap-up starts immediately).
		if !isTerminalStatus(lifecycle.Status) {
			s.engine.startDeadlineCoordinator(s.ctx, t)
		}
	}
	// Restore every task that had already been admitted before shutdown. Starting
	// only the active UI task left other non-queued tasks counted as concurrency
	// occupants without live loops, which could permanently block the persistent
	// FIFO. Paused loops remain idle; queued tasks are admitted below as slots allow.
	for _, t := range m.List() {
		lifecycle := t.lifecycleSnapshot()
		if !lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			s.engine.Run(s.ctx, t)
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerSideRoutes(mux)

	// Auth routes — exempt from JWT check (handled in requireAuth; authenticated routes call authenticateRequest directly)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("GET /api/auth/me", s.authMe)
	mux.HandleFunc("POST /api/auth/init", s.authInit)
	mux.HandleFunc("POST /api/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/auth/change-password", s.authChangePassword)
	mux.HandleFunc("POST /api/auth/users", s.authCreateUser)
	mux.HandleFunc("GET /api/auth/users", s.authListUsers)

	// Admin user management routes
	mux.HandleFunc("GET /api/admin/users", s.requirePerm(db.PermUsersManage, s.adminListUsers))
	mux.HandleFunc("POST /api/admin/users", s.requirePerm(db.PermUsersManage, s.adminCreateUser))
	mux.HandleFunc("PATCH /api/admin/users/{username}", s.requirePerm(db.PermUsersManage, s.adminUpdateUser))
	mux.HandleFunc("DELETE /api/admin/users/{username}", s.requirePerm(db.PermUsersManage, s.adminDeleteUser))
	mux.HandleFunc("POST /api/admin/users/{username}/revoke-sessions", s.requirePerm(db.PermUsersManage, s.adminRevokeUserSessions))
	mux.HandleFunc("GET /api/admin/users/{username}/activity", s.requirePerm(db.PermUsersManage, s.adminUserActivity))
	mux.HandleFunc("POST /api/admin/users/{username}/tasks/{id}/control", s.requirePerm(db.PermUsersManage, s.adminControlUserTask))
	mux.HandleFunc("POST /api/admin/users/{username}/tasks/pause-all", s.requirePerm(db.PermUsersManage, s.adminPauseAllUserTasks))
	mux.HandleFunc("DELETE /api/admin/users/{username}/workspace", s.requirePerm(db.PermUsersManage, s.adminClearUserWorkspace))
	mux.HandleFunc("GET /api/admin/users/{username}/workspace/list", s.requirePerm(db.PermUsersManage, s.adminUserWorkspaceList))
	mux.HandleFunc("GET /api/admin/users/{username}/workspace/read", s.requirePerm(db.PermUsersManage, s.adminUserWorkspaceRead))
	mux.HandleFunc("GET /api/admin/users/{username}/workspace/download", s.requirePerm(db.PermUsersManage, s.adminUserWorkspaceDownload))
	mux.HandleFunc("GET /api/admin/audit", s.requirePerm(db.PermUsersManage, s.adminAuditLogs))

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/ready", s.ready)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/logs", s.requirePerm(db.PermLogsView, s.getLogs))
	mux.HandleFunc("GET /api/logs/history", s.requirePerm(db.PermLogsView, s.getLogsHistory))
	mux.HandleFunc("GET /api/logs/stream", s.requirePerm(db.PermLogsView, s.streamLogs))

	// One-click update from the page (owner only).
	mux.HandleFunc("GET /api/update/check", s.ownerOnly(s.updateCheck))
	mux.HandleFunc("POST /api/update/apply", s.ownerOnly(s.updateApply))
	mux.HandleFunc("POST /api/update/rollback", s.ownerOnly(s.updateRollback))
	mux.HandleFunc("GET /api/update/stream", s.ownerOnly(s.updateStream))

	mux.HandleFunc("GET /api/tasks", s.listTasks)
	mux.HandleFunc("POST /api/tasks", s.requirePerm(db.PermTasksRun, s.createTask))
	mux.HandleFunc("GET /api/task-categories", s.pgListTaskCategories)
	mux.HandleFunc("POST /api/task-categories", s.requirePerm(db.PermSettingsManage, s.pgCreateTaskCategory))
	mux.HandleFunc("PATCH /api/task-categories/{id}", s.requirePerm(db.PermSettingsManage, s.pgRenameTaskCategory))
	mux.HandleFunc("DELETE /api/task-categories/{id}", s.requirePerm(db.PermSettingsManage, s.pgDeleteTaskCategory))
	mux.HandleFunc("POST /api/tasks/category/batch", s.requirePerm(db.PermTasksRun, s.updateTasksCategoryBatch))
	mux.HandleFunc("GET /api/task-templates", s.pgListTaskTemplates)
	mux.HandleFunc("POST /api/task-templates", s.requirePerm(db.PermSettingsManage, s.pgCreateTaskTemplate))
	mux.HandleFunc("PATCH /api/task-templates/{id}", s.requirePerm(db.PermSettingsManage, s.pgUpdateTaskTemplate))
	mux.HandleFunc("DELETE /api/task-templates/{id}", s.requirePerm(db.PermSettingsManage, s.pgDeleteTaskTemplate))
	mux.HandleFunc("GET /api/tasks/{id}", s.getTask)
	mux.HandleFunc("PATCH /api/tasks/{id}", s.requirePerm(db.PermTasksRun, s.updateTaskMetadata))
	mux.HandleFunc("PATCH /api/tasks/{id}/category", s.requirePerm(db.PermTasksRun, s.updateTaskCategory))
	// task-level asset interception/allow rules
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", s.taskInterceptListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", s.requirePerm(db.PermTasksRun, s.taskInterceptCreateRule))
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", s.requirePerm(db.PermTasksRun, s.taskInterceptUpdateRule))
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", s.requirePerm(db.PermTasksRun, s.taskInterceptDeleteRule))
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", s.requirePerm(db.PermTasksRun, s.taskInterceptToggleRule))
	mux.HandleFunc("POST /api/tasks/control/batch", s.requirePerm(db.PermTasksRun, s.controlTasksBatch))
	mux.HandleFunc("GET /api/task-archives", s.listTaskArchives)
	mux.HandleFunc("GET /api/task-archives/{id}", s.getTaskArchive)
	mux.HandleFunc("POST /api/tasks/{id}/archive", s.requirePerm(db.PermTasksRun, s.queueTaskArchive))
	mux.HandleFunc("POST /api/tasks/archive/batch", s.requirePerm(db.PermTasksRun, s.queueTaskArchivesBatch))
	mux.HandleFunc("POST /api/task-archives/{id}/restore", s.requirePerm(db.PermTasksRun, s.queueTaskArchiveRestore))
	mux.HandleFunc("POST /api/task-archives/restore/batch", s.requirePerm(db.PermTasksRun, s.restoreTaskArchivesBatch))
	mux.HandleFunc("DELETE /api/task-archives/{id}", s.requirePerm(db.PermTasksRun, s.queueTaskArchiveDelete))
	mux.HandleFunc("POST /api/task-archives/delete/batch", s.requirePerm(db.PermTasksRun, s.deleteTaskArchivesBatch))
	mux.HandleFunc("GET /api/tasks/{id}/coverage", s.taskCoverage)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", s.taskCoverageGraph)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-ledger", s.taskCoverageLedger)
	mux.HandleFunc("GET /api/tasks/{id}/threat-model", s.taskThreatModel)
	mux.HandleFunc("GET /api/tasks/{id}/test-objects", s.taskTestObjects)
	mux.HandleFunc("GET /api/tasks/{id}/asset-refs", s.taskAssetRefs)
	mux.HandleFunc("POST /api/tasks/{id}/assets", s.requirePerm(db.PermAssetsManage, s.attachTaskAssets))
	mux.HandleFunc("DELETE /api/tasks/{id}/assets/{assetID}", s.requirePerm(db.PermAssetsManage, s.detachTaskAsset))
	mux.HandleFunc("GET /api/tasks/{id}/intent-assets", s.taskIntentAssets)

	// workspace file manager (scoped to workDir)
	mux.HandleFunc("GET /api/workspace/list", s.wsList)
	mux.HandleFunc("GET /api/workspace/read", s.wsRead)
	mux.HandleFunc("POST /api/workspace/write", s.requirePerm(db.PermWorkspaceWrite, s.wsWrite))
	mux.HandleFunc("POST /api/workspace/mkdir", s.requirePerm(db.PermWorkspaceWrite, s.wsMkdir))
	mux.HandleFunc("DELETE /api/workspace/delete", s.requirePerm(db.PermWorkspaceWrite, s.wsDelete))
	mux.HandleFunc("GET /api/workspace/download", s.wsDownload)
	mux.HandleFunc("POST /api/workspace/upload", s.requirePerm(db.PermWorkspaceWrite, s.wsUpload))
	mux.HandleFunc("GET /api/tasks/{id}/scope", s.taskScopeList)
	mux.HandleFunc("POST /api/tasks/{id}/scope", s.requirePerm(db.PermTasksRun, s.taskScopeAdd))
	mux.HandleFunc("DELETE /api/tasks/{id}/scope/{sid}", s.requirePerm(db.PermTasksRun, s.taskScopeDelete))
	mux.HandleFunc("GET /api/tasks/{id}/goals", s.listGoals)                                       // goal management: list all goals of this task
	mux.HandleFunc("POST /api/tasks/{id}/goals", s.requirePerm(db.PermTasksRun, s.addGoal))         // goal management: manually add a goal (revives the task)
	mux.HandleFunc("PATCH /api/tasks/{id}/goals/{gid}", s.requirePerm(db.PermTasksRun, s.editGoal)) // goal management: edit a goal (revives the task)
	mux.HandleFunc("DELETE /api/tasks/{id}/goals/{gid}", s.requirePerm(db.PermTasksRun, s.deleteGoal))
	mux.HandleFunc("GET /api/tasks/{id}/constraints", s.listConstraints)                                             // constraint management: list this task's operating constraints
	mux.HandleFunc("POST /api/tasks/{id}/constraints", s.requirePerm(db.PermTasksRun, s.addConstraint))              // constraint management: add a constraint (planner not notified)
	mux.HandleFunc("PATCH /api/tasks/{id}/constraints/{cid}", s.requirePerm(db.PermTasksRun, s.editConstraint))      // constraint management: edit a constraint
	mux.HandleFunc("DELETE /api/tasks/{id}/constraints/{cid}", s.requirePerm(db.PermTasksRun, s.deleteConstraint))   // constraint management: delete a constraint
	mux.HandleFunc("POST /api/tasks/{id}/control", s.requirePerm(db.PermTasksRun, s.control))
	mux.HandleFunc("PUT /api/tasks/{id}/llm", s.requirePerm(db.PermTasksRun, s.updateTaskLLMProfiles))
	mux.HandleFunc("GET /api/tasks/{id}/llm/resolution", s.taskLLMResolutionHandler)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/control", s.requirePerm(db.PermTasksRun, s.controlIntent))
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/messages", s.requirePerm(db.PermTasksRun, s.sendWorkerMessage))
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/rerun", s.requirePerm(db.PermTasksRun, s.rerunIntent))       // rerun a single blocked/exhausted/stopped intent
	mux.HandleFunc("POST /api/tasks/{id}/intents/rerun-blocked", s.requirePerm(db.PermTasksRun, s.rerunBlocked))     // bulk rerun all blocked intents of this task
	mux.HandleFunc("POST /api/active", s.setActive)

	mux.HandleFunc("GET /api/llm", s.getLLM)
	mux.HandleFunc("POST /api/llm", s.requirePerm(db.PermModelsManage, s.setLLM))
	mux.HandleFunc("POST /api/llm/test", s.requirePerm(db.PermModelsManage, s.testLLM))

	// asset system
	mux.HandleFunc("GET /api/assets", s.listAssets)
	mux.HandleFunc("GET /api/assets/counts", s.assetCounts)
	mux.HandleFunc("POST /api/assets", s.requirePerm(db.PermAssetsManage, s.insertAssets))
	mux.HandleFunc("DELETE /api/assets", s.requirePerm(db.PermAssetsManage, s.deleteAssets))

	// company system
	mux.HandleFunc("GET /api/companies", s.listCompanies)
	mux.HandleFunc("POST /api/companies", s.requirePerm(db.PermAssetsManage, s.createCompany))
	mux.HandleFunc("GET /api/companies/{id}", s.getCompany)
	mux.HandleFunc("DELETE /api/companies/{id}", s.requirePerm(db.PermAssetsManage, s.deleteCompany))
	mux.HandleFunc("POST /api/companies/{id}/scope", s.requirePerm(db.PermAssetsManage, s.addCompanyScope))
	mux.HandleFunc("POST /api/companies/reattribute", s.requirePerm(db.PermAssetsManage, s.reattribute))

	mux.HandleFunc("GET /api/exploration/frontier", s.frontier)
	mux.HandleFunc("GET /api/exploration/findings", s.findings)
	mux.HandleFunc("GET /api/exploration/findings/groups", s.findingGroups)
	mux.HandleFunc("GET /api/exploration/findings/asset-tree", s.findingAssetTree)
	mux.HandleFunc("GET /api/exploration/findings/stats", s.findingStats)
	mux.HandleFunc("GET /api/exploration/findings/export", s.findingsExport)
	mux.HandleFunc("POST /api/findings/bulk-status", s.requirePerm(db.PermFindingsManage, s.bulkUpdateFindingsStatus))
	s.registerFindingTraffic(mux)
	mux.HandleFunc("GET /api/exploration/findings/{id}", s.getFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/lineage", s.findingLineage)
	mux.HandleFunc("POST /api/exploration/findings/{id}/deepen", s.requirePerm(db.PermFindingsManage, s.deepenFinding))
	mux.HandleFunc("GET /api/exploration/findings/{id}/retests", s.listFindingRetests)
	mux.HandleFunc("GET /api/exploration/findings/retests/active", s.listActiveFindingRetests)
	mux.HandleFunc("POST /api/exploration/findings/{id}/retests", s.requirePerm(db.PermFindingsManage, s.startFindingRetest))
	mux.HandleFunc("PATCH /api/exploration/findings/{id}", s.requirePerm(db.PermFindingsManage, s.patchFinding))
	mux.HandleFunc("DELETE /api/exploration/findings/{id}", s.requirePerm(db.PermFindingsManage, s.deleteFinding))
	mux.HandleFunc("GET /api/exploration/intents", s.intents)
	mux.HandleFunc("GET /api/exploration/graph", s.explorationGraph)
	mux.HandleFunc("GET /api/exploration/nodes", s.explorationNodes)
	mux.HandleFunc("GET /api/exploration/activity", s.activity)
	mux.HandleFunc("GET /api/exploration/activity/history", s.activityHistory)
	mux.HandleFunc("GET /api/exploration/main-sessions", s.mainSessions)
	mux.HandleFunc("POST /api/exploration/main-session/new", s.requirePerm(db.PermChatUse, s.newMainSession))
	mux.HandleFunc("GET /api/exploration/activity/stream", s.streamActivity)
	mux.HandleFunc("GET /api/exploration/activity/{seq}", s.activityDetail)
	mux.HandleFunc("GET /api/exploration/tokens", s.tokenStats)
	mux.HandleFunc("GET /api/tokens/daily", s.tokenDailyStats)
	mux.HandleFunc("GET /api/tokens/conversations", s.conversationTokens)
	mux.HandleFunc("GET /api/tokens/usage", s.pgUsageStats) // global llm_usage aggregation (new dashboard view)

	mux.HandleFunc("GET /api/audit", s.getAudit)
	mux.HandleFunc("POST /api/gc", s.requirePerm(db.PermSettingsManage, s.gc))
	mux.HandleFunc("GET /api/traffic", s.requirePerm(db.PermTrafficView, s.getTraffic))
	mux.HandleFunc("GET /api/traffic/hosts", s.requirePerm(db.PermTrafficView, s.getTrafficHosts))
	mux.HandleFunc("DELETE /api/traffic", s.ownerOnly(s.deleteTraffic))
	mux.HandleFunc("DELETE /api/traffic/hosts", s.ownerOnly(s.deleteTrafficHosts))
	mux.HandleFunc("DELETE /api/traffic/all", s.ownerOnly(s.deleteAllTraffic))
	mux.HandleFunc("GET /api/traffic/exchange", s.requirePerm(db.PermTrafficView, s.getTrafficExchange))
	mux.HandleFunc("GET /api/traffic/blob", s.requirePerm(db.PermTrafficView, s.getTrafficBlob))
	mux.HandleFunc("POST /api/traffic/import/har", s.requirePerm(db.PermTrafficView, s.importTrafficHAR))
	mux.HandleFunc("GET /api/traffic/export/har", s.requirePerm(db.PermTrafficView, s.exportTrafficHAR))
	mux.HandleFunc("POST /api/traffic/replay", s.requirePerm(db.PermTrafficView, s.replayTraffic))
	mux.HandleFunc("GET /api/commands", s.pgListCommands)
	mux.HandleFunc("GET /api/commands/stats", s.pgToolStats) // call counts aggregated by tool
	mux.HandleFunc("GET /api/llm/records", s.pgListLLMRecords)
	mux.HandleFunc("DELETE /api/llm/records", s.pgDeleteLLMRecords)
	mux.HandleFunc("GET /api/llm/records/tasks", s.pgLLMTasks)
	mux.HandleFunc("GET /api/llm/records/by-model", s.pgTokenByModel) // this task's token usage aggregated by model
	mux.HandleFunc("GET /api/llm/records/{id}", s.pgGetLLMRecord)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.requirePerm(db.PermSettingsManage, s.putSettings))
	mux.HandleFunc("GET /api/settings/noise", s.noiseStatus)
	// Vulnerability IM push. Channels are "multi-instance, each with its own filter rules" resources, so they get their own
	// REST endpoints instead of being stuffed into the flat /api/settings key-value store.
	mux.HandleFunc("GET /api/notify/meta", s.notifyMeta)
	mux.HandleFunc("GET /api/notify/channels", s.notifyListChannels)
	mux.HandleFunc("POST /api/notify/channels", s.requirePerm(db.PermSettingsManage, s.notifyCreateChannel))
	mux.HandleFunc("PATCH /api/notify/channels/{id}", s.requirePerm(db.PermSettingsManage, s.notifyUpdateChannel))
	mux.HandleFunc("DELETE /api/notify/channels/{id}", s.requirePerm(db.PermSettingsManage, s.notifyDeleteChannel))
	mux.HandleFunc("POST /api/notify/channels/{id}/test", s.requirePerm(db.PermSettingsManage, s.notifyTestChannel))
	mux.HandleFunc("GET /api/notify/deliveries", s.notifyListDeliveries)
	mux.HandleFunc("POST /api/notify/deliveries/{id}/retry", s.requirePerm(db.PermSettingsManage, s.notifyRetryDelivery))
	mux.HandleFunc("POST /api/settings/web-search/test", s.requirePerm(db.PermSettingsManage, s.testWebSearch))
	mux.HandleFunc("GET /api/report", s.getReport)
	mux.HandleFunc("GET /api/chat/mentions", s.searchChatMentions)
	mux.HandleFunc("POST /api/chat", s.requirePerm(db.PermChatUse, s.chat))
	mux.HandleFunc("POST /api/chat/upload", s.requirePerm(db.PermChatUse, s.chatUpload)) // method 1, file upload: lands in the session/task working dir uploads/
	mux.HandleFunc("GET /api/tasks/{id}/chat/status", s.taskChatStatus)
	mux.HandleFunc("POST /api/tasks/{id}/chat/stop", s.requirePerm(db.PermChatUse, s.stopChat))

	// --- admin API (PostgreSQL data source; new database & admin design) ---
	mux.HandleFunc("DELETE /api/tasks/{id}", s.requirePerm(db.PermTasksRun, s.pgDeleteTask))
	// conversations (chat page)
	mux.HandleFunc("GET /api/conversations", s.pgListConversations)
	mux.HandleFunc("POST /api/conversations", s.requirePerm(db.PermChatUse, s.pgCreateConversation))
	mux.HandleFunc("POST /api/conversations/delete/batch", s.requirePerm(db.PermChatUse, s.pgDeleteConversationsBatch))
	mux.HandleFunc("PATCH /api/conversations/{id}", s.requirePerm(db.PermChatUse, s.pgRenameConversation))
	mux.HandleFunc("PATCH /api/conversations/{id}/profile", s.requirePerm(db.PermChatUse, s.pgUpdateConversation))
	mux.HandleFunc("DELETE /api/conversations/{id}", s.requirePerm(db.PermChatUse, s.pgDeleteConversation))
	mux.HandleFunc("GET /api/conversations/{id}/messages", s.pgConversationMessages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", s.requirePerm(db.PermChatUse, s.pgSendConversationMessage))
	mux.HandleFunc("POST /api/conversations/{id}/stop", s.requirePerm(db.PermChatUse, s.pgStopConversation))
	mux.HandleFunc("GET /api/conversations/{id}/messages/{seq}", s.pgConversationMsgDetail)

	// Agents
	mux.HandleFunc("GET /api/agents", s.pgListAgents)
	mux.HandleFunc("POST /api/agents", s.requirePerm(db.PermAgentsManage, s.pgCreateAgent))
	mux.HandleFunc("GET /api/agents/{key}", s.pgGetAgent)
	mux.HandleFunc("PATCH /api/agents/{key}", s.requirePerm(db.PermAgentsManage, s.pgUpdateAgent))
	mux.HandleFunc("DELETE /api/agents/{key}", s.requirePerm(db.PermAgentsManage, s.pgDeleteAgent))
	mux.HandleFunc("PUT /api/agents/{key}/config", s.requirePerm(db.PermAgentsManage, s.pgSaveAgentConfig))
	mux.HandleFunc("PUT /api/agents/{key}/prompt", s.requirePerm(db.PermAgentsManage, s.pgSavePrompt))
	mux.HandleFunc("POST /api/agents/{key}/prompt/reset", s.requirePerm(db.PermAgentsManage, s.pgResetPrompt))
	mux.HandleFunc("PUT /api/agents/{key}/wrapup", s.requirePerm(db.PermAgentsManage, s.pgSaveWrapup))
	mux.HandleFunc("POST /api/agents/{key}/wrapup/reset", s.requirePerm(db.PermAgentsManage, s.pgResetWrapup))
	mux.HandleFunc("PUT /api/agents/{key}/wrapup/task-timeout", s.requirePerm(db.PermAgentsManage, s.pgSaveTaskTimeoutWrapup))
	mux.HandleFunc("POST /api/agents/{key}/wrapup/task-timeout/reset", s.requirePerm(db.PermAgentsManage, s.pgResetTaskTimeoutWrapup))
	mux.HandleFunc("GET /api/agents/{key}/triggers", s.pgListTriggers)
	mux.HandleFunc("POST /api/agents/{key}/triggers", s.requirePerm(db.PermAgentsManage, s.pgCreateTrigger))
	mux.HandleFunc("PATCH /api/triggers/{id}", s.requirePerm(db.PermAgentsManage, s.pgUpdateTrigger))
	mux.HandleFunc("DELETE /api/triggers/{id}", s.requirePerm(db.PermAgentsManage, s.pgDeleteTrigger))
	mux.HandleFunc("GET /api/agents/{key}/prompts", s.pgListPromptVersions)
	mux.HandleFunc("GET /api/agents/{key}/variables", s.pgPromptVars)
	mux.HandleFunc("POST /api/agents/{key}/prompt/preview", s.pgPreviewPrompt)
	mux.HandleFunc("GET /api/agents/{key}/visibility", s.pgGetAgentVisibility)
	mux.HandleFunc("PUT /api/agents/{key}/visibility", s.requirePerm(db.PermAgentsManage, s.pgSetAgentVisibility))
	// built-in tool catalog (description/param defaults editable, bindable per agent; key and handler live in code)
	mux.HandleFunc("GET /api/tools", s.pgListTools)
	mux.HandleFunc("PUT /api/tools/{key}", s.requirePerm(db.PermAgentsManage, s.pgUpdateTool))
	mux.HandleFunc("POST /api/tools/custom", s.requirePerm(db.PermAgentsManage, s.pgCreateCustomTool))
	mux.HandleFunc("POST /api/tools/custom/test", s.requirePerm(db.PermAgentsManage, s.pgTestCustomTool))
	mux.HandleFunc("PUT /api/tools/custom/{key}", s.requirePerm(db.PermAgentsManage, s.pgUpdateCustomTool))
	mux.HandleFunc("DELETE /api/tools/custom/{key}", s.requirePerm(db.PermAgentsManage, s.pgDeleteCustomTool))
	mux.HandleFunc("POST /api/settings/python/detect", s.requirePerm(db.PermSettingsManage, s.pgDetectPython))
	mux.HandleFunc("POST /api/tools/{key}/reset", s.requirePerm(db.PermAgentsManage, s.pgResetTool))
	// MCP CRUD
	mux.HandleFunc("GET /api/mcp", s.pgListMCP)
	mux.HandleFunc("POST /api/mcp", s.requirePerm(db.PermAgentsManage, s.pgSaveMCP))
	mux.HandleFunc("DELETE /api/mcp/{id}", s.requirePerm(db.PermAgentsManage, s.pgDeleteMCP))
	mux.HandleFunc("GET /api/mcp/{id}/tools", s.pgMCPTools)
	mux.HandleFunc("POST /api/mcp/{id}/refresh", s.requirePerm(db.PermAgentsManage, s.pgRefreshMCP))
	// asset sync — ScopeSentry data source
	mux.HandleFunc("GET /api/sync/scopesentry/status", s.requirePerm(db.PermAssetsManage, s.syncSSStatus))
	mux.HandleFunc("POST /api/sync/scopesentry/datasource", s.requirePerm(db.PermAssetsManage, s.syncSSDatasource))
	mux.HandleFunc("GET /api/sync/scopesentry/projects", s.requirePerm(db.PermAssetsManage, s.syncSSProjects))
	mux.HandleFunc("GET /api/sync/scopesentry/tasks", s.requirePerm(db.PermAssetsManage, s.syncSSTasks))
	mux.HandleFunc("POST /api/sync/scopesentry/sync", s.requirePerm(db.PermAssetsManage, s.syncSSRun))
	// Skill CRUD (filesystem)
	mux.HandleFunc("GET /api/skills", s.fsListSkills)
	mux.HandleFunc("POST /api/skills", s.requirePerm(db.PermAgentsManage, s.fsCreateSkill))
	mux.HandleFunc("POST /api/skills/upload", s.requirePerm(db.PermAgentsManage, s.fsUploadSkill))
	mux.HandleFunc("DELETE /api/skills/{name}", s.requirePerm(db.PermAgentsManage, s.fsDeleteSkill))
	mux.HandleFunc("GET /api/skills/missing", s.fsMissingSkills)   // skill names that missed (requested but nonexistent)
	mux.HandleFunc("GET /api/skills/{name}/usage", s.fsSkillUsage) // recent calls of a single skill
	mux.HandleFunc("PUT /api/skills/{name}/meta", s.requirePerm(db.PermAgentsManage, s.fsUpdateSkillMeta))
	mux.HandleFunc("POST /api/skills/{name}/dirs", s.requirePerm(db.PermAgentsManage, s.fsCreateDir))
	mux.HandleFunc("GET /api/skills/{name}/files", s.fsListFiles)
	// {file...} captures path segments including slashes (e.g. scripts/extract.py)
	mux.HandleFunc("GET /api/skills/{name}/files/{file...}", s.fsReadFile)
	mux.HandleFunc("PUT /api/skills/{name}/files/{file...}", s.requirePerm(db.PermAgentsManage, s.fsWriteFile))
	mux.HandleFunc("DELETE /api/skills/{name}/files/{file...}", s.requirePerm(db.PermAgentsManage, s.fsDeletePath))
	// MCP resource-side visibility (the more specific skill routes match first)
	mux.HandleFunc("GET /api/visibility/{kind}/{id}", s.pgResourceVisibility)
	mux.HandleFunc("POST /api/visibility/toggle", s.requirePerm(db.PermAgentsManage, s.pgToggleVisibility))
	// Skill visibility (by name; more specific, takes precedence over the wildcard route above)
	mux.HandleFunc("GET /api/visibility/skill/{name}", s.pgSkillVisibility)
	mux.HandleFunc("POST /api/visibility/skill/toggle", s.requirePerm(db.PermAgentsManage, s.pgToggleSkillVisibility))
	// LLM multi-profile
	mux.HandleFunc("GET /api/llm/profiles", s.pgListProfiles)
	mux.HandleFunc("POST /api/llm/profiles", s.requirePerm(db.PermModelsManage, s.pgSaveProfile))
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", s.requirePerm(db.PermModelsManage, s.pgDeleteProfile))
	mux.HandleFunc("POST /api/llm/profiles/active", s.requirePerm(db.PermModelsManage, s.pgActivateProfile))
	mux.HandleFunc("GET /api/llm/retry-policy", s.pgGetLLMRetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", s.requirePerm(db.PermModelsManage, s.pgSaveLLMRetryPolicy))
	mux.HandleFunc("GET /api/llm/pool", s.pgLLMPoolStatus)
	mux.HandleFunc("POST /api/llm/pool/reset", s.requirePerm(db.PermModelsManage, s.pgLLMPoolReset))
	mux.HandleFunc("POST /api/llm/models", s.requirePerm(db.PermModelsManage, s.pgListModels))

	// interception rule management
	mux.HandleFunc("GET /api/intercept/rules", s.interceptListRules)
	mux.HandleFunc("POST /api/intercept/rules", s.requirePerm(db.PermGuardrailsManage, s.interceptCreateRule))
	mux.HandleFunc("PUT /api/intercept/rules/{id}", s.requirePerm(db.PermGuardrailsManage, s.interceptUpdateRule))
	mux.HandleFunc("DELETE /api/intercept/rules/{id}", s.requirePerm(db.PermGuardrailsManage, s.interceptDeleteRule))
	mux.HandleFunc("POST /api/intercept/rules/{id}/toggle", s.requirePerm(db.PermGuardrailsManage, s.interceptToggleRule))

	// asset interception rule management (global blocklist: domain/IP/URL/CIDR)
	mux.HandleFunc("GET /api/asset-intercept/rules", s.assetInterceptListRules)
	mux.HandleFunc("POST /api/asset-intercept/rules", s.requirePerm(db.PermGuardrailsManage, s.assetInterceptCreateRule))
	mux.HandleFunc("PUT /api/asset-intercept/rules/{id}", s.requirePerm(db.PermGuardrailsManage, s.assetInterceptUpdateRule))
	mux.HandleFunc("DELETE /api/asset-intercept/rules/{id}", s.requirePerm(db.PermGuardrailsManage, s.assetInterceptDeleteRule))
	mux.HandleFunc("POST /api/asset-intercept/rules/{id}/toggle", s.requirePerm(db.PermGuardrailsManage, s.assetInterceptToggleRule))

	mux.HandleFunc("GET /api/intercept/pending", s.interceptListPending)
	mux.HandleFunc("GET /api/intercept/pending/{id}", s.interceptGetOne)
	mux.HandleFunc("POST /api/intercept/pending/{id}/decide", s.requirePerm(db.PermGuardrailsManage, s.interceptDecide))
	mux.HandleFunc("POST /api/intercept/approvals/batch", s.requirePerm(db.PermGuardrailsManage, s.interceptBatchDecide))
	mux.HandleFunc("GET /api/intercept/history", s.interceptHistory)
	mux.HandleFunc("GET /api/intercept/history/{id}", s.interceptDetail)
	mux.HandleFunc("GET /api/intercept/history/{id}/execution", s.interceptExecution)
	mux.HandleFunc("GET /api/intercept/task/{taskID}", s.interceptListTaskItems)
	mux.HandleFunc("GET /api/intercept/tool-config", s.interceptGetToolConfig)
	mux.HandleFunc("PUT /api/intercept/tool-config", s.requirePerm(db.PermGuardrailsManage, s.interceptSetToolConfig))
	mux.HandleFunc("GET /api/intercept/judge", s.interceptGetJudgeConfig)
	mux.HandleFunc("PUT /api/intercept/judge", s.requirePerm(db.PermGuardrailsManage, s.interceptSetJudgeConfig))
	mux.HandleFunc("GET /api/intercept/judge/usage", s.interceptJudgeUsage) // cumulative token usage of fallback approval

	// /api/* goes through CORS + JWT; everything else is served by the embedded
	// frontend (public — auth is enforced client-side and on the API). With the
	// no-embed build the webui handler just 404s (run `next dev` separately).
	api := cors(s.requireAuth(mux))
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/", s.webuiHandler())
	return securityHeaders(limitRequestBody(root))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "service": "sentry", "version": BuildVersion})
}

// --- utils ---

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type,Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func atoiDefault(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}
