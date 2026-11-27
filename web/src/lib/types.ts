// Sentry domain model — types used across the UI.
// Derived from the functional spec (section 7: key data shapes).

export type TaskStatus = "created" | "queued" | "running" | "paused" | "done" | "failed" | "timeout";
export type EngineMode = "exploring" | "paused" | "stalled" | "idle";

export interface Task {
  id: string;
  name?: string; // Optional task name; empty/absent = unnamed, falls back to the description when displayed
  category_id?: number;
  category_name?: string;
  pinned?: boolean;
  pinned_at?: string | null;
  description: string;
  goal: string;
  status: TaskStatus;
  created_at: string;
  created_unix?: number; // created_at as unix seconds (run-duration calc)
  completed_at?: string; // RFC3339 finish time (done/failed); "" if unfinished
  completed_unix?: number; // completed_at as unix seconds (0/undef if unfinished)
  last_activity_unix?: number; // unix seconds of the last activity (0/undef if none)
  paused?: boolean;
  queued?: boolean;
  active?: boolean;
  in_flight?: number;
  findings?: { critical: number; high: number; medium: number; low: number }; // Count of registered vulnerabilities (bucketed by severity)
  last_activity?: string;
  stalled?: boolean;
  goals_total?: number;
  goals_met?: number;
  engine_mode?: EngineMode;
  tokens?: TokenTotal; // whole-task token consumption
  llm_profile_id?: number; // LLM profile used; absent = default profile
  llm_profile_ids?: number[]; // ordered task-level failover chain
  active_llm_profile_id?: number; // profile used by the next LLM call
  llm_failover_state?: "default" | "ready" | "chain_exhausted" | string;
  llm_failover_reason?: string;
  source_task_ids?: string[]; // directly related tasks inherited as read-only context
  archive_blocked_by_task_id?: string; // live direct dependent that must be archived first
  company_ids?: number[]; // associated company scopes; current company assets join the task at creation
  coverage_enabled?: boolean; // Asset coverage feature toggle (set at creation, on by default); false = don't compute/show coverage
}

export interface TaskCategory {
  id: number;
  name: string;
  task_count: number;
  created_at: string;
  updated_at: string;
}

export interface TaskTemplate {
  id: number;
  name: string;
  description: string;
  goal: string;
  category_id?: number | null; // Preset category; null/absent = none
  intercept_rules?: AssetInterceptRuleInput[]; // Preset task-level interception/allow rules
  created_at: string;
  updated_at: string;
}

export interface DeleteTaskOptions {
  delete_assets: boolean;
  delete_traffic: boolean;
  delete_files: boolean;
  delete_findings: boolean;
  delete_llm_records: boolean;
}

export interface DeleteTaskResult {
  deleted: string;
  assets_deleted: number;
  assets_detached: number;
  traffic_deleted: number;
  files_deleted: boolean;
  findings_deleted: number;
  llm_records_deleted: number;
  cleanup_warning?: string;
}

export type TaskArchiveState =
  | "archive_queued"
  | "archiving"
  | "archive_failed"
  | "ready"
  | "restore_queued"
  | "restoring"
  | "restore_failed"
  | "delete_queued"
  | "deleting"
  | "delete_failed";

export interface TaskArchiveTokenStats {
  calls?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface TaskArchive {
  id: number;
  task_id: number;
  state: TaskArchiveState;
  phase: string;
  progress: number;
  error?: string;
  warnings?: string[];
  format_version: number;
  sha256?: string;
  original_size: number;
  compressed_size: number;
  task_name: string;
  task_description: string;
  task_goal: string;
  original_status: TaskStatus;
  category_id?: number;
  category_name?: string;
  source_task_ids: number[];
  remaining_timeout_seconds: number;
  data_counts: Record<string, number>;
  aggregate_stats: {
    tokens?: TaskArchiveTokenStats;
    skills?: Record<string, number>;
    tools?: Record<string, number>;
    findings?: Record<string, number>;
  };
  archived_at?: string;
  requested_at: string;
  created_at: string;
  updated_at: string;
}

export interface TaskArchivePage {
  items: TaskArchive[];
  total: number;
  page: number;
  size: number;
}

export interface ArchiveBatchItem {
  id: string;
  archive_id?: number;
  ok: boolean;
  queued: boolean;
  error?: string;
}

// ---- Asset graph (global, shared across tasks) ----
export type AssetType =
  | "company"
  | "domain"
  | "ip"
  | "port"
  | "service"
  | "site"
  | "endpoint"
  | "parameter"
  | "tech"
  | "credential"
  | "data";

export type NodeState = "observed" | "confirmed" | "tombstoned";

export interface AssetNode {
  id: string;
  type: AssetType;
  name: string;
  key: string; // nkey
  value?: string;
  company_id?: string; // Owning company asset id; empty = unowned
  state: NodeState;
  confidence: number; // 0..1
  attrs?: Record<string, unknown>;
  first_seen: string;
  last_seen: string;
}

export type AssetRel =
  | "owns"
  | "resolves"
  | "exposes"
  | "runs"
  | "serves"
  | "has_endpoint"
  | "has_param"
  | "fingerprinted"
  | "authenticates_as"
  | "reachable"
  | "has_subdomain";

export interface Edge {
  src: string;
  dst: string;
  rel: AssetRel | ExploreRel;
}

// Task asset view — server-side enriched, paginated.
export interface TaskAssetRef {
  id: string;
  name?: string;
  key: string;
  attrs?: Record<string, unknown>;
}

export interface TaskAssetItem extends AssetNode {
  techs?: TaskAssetRef[];
  auth?: TaskAssetRef[];
  params?: TaskAssetRef[];
}

export interface TaskAssetView {
  counts: Record<string, number>;
  total: number;
  items: TaskAssetItem[];
}

// ---- New unified asset model (new backend) ----
export type NewAssetType = "root_domain" | "ip" | "subdomain" | "app" | "service" | "endpoint";

export interface Asset {
  id: number;
  type: NewAssetType;
  company_id?: number;
  task_ids: number[];
  domain?: string;
  root_domain?: string;
  ip?: string;
  c_segment?: string;
  port?: number;
  icp?: string;
  bound_domains?: string[];
  open_ports?: { port: number; service?: string }[];
  record_type?: string;
  record_value?: string[] | string;
  bundle_id?: string;
  app_name?: string;
  category?: string;
  app_description?: string;
  app_icp?: string;
  url?: string;
  service_type?: string;
  service_name?: string;
  favicon_mmh3?: string;
  status_code?: number;
  content_length?: number;
  page_title?: string;
  technologies?: string[];
  auth?: Record<string, unknown>[];
  method?: string;
  params?: Record<string, unknown>[];
  extra?: Record<string, unknown>;
  last_seen: string;
  task_source?: string;
  task_source_summary?: string;
  task_source_node_id?: number;
}

export interface IntentAsset {
  intent_id: number | string;
  asset_id: number;
  type: NewAssetType;
  label: string;
  source: string;
  source_summary: string;
  source_node_id?: number;
  source_task_id: number;
  inherited: boolean;
}

export interface TaskAssetMutation {
  requested: number;
  attached: number;
  existing: number;
}

export interface TaskAssetScopeMutation {
  requested: number;
  assets_linked: number;
  assets_existing: number;
  scopes_added: number;
  scopes_existing: number;
}

// ---- Asset coverage graph (per task) ----
// A node in the force-directed "asset coverage graph". key is unique: asset="a:<id>", company="c:<id>",
// root domain with no asset row="r:<domain>". Nodes with in_scope=false are gray context nodes used only for edges.
export interface CoverageGraphNode {
  key: string;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint";
  label: string;
  tested: boolean;
  in_scope: boolean;
  asset_id?: number;
  company_id?: number;
  domain?: string;
  root_domain?: string;
  ip?: string;
  url?: string;
  port?: number;
  service_type?: string;
  app_name?: string;
  page_title?: string;
  status_code?: number;
}

export interface CoverageGraphEdge {
  src: string;
  dst: string;
}

export interface CoverageGraphData {
  nodes: CoverageGraphNode[];
  edges: CoverageGraphEdge[];
}

// Intents/facts/findings that an asset links to within this task's exploration graph (for the coverage-graph node drawer).
export interface CoverageAssetRef {
  id: number;
  kind: string;
  state: string;
  summary: string;
  source_task_id?: string;
  inherited?: boolean;
}
export interface CoverageAssetRefs {
  intents: CoverageAssetRef[];
  facts: CoverageAssetRef[];
  findings: CoverageAssetRef[];
}

// ---- Strix task security analysis (coverage ledger, threat model, test objects) ----
export type TaskCoverageOutcome =
  | "reported"
  | "no_issue_found"
  | "ruled_out"
  | "not_applicable"
  | "needs_follow_up";

export interface TaskCoverageHistoryItem {
  outcome: string;
  evidence: string;
  worker: string;
  updated_at: string;
}

export interface TaskCoverageEntry {
  id: number;
  task_id: number;
  surface: string;
  risk_area: string;
  outcome: TaskCoverageOutcome;
  evidence: string;
  worker: string;
  history: TaskCoverageHistoryItem[];
  created_at: string;
  updated_at: string;
}

export interface TaskCoverageSummary {
  total: number;
  reported: number;
  no_issue_found: number;
  ruled_out: number;
  not_applicable: number;
  needs_follow_up: number;
}

export interface TaskCoverageLedger {
  entries: TaskCoverageEntry[];
  summary: TaskCoverageSummary;
}

export interface TaskThreatModelAmendment {
  author: string;
  note: string;
  created_at: string;
}

export interface TaskThreatModel {
  id: number;
  task_id: number;
  target_key: string;
  content_md: string;
  amendments: TaskThreatModelAmendment[];
  updated_by: string;
  created_at: string;
  updated_at: string;
}

export interface TaskTestObject {
  id: number;
  task_id: number;
  identifier: string;
  kind: string;
  source: string;
  details: Record<string, unknown>;
  worker: string;
  created_at: string;
}

// ---- Workspace file manager (workDir) ----
export interface WorkspaceEntry {
  name: string;
  path: string; // workspace-relative, forward slashes
  dir: boolean;
  size: number;
  mtime: number; // unix millis
}
export interface WorkspaceListing {
  path: string;
  entries: WorkspaceEntry[];
}
export interface WorkspaceFile {
  path: string;
  size: number;
  binary: boolean;
  too_large?: boolean;
  content?: string;
}

// One entry in the task's test scope (coverage denominator + authorization boundary).
export interface TaskScopeRow {
  id: number;
  task_id: number;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "cidr" | "icp" | "keyword";
  company_id?: number;
  company_name?: string; // Resolved by backend JOIN companies; only present for kind=company
  domain?: string;
  net?: string;
  value?: string;
  source: "auto" | "agent" | "manual";
  reason?: string;
}

export type CompanyScopeKind = "domain" | "ip" | "cidr" | "icp" | "keyword";

// Structured asset scope rules submitted when adding a company.
export interface CompanyScopeRule {
  kind: CompanyScopeKind;
  value: string;
}

// Result of writing asset scope. errors are the invalid lines in this submission; warnings are existing data
// problems unrelated to this submission but that would make ownership results unexpected (e.g. an asset whose ip field stored a hostname).
export interface CompanyScopeMutation {
  added: number;
  skipped: number;
  invalid: number;
  errors?: string[];
  warnings?: string[];
}

// One company asset scope rule (the single source of truth for ownership).
export interface ScopeRow {
  id: number;
  company_id: number;
  kind: CompanyScopeKind;
  domain?: string; // present when kind=domain
  net?: string; // present when kind=ip|cidr
  value?: string; // for kind=icp|keyword, may be returned directly by the backend
  raw: string; // original user input, used for display and refill
  reason?: string;
}

// Company: an asset node of type=company + icon + asset count + asset scope rules.
export interface Company {
  id: number;
  name: string;
  logo?: string; // remote icon URL; if empty the frontend uses the name's first letter
  asset_count: number;
  scope?: ScopeRow[];
}

// ---- Exploration graph (per task) ----
export type ExploreKind = "task" | "begin" | "goal" | "intent" | "fact" | "finding" | "hint" | "digest";
export type GoalState = "open" | "met" | "abandoned";
export type IntentState = "open" | "running" | "paused" | "done" | "blocked" | "exhausted" | "stopped";
export type FindingState = "confirmed" | "dismissed";
export type HintState = "active" | "consumed";
export type ExploreRel = "spawns" | "derived_from" | "yields" | "proves" | "covers";

export interface TaskNode {
  id: string;
  type: ExploreKind;
  payload?: string;
  priority: number; // 0..10
  state: string; // GoalState | IntentState | FindingState | HintState
  origin: string;
  ts: string;
  source_task_id?: string;
  inherited?: boolean;
  delete_reason?: string; // reason when an intent is soft-deleted (state='deleted')
}

// One page of the broadcast board: nodes paginated by creation order + the edges this page touches + the nodes at the other
// end of those edges (refs, indexed by id), so each broadcast can explain "where it came from and what it produced" without pulling the whole graph.
export interface ExplorationNodePage {
  items: TaskNode[];
  total: number;
  page: number;
  size: number;
  edges: Edge[];
  refs: Record<string, TaskNode>;
  // node id → assets anchored to that node (shown alongside when the broadcast board expands; includes this page's nodes and their neighbors).
  assets: Record<string, FindingAsset[]>;
}

export interface ExplorationNodeQuery {
  page?: number;
  size?: number;
  kinds?: ExploreKind[];
  states?: string[];
  q?: string;
  order?: "asc" | "desc";
}

// Goal used by the goal-management card (the backend has split payload into text/vulnclass).
export interface TaskGoal {
  id: string;
  text: string;
  vulnclass?: string;
  state: string; // GoalState
  origin?: string;
  ts: string;
}

// Operational constraint used by the constraint-management card (allow=permitted / deny=forbidden).
export type ConstraintKind = "allow" | "deny";
export interface TaskConstraint {
  id: string;
  kind: ConstraintKind;
  text: string;
  origin?: string;
  ts?: string;
}

// ---- Findings ----
export type Severity = "critical" | "high" | "medium" | "low";

// Vulnerability disposition status: pending / in progress / confirmed / resolved / fixed / false positive / ignored / duplicate / risk accepted.
export type FindingStatus =
  | "pending"
  | "in_progress"
  | "confirmed"
  | "resolved"
  | "fixed"
  | "false_positive"
  | "ignored"
  | "duplicate"
  | "risk_accepted";

export type ReportState = "none" | "submitted" | "accepted" | "rejected" | "duplicate";

// FindingAsset is an asset bound to a finding (label already pre-rendered by the backend).
export interface FindingAsset {
  id: string;
  type: string;
  label: string;
}

export type FindingExportFormat = "md-single" | "md-zip" | "csv" | "json" | "sarif" | "pdf";

export interface Finding {
  traffic_count?: number;
  evidence_version?: number;
  report_evidence_version?: number;
  report_stale?: boolean;
  id: string;
  finding_id?: string; // row id of the standalone findings table, the handle for status updates (may be missing on old in-task nodes)
  vulnclass: string;
  name?: string; // vulnerability name; falls back to vulnclass when empty
  severity: Severity;
  status: FindingStatus;
  report_state?: ReportState;
  summary: string;
  evidence: string;
  report?: string; // detailed report (Markdown); only returned by the detail endpoint, empty in lists
  cvss_vector?: string;
  cvss_score?: number;
  cwe?: string;
  cve?: string;
  confidence?: "high" | "medium" | "low" | string;
  confidence_rationale?: string;
  counterevidence?: string;
  remediation?: string;
  assumptions?: string;
  poc_script?: string;
  intent_id?: string;
  param_id?: string;
  task_id?: string;
  task_description?: string;
  source_task_id?: string;
  inherited?: boolean;
  assets?: FindingAsset[];
  ts: string;
}

// FindingsPage is the server-side paginated response for the findings list.
export interface FindingsPage {
  items: Finding[];
  total: number;
  page: number;
  page_size: number;
}

export interface FindingGroup {
  task_id: string | number | null;
  task_name?: string; // Optional task name; empty/absent = unnamed
  task_description: string;
  task_status: string;
  count: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingGroupsPage {
  items: FindingGroup[];
  total: number;
  finding_total: number;
  page: number;
  page_size: number;
}

export interface FindingDeepenResponse {
  task_id: string;
  intent_id: string;
  state: IntentState;
  queued: boolean;
}

// FindingStats is a whole-table aggregate of findings (stat cards + vulnerability-type dropdown), computed server-side, unaffected by pagination.
export interface FindingStats {
  total: number;
  pending: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  vulnclasses: string[];
  tasks: FindingTaskOption[];
}

// FindingTaskOption is one item in the findings page's "by task" filter dropdown: tasks that have findings (an empty description means the task was deleted,
// frontend falls back to showing the id) and their finding counts.
export interface FindingTaskOption {
  id: string | number;
  name?: string; // Optional task name; empty/absent = unnamed
  description: string;
  count: number;
}

// FindingQuery holds the findings list pagination/filter/sort parameters.
export interface FindingQuery {
  page: number;
  pageSize: number;
  severity?: "all" | Severity;
  status?: "all" | FindingStatus;
  reportState?: "all" | ReportState;
  vulnclass?: string;
  task?: string; // task id; "all"/empty = don't filter by task
  query?: string;
  sort?: "severity" | "time";
  // asset tree node key; selecting a node = selecting its whole subtree. empty = don't filter by asset.
  assetScope?: string;
}

// ---- Findings by asset (asset view) ----
export type FindingAssetKind = "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint" | "none";

// FindingAssetNode is a node in the asset tree. key looks like a:<id> (asset), c:<id> (company),
// r:<domain> (root domain with no asset row in the DB), __none__ (no associated asset).
export interface FindingAssetNode {
  key: string;
  parent?: string;
  kind: FindingAssetKind;
  label: string;
  asset_id?: number;
  company_id?: number;
  self: number; // number of findings directly attached to this asset
  total: number; // includes descendants, deduplicated by finding
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingAssetTree {
  nodes: FindingAssetNode[];
  finding_total: number;
  truncated: boolean;
  dropped_kinds?: string[];
}

// FINDING_UNASSIGNED_ASSET corresponds to the backend's db.FindingUnassignedAsset.
export const FINDING_UNASSIGNED_ASSET = "__none__";

// ---- Activity / sessions ----
export type ActivityKind =
  | "tool_use"
  | "tool_result"
  | "text"
  | "thinking"
  | "result"
  | "user"
  | "intent" // LLM-generated exploration objective leading a worker session (UI-synthesized)
  | "round" // planner round boundary marker (engine-emitted)
  | "usage" // live cumulative token usage (per model turn); not rendered
  | "llm_switch" // automatic/manual task-level LLM switch
  | "llm_failover" // task-level provider switch / chain exhaustion audit event
  | "intercept_request"; // user-approval request from the intercept layer

// ChatAttachment is one uploaded file: path is relative to this conversation/task working directory (i.e. the agent's CWD).
export interface ChatAttachment {
  name: string;
  path: string;
  size: number;
  abs?: string; // absolute path (returned for scope=staging temporary uploads; written into the description before creating the task)
}

export interface Activity {
  seq: number;
  intent_id?: string;
  worker: string; // session owner: planner | mainagent | work#1 ...
  ts: string;
  kind: ActivityKind;
  tool?: string;
  tool_use_id?: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  metadata?: {
    llm_transition?: LLMTransition;
  };
  source_task_id?: string;
  inherited?: boolean;
  main_seg?: number; // main-agent conversation segment (present only on worker="mainagent" rows)
  // token usage (present only on kind='result')
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface LLMAuditProfile {
  id: number;
  name: string;
  format: string;
  model: string;
}

export interface LLMTransition {
  mode: "automatic" | "manual" | "exhausted";
  reason: string;
  previous?: LLMAuditProfile;
  next?: LLMAuditProfile;
}

export interface TaskLLMResolution {
  profile_id?: number;
  name: string;
  format: string;
  model: string;
  source: "task_chain" | "agent_binding" | "user_profile" | "global_profile" | "environment" | "global";
  available: boolean;
  reason?: string;
}

export interface TaskLLMResolutions {
  mainagent: TaskLLMResolution;
  planner: TaskLLMResolution;
  worker: TaskLLMResolution;
}

// ---- Agent triggers (P3 scheduling, custom agents only) ----
export interface AgentTrigger {
  id: number;
  agent_key: string;
  enabled: boolean;
  interval_sec: number; // timer: every N seconds (0=no timer)
  on_finding: boolean; // triggered when any task produces a finding
  on_goal_met: boolean; // triggered when any task meets a goal
  on_task_timeout: boolean; // triggered when any task times out
  on_tool_call: boolean; // triggered when a selected tool is called (after it finishes)
  on_task_create: boolean; // triggered when any task is created
  interval_message: string; // independent user message for each trigger condition
  finding_message: string;
  goal_message: string;
  task_timeout_message: string;
  tool_call_message: string;
  task_create_message: string;
  tool_names: string[]; // tool keys selected for on_tool_call (at least one)
  last_fire?: string;
}

// ---- Conversations (chat page) ----
export interface ActiveFindingRetest {
  id: number;
  finding_id: string;
  conversation_id: number;
  status: "pending" | "running";
}

export interface FindingRetest {
  id: number;
  finding_id: number;
  conversation_id: number | null;
  status: "pending" | "running" | "completed" | "failed" | "stopped";
  verdict: "" | "reproduced" | "fixed" | "inconclusive";
  notes: string;
  summary: string;
  evidence: string;
  error: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface Conversation {
  id: number;
  running?: boolean; // live server state, returned with the conversation list
  agent_key: string;
  title: string;
  llm_profile_id?: number;
  pinned?: boolean;
  pinned_at?: string | null;
  created_at: string;
  updated_at: string;
}

// ---- Backend logs (/logs page) ----
export interface LogLine {
  seq: number;
  db_id?: number; // server_logs.id; present for DB-persisted lines
  ts: string;
  level: "info" | "warn" | "error";
  tag: string;
  text: string;
}

export type SessionRole = "mainagent" | "planner" | "worker" | "system";
export type SessionStatus = "running" | "paused" | "done" | "blocked" | "exhausted" | "pending" | "stopped" | "deleted";

// Daily token aggregate bucket (GET /api/tokens/daily).
export interface DailyTokenBucket {
  date: string; // "YYYY-MM-DD"
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Per-worker token usage (GET /api/exploration/tokens).
export interface TokenUsage {
  worker: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface SessionTokenUsage {
  session: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface BatchControlItem {
  id: string;
  ok: boolean;
  status?: string;
  queued?: boolean;
  error?: string;
}

// Per-task result of a bulk category change. Failure is only possible if the task was already deleted; the category write itself is atomic.
export interface BatchCategoryItem {
  id: string;
  ok: boolean;
  error?: string;
}

// Whole-task (all agents) token aggregate.
export interface TokenTotal {
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Global per-profile token spend from the llm_usage ledger (GET /api/tokens/usage).
export interface ProfileUsage {
  profile_name: string;
  calls: number;
  tasks: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  estimated_cost_usd?: number;
  cache_hit_rate?: number;
}

// One (profile, UTC day) token bucket for the dashboard's daily chart (new source).
export interface ProfileDayUsage {
  profile_name: string;
  date: string; // YYYY-MM-DD
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
}

// Response of GET /api/tokens/usage — the dashboard's "new" (llm_usage) token view.
export interface UsageStats {
  by_profile: ProfileUsage[];
  daily: ProfileDayUsage[];
}

// Per-model token usage for one task (GET /api/llm/records/by-model), from the
// always-on llm_usage metering ledger. calls = number of LLM calls on this model.
export interface ModelTokenStat {
  model: string;
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  estimated_cost_usd?: number;
  cache_hit_rate?: number;
}

export interface Session {
  id: string;
  role: SessionRole;
  title: string;
  status: SessionStatus;
  live: boolean;
  last_activity: string;
  intent_id?: string;
  source_task_id?: string;
  inherited?: boolean;
  seg?: number; // main-agent session: which conversation segment (0 = original)
}

// ---- Security ----
export interface AuditEntry {
  ts: string;
  tool: string;
  action: "allow" | "block";
  reason?: string;
  command?: string;
}

export interface Audit {
  entries?: AuditEntry[];
  attributions?: Record<string, number>;
}

// ---- Traffic ----
export interface TrafficExchange {
  id: string;
  ts: string;
  host: string;
  method: string;
  url: string;
  status: number;
  content_type: string;
  resp_len: number;
}

export interface TrafficResp {
  enabled: boolean;
  proxy?: string;
  count?: number; // global total (unfiltered)
  total?: number; // rows matching the current filter (for pagination)
  page?: number;
  size?: number;
  exchanges?: TrafficExchange[];
}

// Full raw request/response of one exchange (lazy-loaded on row select).
export interface TrafficDetail {
  req: string;
  resp: string;
  truncated?: boolean;
  binary?: boolean;
}

export interface TrafficHARImportResult {
  imported: number;
  skipped: number;
  failed: number;
  errors?: string[];
}

export interface TrafficHARExportParams {
  host?: string;
  method?: string;
  q?: string;
  body?: string;
  path?: string;
  status?: string;
  respMin?: string;
  respMax?: string;
  limit?: number;
  ids?: string[];
}

export interface TrafficReplayRequest {
  method: string;
  url: string;
  headers?: Record<string, string>;
  body?: string;
  body_base64?: string;
  follow_redirects?: boolean;
  timeout_seconds?: number;
  record?: boolean;
}

export interface TrafficReplayResponse {
  status_code: number;
  status: string;
  headers: Record<string, string[] | string>;
  body: string;
  body_base64?: string;
  truncated?: boolean;
  duration_ms: number;
  final_url?: string;
  exchange_id?: string;
}

// One distinct recorded host with its exchange count (target picker).
export interface TrafficHost {
  host: string;
  count: number;
}

// ---- Target Noise Governor ----
export type NoiseProfile = "off" | "quiet" | "balanced" | "aggressive";

export interface NoiseProfileLimits {
  profile?: NoiseProfile;
  rps_per_host: number;
  burst_per_host?: number;
  max_in_flight_per_host: number;
  max_in_flight_global: number;
  jitter_min_ms: number;
  jitter_max_ms: number;
}

export interface NoiseHostStats {
  host: string;
  requests: number;
  paced: number;
  cache_hits: number;
  backoffs: number;
  in_flight: number;
  backoff_until?: string;
}

export interface NoiseSnapshot {
  profile: NoiseProfile;
  limits: NoiseProfileLimits;
  user_agent?: string;
  hosts: NoiseHostStats[];
}

// ---- App settings (runtime toggles) ----
export interface Settings {
  traffic_capture: boolean;
  agent_traffic_binding: boolean; // Agent auto-binds traffic evidence, off by default; doesn't affect manual binding
  noise_profile?: NoiseProfile;
  llm_record: boolean; // LLM recording toggle (off by default); when off, no LLM call is recorded
  // Web search. brave_key_set / tavily_key_set reflect whether a key is stored
  // (the values are never returned). On PUT, send the corresponding field to set/clear.
  web_search_enabled: boolean;
  web_search_backend: string; // "ddgs" | "brave-free" | "tavily" | "deepseek"
  brave_key_set: boolean;
  tavily_key_set: boolean;
  // write-only: only sent on PUT to store/clear the key.
  brave_search_api_key?: string;
  tavily_search_api_key?: string;
  // Dedicated egress proxy (http/https/socks5) for reaching search endpoints; unrelated to the MITM proxy that records traffic. empty=direct.
  web_search_proxy?: string;
  // Global egress proxy (http/https/socks5, may include user:pass); all target traffic goes through it. When traffic capture is on it acts as the
  // MITM upstream; when capture is off it's injected directly into the agent's bash/WebFetch. empty=direct.
  global_proxy?: string;
  python_interpreter?: string; // python interpreter path for the custom script tool (empty=detect at runtime)
  workers?: number; // number of concurrent worker agents (default 3); takes effect for tasks started afterward
  // Task concurrency cap: upper limit on simultaneously "running" tasks. off=unlimited; when on, new tasks over the limit queue and auto-start when a slot frees.
  task_concurrency_enabled?: boolean; // default false
  task_concurrency_limit?: number; // defaults to 5 when enabled
  // LLM failover. off by default; when on, an agent with "no model specified" automatically switches to the next profile when the current one is unavailable
  // (insufficient balance/key invalid/rate-limited/service error).
  llm_pool_enabled?: boolean; // default false
  // Whether agents/tasks bound to a specific profile also fall back to the failover chain when they fail. default false = binding is exclusive.
  llm_pool_bind_fallback?: boolean;
  // Operational-constraint injection scope (both on by default): splice the task's allow/deny constraints into the corresponding agent's system prompt.
  constraints_inject_planner?: boolean;
  constraints_inject_worker?: boolean;
  // Experimental feature: noa model-driven context compaction (off by default). When on, the four kinds of platform-integrated agents (planner/
  // worker/main agent/chat) hand context compaction over to noa, replacing the built-in compaction; read once per run, takes effect for
  // runs started afterward.
  noa_compaction?: boolean;
  // ---- Vulnerability IM push (the channel itself is an independent resource, see /api/notify/*; only three global settings here) ----
  notify_enabled?: boolean; // master push switch, on by default; for one-click bleed-stop during maintenance
  notify_public_base_url?: string; // external access address for the vulnerability detail backlink; empty=messages carry no backlink
  notify_digest_interval_min?: number; // digest-mode period (minutes), default 30
  // GitHub release repository ("owner/repo") used by the in-app updater (default feelmypain/sentry).
  update_repo?: string;
  default_update_repo?: string;
}

// ---- Vulnerability IM push ----

// NotificationFilter is a channel's filter conditions; all fields are optional, absent means no filtering.
// The backend validates none of the fields: malformed config is treated as "matched" (better to over-push than miss).
export interface NotificationFilter {
  min_severity?: string; // "" | low | medium | high | critical
  task_ids?: number[]; // empty=no limit; non-empty requires an intersection with the vulnerability's tasks
  asset_ids?: number[]; // empty=no limit; non-empty requires an intersection with the vulnerability's anchored assets
  vulnclass_include?: string[]; // empty=accept all; non-empty requires the vulnerability type to match any keyword (case-insensitive substring)
  vulnclass_exclude?: string[]; // excluded if it matches any keyword (exclude takes priority over include)
  on_status_change?: boolean; // whether to also receive vulnerability disposition status change events
}

// NotificationChannel is a channel instance. config's fields vary by kind,
// and credential fields are replaced with masked values starting with "__masked__" when read — passing them back unchanged means "no change".
export interface NotificationChannel {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
  mode: "realtime" | "digest";
  config: Record<string, unknown>;
  filter: NotificationFilter;
  rate_per_min: number;
  created_at: string;
  updated_at: string;
  // secret_keys are provided by the backend per channel type; the frontend renders password boxes and the "leave empty to keep unchanged" hint accordingly,
  // without hardcoding any channel-specific knowledge.
  secret_keys: string[];
}

// NotificationKind is the channel-type metadata returned by /api/notify/meta.
export interface NotificationKind {
  kind: string;
  default_rate_per_min: number;
  secret_keys: string[];
}

export interface NotificationMeta {
  kinds: NotificationKind[];
  enabled: boolean;
  public_base_url: string;
  digest_interval_min: string;
  defaults: { digest_interval_min: number };
  stats: {
    channels: number;
    channels_on: number;
    pending: number;
    failed: number;
    sent_today: number;
    backlog_age_ms: number;
  };
}

// NotificationDelivery is a single delivery record, used for delivery history and failure resend.
export interface NotificationDelivery {
  id: number;
  finding_id: string;
  event_kind: string; // finding_created | finding_status_changed
  channel_id: number;
  channel_name: string;
  channel_kind: string;
  state: "pending" | "sending" | "sent" | "failed" | "skipped";
  attempts: number;
  last_error: string;
  batch_id?: number;
  created_at: string;
  sent_at?: string;
  next_attempt_at: string;
  title: string;
  severity: string;
}

// ---- LLM config ----
export type LLMFormat = "anthropic" | "openai" | "openai-responses" | "ollama";

export interface LLMProfile {
  id: string;
  name: string;
  format: LLMFormat;
  base_url?: string;
  proxy?: string;
  model: string;
  api_key_hint?: string;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k?: number;
  // thinking toggle (thinking.type): ""=don't send (default) | "disabled"=off | "enabled"=on
  thinking_type?: string;
  // thinking effort: ""=don't send (default) | "low"/"medium"/"high"/"xhigh"/"max"
  reasoning_effort?: string;
  is_default: boolean;
  // failover priority: higher is selected first. the active profile is always the chain head, regardless of this value.
  priority?: number;
  // true = not a failover target (can still be explicitly bound and used by an agent/task).
  pool_exclude?: boolean;
  // true (default) = streaming (SSE) | false = truly non-streaming (stream:false, returned all at once).
  streaming?: boolean;
  // output limit for a single reply (tokens). 0 = don't send this field, let the server default decide.
  // note the distinction from context_window_k: the latter is the model's total capacity, used only locally for the compaction threshold.
  max_tokens?: number;
  // which request field name the limit uses, only meaningful for format="openai":
  // ""=max_tokens (default) | "max_completion_tokens" (OpenAI reasoning models only accept this)
  max_tokens_field?: string;
  // custom session header name: when non-empty, each request carries this HTTP header, with the value being the current session/intent's session id.
  // ""=don't send. for gateways that do prompt caching/sticky routing by session-id header.
  session_header_key?: string;
  // this profile's override of retries (connect/empty-response/same-provider safety window). empty/all 0 = follow the global policy.
  retry?: LLMRetryOverride;
  // Optional USD per 1M token pricing overrides (0/unset = built-in model catalog pricing).
  input_cost_per_mtok?: number;
  output_cost_per_mtok?: number;
  cached_input_cost_per_mtok?: number;
  zero_cost?: boolean;
}

// ---- LLM retry policy ----
// The two knobs of one retry layer. Both treat "0 = unconfigured":
//   attempts    0=use default count | -1=disable this layer's retries | >0=retry count
//   interval_ms 0=use the default exponential backoff | >0=use this fixed millisecond interval
export interface LLMRetryRule {
  attempts: number;
  interval_ms: number;
}

// The three layers a single LLM profile can override (all "follow the endpoint" retries).
export interface LLMRetryOverride {
  connect: LLMRetryRule; // connect retries: connection reset/timeout/429/5xx, before the stream starts
  empty: LLMRetryRule; // empty-response retries: completed but no content at all (openai format only)
  stream: LLMRetryRule; // same-provider safety-window retries: stream replay before any output is delivered
}

// Global policy = the defaults for the three layers above + two layers that are global-only:
//   breaker failover circuit breaker (attempts=after how many consecutive transient failures to trip, interval_ms=fixed cooldown duration)
//   intent  intent rerun (the whole intent reruns after a worker ends in model_error)
export interface LLMRetryPolicy extends LLMRetryOverride {
  breaker: LLMRetryRule;
  intent: LLMRetryRule;
}

// ---- LLM failover ----
// A profile's position and health in the failover chain. state:
//   ok       healthy
//   degraded has consecutive failures but hasn't reached the breaker threshold
//   tripped  tripped, skipped during cooldown (cooldown_secs is the remaining seconds)
export interface LLMPoolMember {
  profile_id: string;
  name: string;
  model: string;
  format: string;
  priority: number;
  active: boolean; // whether this is the current active profile (always the chain head)
  excluded: boolean; // pool_exclude: doesn't participate in failover
  state: "ok" | "degraded" | "tripped";
  fails: number;
  trips: number;
  cooldown_secs: number;
  last_error?: string;
  last_at?: string;
}

export interface LLMPoolStatus {
  enabled: boolean;
  bind_fallback: boolean;
  chain: LLMPoolMember[];
}

// ---- Agents ----
export interface Agent {
  id: string;
  key: string; // built-in: goals/planner/mainagent/worker; custom: a user-defined key
  name: string;
  description?: string;
  role: string;
  builtin: boolean;
  enabled: boolean;
  llm_profile_id?: number | null; // bound LLM profile; null/absent = follow task/session/global
  max_turns?: number; // 0 = unlimited
  run_seconds?: number; // wall-clock cap for a single worker run (seconds); 0 = unlimited
  web_search?: boolean; // whether web search is enabled (gated by the system-wide global switch)
  interactive_shell?: boolean; // whether the interactive shell is enabled (persistent PTY session tool family)
  // P3 post-trigger handling strategy (only meaningful for custom agents)
  trigger_run_mode?: "serial" | "parallel"; // serial queue / each trigger spawns its own concurrent session
  trigger_merge_mode?: "by_task" | "all" | "none"; // serial only: merge same-task / merge all / no merge
  trigger_max_parallel?: number; // parallel only: concurrency cap per agent; 0=unlimited
  // binding counts (only returned by the list endpoint): visible MCP / visible Skill / bound tools
  mcp_count?: number;
  skill_count?: number;
  tool_count?: number;
}

export interface PromptVar {
  name: string;
  description: string;
  example: string;
  source: "exploration" | "runtime" | "distilled";
}

export interface PromptVersion {
  version: number;
  ts: string;
  note: string;
  template_text: string;
}

export interface AgentDetail {
  agent: Agent;
  prompt: string;
  variables: PromptVar[];
  versions: PromptVersion[];
  visibility: { mcp: number[]; skill: string[] };
  // bindable LLM profile candidates (for the "default model" dropdown); current binding is in agent.llm_profile_id
  llm_profiles?: { id: number; name: string; model: string; is_default: boolean }[];
  wrapup_prompt?: string; // saved wrap-up prompt (empty=use built-in default)
  wrapup_default?: string; // built-in default wrap-up prompt (placeholder/restore default)
  wrapup_max_turns?: number; // saved wrap-up turn count (0=use built-in default)
  wrapup_max_turns_default?: number; // built-in default wrap-up turn count (for the "0=default N" hint)
  // task-level timeout wrap-up prompt (only shown for worker/planner when task_timeout_wrapup_supported=true)
  task_timeout_wrapup_supported?: boolean;
  task_timeout_wrapup_prompt?: string;
  task_timeout_wrapup_default?: string;
  task_timeout_wrapup_max_turns?: number;
  task_timeout_wrapup_max_turns_default?: number;
}

// ---- MCP ----
export interface MCPServer {
  id: number;
  name: string;
  transport: "stdio" | "http" | "sse";
  command?: string;
  args: string[];
  env: Record<string, string>;
  url?: string;
  enabled: boolean;
  insecure?: boolean; // http: skip TLS cert verification (self-signed servers)
  tools?: string[]; // mcp_tools_cache (names only, for the count)
}

export interface MCPTool {
  name: string;
  description: string;
}

// ---- Skills ----
// Fields align with the agentskills.io open specification.
// description covers both "what the skill does" and "when to use it".
export interface SkillItem {
  name: string; // unique key = directory name
  description?: string; // required per spec; covers what + when to use
  license?: string; // optional: SPDX identifier or free text
  compatibility?: string; // optional: environment requirements
  mcps?: string[]; // MCP server names this skill unlocks on load
  files: string[]; // files in the skill directory
  // call stats (skill_usage ledger). a skill never called: calls=0, last_used absent.
  calls: number;
  tasks: number; // number of tasks that loaded it (chat sessions not counted)
  usage_agents: string[]; // agent keys that loaded it
  last_used?: string;
}

// SkillCall is a single Skill() call (the recent-call list for one skill).
export interface SkillCall {
  ts: string;
  agent_key: string;
  task_id: number; // 0 = non-task context (chat session)
  session_id: string;
  args_len: number;
}

// MissingSkill is a skill that was named but doesn't exist — the "wanted but not available" gap.
export interface MissingSkill {
  skill: string;
  calls: number;
  agents: string[];
  last_used?: string;
}

// ---- Tools (built-in tool catalog) ----
// key + handler live in Go; only these fields are page-editable. system tools lock
// the key and the parameter *structure* (name/type/required) — the per-param
// description/default and the agent binding are what move.
export interface Tool {
  key: string;
  system: boolean;
  description: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  schema: Record<string, any>; // full JSON-Schema (object with properties)
  agents: string[]; // bound agent keys
  enabled: boolean;
  kind?: "builtin" | "shell" | "command" | "script" | "http"; // custom tool type
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  exec?: Record<string, any>; // custom tool execution spec (kind!=builtin)
  deferred?: boolean; // deferred schema (SearchExtraTools/ExecuteExtraTool)
  calls?: number; // persistent runtime invocation count (older APIs may omit it)
}

// ---- Stats ----
export interface Stats {
  assets: number;
  asset_counts?: Record<string, number>;
  traffic?: number;
  traffic_enabled?: boolean;
  engine_mode: EngineMode;
  llm_configured: boolean;
  roe_enabled: boolean;
  findings_confirmed: number;
  active_task?: Partial<Task>;
}

export interface UserAccountDetail {
  username: string;
  role: string;
  llm_profile_id?: number | null;
}

// ---- Auth & Admin User Management ----
export type PermissionKey =
  | "tasks:run"
  | "chat:use"
  | "findings:manage"
  | "assets:manage"
  | "workspace:write"
  | "traffic:view"
  | "logs:view"
  | "models:manage"
  | "agents:manage"
  | "guardrails:manage"
  | "settings:manage"
  | "users:manage";

export interface AuthMe {
  username: string;
  role: "owner" | "user" | string;
  enabled: boolean;
  permissions: string[];
  llm_profile_id?: number | null;
  max_concurrent_tasks: number;
  workspace_root: string;
}

export interface AdminUser {
  username: string;
  role: "owner" | "user" | string;
  enabled: boolean;
  permissions: string[];
  llm_profile_id?: number | null;
  max_concurrent_tasks: number;
  notes: string;
  created_at: string;
  updated_at: string;
  last_login_at?: string | null;
  workspace_path: string;
  workspace_files: number;
  workspace_bytes: number;
  tasks_total: number;
  tasks_running: number;
  tasks_paused: number;
  findings_total: number;
  conversations_total: number;
  tokens_total: number;
}

export interface AdminCreateUserInput {
  username: string;
  password: string;
  role: "owner" | "user";
  enabled: boolean;
  permissions: string[];
  llm_profile_id?: number | null;
  max_concurrent_tasks: number;
  notes: string;
}

export interface AdminUpdateUserInput {
  role?: "owner" | "user";
  enabled?: boolean;
  permissions?: string[];
  llm_profile_id?: number | null;
  set_llm_profile?: boolean;
  max_concurrent_tasks?: number;
  notes?: string;
  password?: string;
}

export interface AdminUserActivity {
  user: AdminUser;
  tasks: Task[];
  findings: Finding[];
  conversations: Conversation[];
  workspace: {
    path: string;
    files: number;
    bytes: number;
    entries: WorkspaceEntry[];
  };
}

export interface AdminAuditLog {
  id: number;
  actor: string;
  action: string;
  target: string;
  detail: Record<string, unknown>;
  ip: string;
  created_at: string;
}

export interface AdminWorkspaceReadResp {
  path: string;
  size: number;
  content: string;
  binary?: boolean;
  too_large?: boolean;
}

// ---- Intercept Rules ----
export type InterceptAction = "allow" | "deny" | "ask";
export type InterceptMatchTarget = "tool_name" | "tool_input";
export type InterceptMatchType = "string" | "regex" | "argv";
export type InterceptRiskLevel = "low" | "medium" | "high";

export interface InterceptBatchDecisionResult {
  updated?: number;
  succeeded?: number;
  failed?: number;
  results?: { id: number; ok: boolean; error?: string }[];
}

export interface InterceptRule {
  id: number;
  name: string;
  enabled: boolean;
  priority: number;
  match_target: InterceptMatchTarget;
  match_type: InterceptMatchType;
  pattern: string;
  action: InterceptAction;
  message: string;
  timeout_enabled: boolean;
  timeout_seconds: number;
  timeout_action: "deny" | "allow";
  created_at: string;
  updated_at: string;
}

// ---- Asset Intercept Rules (asset interception: global blacklist) ----
export type AssetInterceptKind =
  | "exact_domain"
  | "exact_ip"
  | "exact_url"
  | "fuzzy_domain"
  | "fuzzy_ip"
  | "fuzzy_url"
  | "cidr";

// action is only used for task-level rules: block=intercept (forbid testing) allow=permit (whitelist).
export type AssetInterceptAction = "block" | "allow";

// Input item for a task-level asset interception/allow rule (used by task creation and task detail editing).
export interface AssetInterceptRuleInput {
  action: AssetInterceptAction;
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  enabled: boolean;
}

export interface AssetInterceptRule {
  id: number;
  enabled: boolean;
  action?: AssetInterceptAction; // global rules don't carry this field (always interception); task-level rules distinguish block/allow
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  builtin: boolean;
  created_at: string;
  updated_at: string;
}

export interface InterceptPending {
  decision_source?: "rule" | "model" | "unknown" | "";
  id: number;
  rule_id?: number;
  conversation_id?: number;
  task_id?: string;
  agent_name: string;
  tool_name: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  tool_input: Record<string, any>;
  status: "pending" | "allowed" | "denied" | "timeout";
  risk_level?: InterceptRiskLevel;
  suggested_argv_prefix?: string;
  reason: string; // rule message or the model's judgment reason (model judgments carry a [模型] prefix)
  decided_at?: string;
  created_at: string;
}

// JudgeConfig: global config for the model fallback approval (the model judges only when no interception rule matched).
export interface JudgeConfig {
  enabled: boolean;
  profile_id: number; // 0 = follow the active/default profile
  prompt: string; // judgment prompt; when GET hasn't set it, the backend fills in the full built-in template
  timeout_seconds: number; // model call timeout
  fail_action: "allow" | "ask" | "deny"; // fallback when the model errors/times out/can't be parsed
  ask_timeout_seconds: number; // approval wait timeout after the model judges ask and escalates to a human
  ask_timeout_action: "allow" | "deny"; // default action after the approval times out
}

// JudgeUsage: cumulative token usage for the model fallback approval (judge channel) + a daily series for the last N days.
export interface JudgeDayUsage {
  date: string; // YYYY-MM-DD (UTC)
  calls: number;
  input_tokens: number;
  output_tokens: number;
}
export interface JudgeUsage {
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  daily: JudgeDayUsage[];
}

export interface InterceptApprovalFilter {
  status?: InterceptPending["status"];
  decision_source?: "rule" | "model" | "unknown";
}

// InterceptApprovalRow enriches InterceptPending with conversation/task and rule context.
export interface InterceptApprovalRow extends InterceptPending {
  conv_title: string; // "" if no linked conversation
  conv_agent_key: string; // "" if no linked conversation
  rule_name: string; // "" if rule was deleted
}

// ── Asset sync (ScopeSentry data source) ──────────────────────────────────────
export interface SSProject {
  id: string; // MongoDB ObjectID — used as filter.project
  name: string;
  logo?: string;
  AssetCount?: number;
  tag?: string;
}

export interface SSTask {
  id: string;
  name: string; // used as filter.task
  status?: number;
  progress?: number;
  creatTime?: string;
  endTime?: string;
}

// ConvTokenSummary — one conversation's token total (+ profile/date) for merging
// chat usage into the dashboard token stats. GET /api/tokens/conversations.
export interface ConvTokenSummary {
  llm_profile_id: number | null;
  created_at: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// ---- Command recording (Bash execution history) ----
export interface CommandRecord {
  id: number;
  exploration_id: number;
  worker: string;
  tool: string;
  command: string; // raw tool input (JSON)
  output: string;
  is_error: boolean;
  created_at: string;
}

// Call stats for a single tool (/commands/stats); errors is the number of failures among them.
export interface ToolStat {
  tool: string;
  total: number;
  errors: number;
}

// ---- LLM recording ----
export interface LLMRecordItem {
  id: number;
  ts: string;
  model: string;
  profile_name: string;
  session_id: string;
  task_id: string;
  worker: string;
  latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  cache_read: number;
  cache_write: number;
  estimated_cost_usd?: number;
  cache_hit_rate?: number;
  status: string;
  error?: string;
}

export interface LLMRecordDetail extends LLMRecordItem {
  request_body: string;
  response_body: string;
  // the actual HTTP wire bytes the provider sent/received: the request is the complete body emitted by buildBody() (including tool
  // schemas), the response is the raw SSE frames. the request_body/response_body above are the normalized view,
  // dropping tool schemas and tool_use blocks. empty for old records.
  raw_request?: string;
  raw_response?: string;
}

// One distinct task with its LLM-record count (task picker on the records page).
export interface LLMTask {
  task_id: string;
  count: number;
}

// The exact JSON sent to the review model, retained for all model verdicts.
export interface InterceptReviewInput {
  version: number;
  background?: {
    // worker_summary is retained only for immutable v2/v3 snapshots.
    source: "user_message" | "worker_summary";
    text: string;
    truncated?: boolean;
  };
  // Version 1 snapshots are immutable and remain readable in historical audits.
  task?: {
    task_id: number;
    description: string;
    goal: string;
    constraints: { id: number; kind: string; text: string; origin: string; created_at: number }[];
    truncated?: boolean;
  };
  working_directory?: string;
  worker_intent?: string;
  turn_input?: string;
  background_truncated?: boolean;
  // Legacy v1/v2 snapshots only; v3 never sends execution history.
  history?: {
    tool_use_id: string;
    tool: string;
    arguments_preview: string;
    result: string;
    status: "succeeded" | "failed";
    truncated?: boolean;
  }[];
  history_truncated?: boolean;
  correlation?: "exact" | "ambiguous" | "unavailable";
  tool_name: string;
  arguments: Record<string, unknown>;
}

// Immutable review snapshot plus separately recorded execution outcome.
export interface InterceptAudit {
  model_input?: InterceptReviewInput;
  model_input_digest?: string;
  run_id?: string;
  tool_use_id?: string;
  correlation: "exact" | "ambiguous" | "unavailable";
  input_digest: string;
  user_message: string;
  user_truncated?: boolean;
  context:
    | { kind: string; tool?: string; tool_use_id?: string; text: string; is_error?: boolean; truncated?: boolean }[]
    | null;
  context_truncated?: boolean;
  captured_at: string;
  model_fallback?: boolean;
  initial_action: "allow" | "ask" | "deny";
  initial_reason: string;
  effective_action?: "allow" | "deny";
  decision_reason?: string;
  rule_name?: string;
  config_digest?: string;
  profile_id?: number;
  execution_status: "not_started" | "not_executed" | "awaiting_result" | "succeeded" | "failed" | "unknown";
  output?: string;
  output_truncated?: boolean;
  execution_ended_at?: string;
}
export interface InterceptDetail extends InterceptApprovalRow {
  audit: InterceptAudit | null;
}

export type TrafficEvidenceRole = "baseline" | "proof" | "verification" | "supporting";
export interface TrafficEvidenceRef {
  traffic_id: string;
  role?: TrafficEvidenceRole;
  note?: string;
}
export interface TrafficEvidenceSnapshot {
  id: string;
  source_traffic_id: string;
  captured_at: number;
  url: string;
  method: string;
  status: number;
  content_type: string;
  req_head?: string;
  resp_head?: string;
  req_hash: string;
  resp_hash: string;
  req_len: number;
  resp_len: number;
}
export interface FindingTrafficBinding {
  id: string;
  finding_id: string;
  snapshot_id: string;
  role: TrafficEvidenceRole;
  note: string;
  position: number;
  created_at: string;
  snapshot: TrafficEvidenceSnapshot;
}
export interface FindingTraffic {
  finding_id: string;
  version: number;
  report_version: number;
  bindings: FindingTrafficBinding[];
}
export interface EvidenceBodyPreview {
  content: string;
  offset: number;
  total: number;
  next_offset: number;
  truncated: boolean;
  binary: boolean;
}
export interface FindingTrafficDetail {
  binding: FindingTrafficBinding;
  request: EvidenceBodyPreview;
  response: EvidenceBodyPreview;
}

/** GET /api/update/check — comparison result between the current version and GitHub's latest stable release. */
export interface UpdateCheck {
  /** currently running version; dev builds are "dev" or a suffixed git describe form. */
  current: string;
  /** runtime form. under docker, a swap only affects the container's writable layer; rebuilding the container reverts to the image version. */
  mode: "docker" | "binary";
  os: string;
  arch: string;
  repo: string;
  default_repo?: string;
  /** whether a rollback-able previous version exists (sentry.old). */
  has_backup: boolean;
  /** the conclusion of the self-update bootstrap at this startup (swap failed / rolled back, etc.); empty when nothing happened. */
  boot_notice?: string;
  rolled_back?: boolean;
  /** reason given when querying GitHub failed; in that case none of the fields below will be present. */
  error?: string;
  latest?: string;
  notes?: string;
  html_url?: string;
  published_at?: string;
  /** the release asset name for the current platform, and whether that Release actually shipped it. */
  asset?: string;
  asset_available?: boolean;
  size?: number;
  has_update?: boolean;
  /** whether the two version numbers are comparable; false for dev builds, which disables one-click update. */
  comparable?: boolean;
  /** explanation when comparable is false. */
  reason?: string;
}

/** one update-progress event pushed by /api/update/stream. */
export interface UpdateProgress {
  phase: "idle" | "downloading" | "verifying" | "extracting" | "staged" | "failed";
  /** only meaningful during the download stage (0-100); -1 in other stages. */
  percent: number;
  message: string;
  version?: string;
  error?: string;
}

// Original execution selected from an approval, never submitted to the reviewer.
export interface InterceptExecution {
  conversation_id: number | null;
  task_id: string | null;
  session: string;
  seq: number;
  items: Activity[];
}
