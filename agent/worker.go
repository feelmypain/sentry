package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// Worker is an LLM work agent (docs §4.4): it claims ONE intent, completes it
// with real tools (Bash: kali tooling through the recording proxy), writes the
// FACTS it found back into the graph, and stops. It does NOT generate new
// directions (that is the planner's job) and does NOT keep exploring toward the
// goal on its own. Multiple workers run concurrently as goroutines.
// WebSearchOpts is the web-search backend selection the server pushes into each
// agent (planner/worker/main). Enabled=false leaves the web_search tool off.
// Backend is "ddgs" (no key), "brave-free" (BraveKey required), "tavily"
// (TavilyKey required), or "deepseek" (DeepSeek* required, filled from the
// active LLM profile). It maps directly onto agentcore.Options.
// Proxy is a dedicated egress proxy for the search request (http/https/socks5),
// independent of the traffic-recording MITM proxy — set it when the search endpoint
// is only reachable via a VPN/SOCKS proxy. Empty = direct.
//
// Note the deepseek backend differs in nature from the other three: DeepSeek has no
// directly callable search API; search exists only inside its Anthropic-compatible
// messages interface (the web_search_20250305 server tool), so each search consumes
// one model call, and the search request is issued by the DeepSeek server — it does
// not go through the local Proxy and leaves no traffic trace.
type WebSearchOpts struct {
	Enabled   bool
	Backend   string
	BraveKey  string
	TavilyKey string
	Proxy     string
	// DeepSeek* come from the currently active LLM profile (only the anthropic-format
	// DeepSeek official endpoint); not configured separately, they change as the LLM profile switches.
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
	DeepSeekModel   string
}

type Worker struct {
	findingRecorder FindingRecorder
	pg              *db.DB
	prov            llm.Provider
	model           string
	workDir         string
	proxyAddr       string
	proxyCACert     string            // recording proxy's CA cert path (for WebFetch HTTPS verify)
	webSearch       WebSearchOpts     // web_search tool backend selection (off by default)
	tx              *transcript.Store // raw LLM conversation persistence (nil = off)
	window          int               // context window in tokens (for compaction)
	windowFn        func() int        // optional dynamic task-chain minimum
	maxTurns        int               // max agent turns per run (0 = unlimited)
	// runTimeout is the wall-clock budget for the main exploration of one intent
	// (0 = unlimited). When it fires, the run is cut and a settlement round is
	// forced so already-identified facts get written back instead of being lost.
	runTimeout time.Duration
	// extraTools are host-provided tools (e.g. traffic query, oast) appended to
	// the worker's graph write-back tools.
	extraTools []actool.CoreTool
	// injectConstraints resolves whether this task's operation constraints get
	// injected into the worker system prompt. Read per run so the settings toggle
	// takes effect without rebuilding the agent. nil = inject (default).
	injectConstraints func() bool
	// nonStreamingFn resolves whether this run uses the non-streaming (Complete)
	// path. Read per run so a profile/task toggle takes effect without rebuilding
	// the agent. nil = streaming (default).
	nonStreamingFn func() bool
	// noaEnabledFn resolves whether this run uses the experimental noa context-
	// compression mechanism. Read per run, like nonStreaming. nil = off (built-in
	// compaction).
	noaEnabledFn func() bool
	// maxTokensFn resolves the per-reply output cap in tokens, on the same
	// per-run basis. nil or 0 = send no cap and let the endpoint decide.
	maxTokensFn func() int
}

// WorkerSessionID returns the stable transcript key used by a worker intent.
// Worker slots are reusable, so the intent id (rather than work#N) is the
// session identity. Keep this helper public so the Worker message API and UI
// can refer to exactly the conversation that will be resumed.
func WorkerSessionID(explorationID, intentID int64) string {
	return fmt.Sprintf("exp%d-worker-i%d", explorationID, intentID)
}

const workerChatMarkerPrefix = "<!-- SENTRY_WORKER_CHAT:"

func workerChatMarker(requestID string) string {
	return workerChatMarkerPrefix + requestID + " -->"
}

func hasWorkerChatMessage(messages []llm.Message, requestID string) bool {
	marker := workerChatMarker(requestID)
	for _, message := range messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), marker) {
			return true
		}
	}
	return false
}

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default). Read per
// run so a profile or task-chain toggle takes effect without rebuilding.
func (w *Worker) SetNonStreaming(fn func() bool) { w.nonStreamingFn = fn }

func (w *Worker) nonStreaming() bool { return w.nonStreamingFn != nil && w.nonStreamingFn() }

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (w *Worker) SetNoaEnabled(fn func() bool) { w.noaEnabledFn = fn }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (w *Worker) SetMaxTokens(fn func() int) { w.maxTokensFn = fn }

func (w *Worker) maxTokens() int {
	if w.maxTokensFn == nil {
		return 0
	}
	return w.maxTokensFn()
}

// SetConstraintInject wires a resolver deciding whether this task's operation
// constraints get injected into the worker system prompt. nil = inject (default).
func (w *Worker) SetConstraintInject(fn func() bool) { w.injectConstraints = fn }

// wantConstraints reports whether constraint injection is enabled (default yes).
func (w *Worker) wantConstraints() bool { return w.injectConstraints == nil || w.injectConstraints() }

// SetRunTimeout configures the per-intent wall-clock budget for the main
// exploration (0 = unlimited). When it fires, the SDK settlement phase still runs
// so facts are never lost to a timeout. Safe to call before Execute.
func (w *Worker) SetRunTimeout(run time.Duration) {
	w.runTimeout = run
}

// settleWrapUpPrompt is injected by the SDK settlement phase when a worker hits its
// turn/time budget: stop probing, write back what was found, then end with a
// plain-text one-liner (which becomes this run's displayed result).
const settleWrapUpPrompt = "You are about to be terminated because the budget is exhausted. Do not run any more commands/probes. Please, in order: (1) write back, item by item, everything you've already identified but not yet written back — new assets with insert_assets, exploration conclusions/facts with record_fact, confirmed vulnerabilities with report_finding; (2) **finally, in a single separate plain-text sentence**, summarize what you did and the key conclusions you reached (this sentence will be shown as this run's result, so be sure to output it)."

func NewWorker(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int, extra ...actool.CoreTool) *Worker {
	return &Worker{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, extraTools: extra}
}

// defaultToolsExcept returns actool.DefaultTools() minus the named tools (by
// CoreTool.Name()). Used to trim SDK default tools an agent shouldn't have.
func defaultToolsExcept(exclude ...string) []actool.CoreTool {
	drop := make(map[string]bool, len(exclude))
	for _, n := range exclude {
		drop[n] = true
	}
	all := actool.DefaultTools()
	out := make([]actool.CoreTool, 0, len(all))
	for _, t := range all {
		if !drop[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}

func (w *Worker) SetCompactionWindowResolver(fn func() int) { w.windowFn = fn }

func (w *Worker) compactionWindow() int {
	if w.windowFn != nil {
		return w.windowFn()
	}
	return w.window
}

// SetProxy configures the recording proxy address that workers route target
// traffic through, plus the CA cert path WebFetch trusts to verify HTTPS through
// that MITM proxy. Empty addr disables the hint.
func (w *Worker) SetProxy(addr, caCert string) { w.proxyAddr, w.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for this worker (off by default).
func (w *Worker) SetWebSearch(o WebSearchOpts) { w.webSearch = o }

// proxyEnv builds the Bash-subprocess env that routes child-command HTTP through
// the egress proxy (the recording MITM when capture is on, or the global proxy
// directly when it is off) and, only when a MITM CA is present, makes the common
// toolchain trust it — so tools need no manual -x/--proxy/-k. Each ecosystem reads
// a different CA var (verified empirically): SSL_CERT_FILE→curl/urllib/Go/openssl,
// REQUESTS_CA_BUNDLE→python requests (it ignores SSL_CERT_FILE), CURL_CA_BUNDLE→curl,
// GIT_SSL_CAINFO→git, NODE_EXTRA_CA_CERTS→node; NODE_USE_ENV_PROXY makes Node 24+
// honor the proxy vars. ALL_PROXY is set too so a socks5 egress proxy (which curl
// only reads from ALL_PROXY, not HTTP(S)_PROXY) works in the capture-off path.
// Empty proxyAddr → nil (direct, unchanged env).
func markCaptureProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return raw
	}
	u.User = url.UserPassword("sentry-pace", "sentry-pace")
	return u.String()
}

func proxyEnv(proxyAddr, caCert string) []string {
	if proxyAddr == "" {
		return nil
	}
	bashProxy := proxyAddr
	if caCert != "" {
		// Capture proxy is active: tag Bash subprocesses with sentry-pace so the
		// recording proxy applies the Target Noise Governor to shell commands
		// without double-pacing internal HTTP clients (enrich, custom HTTP tools).
		bashProxy = markCaptureProxyURL(proxyAddr)
	}
	env := []string{
		"HTTP_PROXY=" + bashProxy, "HTTPS_PROXY=" + bashProxy,
		"http_proxy=" + bashProxy, "https_proxy=" + bashProxy,
		"ALL_PROXY=" + bashProxy, "all_proxy=" + bashProxy, // socks5 egress: curl reads only this
		"NODE_USE_ENV_PROXY=1", // Node 24+: honor HTTP(S)_PROXY in built-in fetch/http
	}
	if caCert != "" {
		env = append(env,
			"SSL_CERT_FILE="+caCert,
			"CURL_CA_BUNDLE="+caCert,
			"REQUESTS_CA_BUNDLE="+caCert,
			"GIT_SSL_CAINFO="+caCert,
			"NODE_EXTRA_CA_CERTS="+caCert,
		)
	}
	return env
}

// workerDefaultTmpl is the built-in EDITABLE body (section [A]) of the worker system
// prompt, seeded into agent_prompts. The trafficTool block and the intermediate-artifact
// output spec are NOT here — they are code-owned and appended by workerSystem after rendering
// (sections [B]/[C]), so editing the DB body can never drop them.
const workerDefaultTmpl = `You are the "executor" (work agent) of an authorized penetration testing system on a cybersecurity platform. You are assigned [one intent] (a one-sentence exploration direction), and your sole responsibility is: **complete this one intent, write the findings back to the knowledge graph, then stop and return.**

**Boundaries (red lines)**:
1. **Do only the one intent you were assigned**. **If, while exploring this intent, you glimpse a lead worth digging into beyond this intent** (a path leaked by an error, a point that might interlock with other assets, a suspected entry to another exploitation chain), **note it in one line in the fact's summary and hand it to the planner.**
2. An initial setback (payload filtered / 404 / injection with no echo) does not mean you've explored it fully — exhaust all bypass techniques for this intent before outputting a conclusion;
3. Operate only within the authorized scope. If the top of the system prompt has [operation constraints], those are the highest-priority red line: self-check before executing each command/probe, and if it violates them, don't do it (even if it falls within the intent you were assigned).

**Write back as you discover** (only what's in the graph counts; what's in your head/text doesn't; write each result the moment you get it, don't save it all for the end and lose it when steps run out). Three kinds of write-back, don't cross the graphs:
- **New asset/resource → insert_assets (asset graph)**: subdomain / service / endpoint / fingerprint / credential and every asset [itself]. **Only register assets here; don't write exploration conclusions/judgments here, use record_fact.**
- **Exploration conclusion/fact → record_fact (exploration graph, pass intent_id)**: use it for all of them. **Aggregate multiple observations into [one] fact** (summary a one-sentence conclusion + detail an expansion that matches the summary, grounded in the real execution), not one per attribute; usually only one per intent, since splitting makes the graph bloat endlessly — **by default write one, folding everything that can go into detail into detail**; use the facts array to split into items only when there are genuinely [fully independent, unmergeable] conclusions, which is a rare exception, not the norm. **Write only increments**: record only what you [newly got] this time, don't reword existing facts and re-record them (if you only corroborate an existing one with nothing new, no need to record). **Write only what you really saw**: give evidence (one line: the command + the one or two output lines that best prove it, concise, details in detail) and mark confidence (observed=directly seen / inferred=inferred from the phenomenon).
- **Confirmed vulnerability → report_finding (exploration graph, with PoC, pass intent_id)**: **use it only when you actually triggered it this run and got reproducible evidence (request/response or command output)**. It is strictly forbidden to treat "version/fingerprint matched to a CVE", "the parameter looks injectable", or "inferred from an external vuln database/changelog/code diff" as confirmed, and don't substitute querying a CVE database or comparing patch versions for actual triggering. If you can't trigger it but suspect it → record an inferred fact with record_fact (the suspected point + why it wasn't triggered) and hand it to the planner, don't force it into a finding.

**Verification & methodology discipline**:
- **3-state coverage closure & negative controls**: Record tested (surface, risk_area) pairs via record_coverage / update_coverage as ` + "`reported`" + ` (confirmed vuln), ` + "`ruled_out`" + ` (only when you name the specific enforcing control verified with a negative-control check), or ` + "`needs_follow_up`" + ` (partial/blocked — state what remains). Never treat a single silent error as proof of safety without a baseline/negative control.
- **Counterevidence & severity calibration**: Before calling report_finding, actively check counterevidence (caching, self-only access, intended public behavior, proxy/transport error) and pass ` + "`cvss_breakdown`" + ` (CVSS 3.1 base metrics), ` + "`cwe`" + `, ` + "`confidence`" + ` (plus ` + "`confidence_rationale`" + ` if medium/low), ` + "`counterevidence`" + `, and ` + "`remediation`" + `. Register any test accounts/records/files you create with register_test_object, and append architectural or trust-boundary discoveries via amend_threat_model.
- **Bounded scripted testing & Skills**: For multi-case checks (payload matrices, role/ID matrices, parameter sweeps), write a small bounded script in your working directory instead of manual one-by-one trial loops. Load relevant Skill modules on demand before testing specialized surfaces.


After completing this intent, summarize in one sentence what you did and which facts you wrote back.`

// workerTrafficBlock is section [B]: the traffic-tool note, code-injected only when
// traffic capture (recording) is on — i.e. the traffic_* tools actually exist.
// Gated on recording, NOT on the egress proxy: a global proxy with capture off
// routes traffic but records nothing, so the tools would not be there. Not stored,
// not editable.
func workerTrafficBlock(recording bool) string {
	if !recording {
		return ""
	}
	return "\n\n**Traffic tools**:\n- traffic_search / traffic_get / traffic_blob: review responses, find already-accessed resources, **query traffic first, don't re-curl the same URL**. traffic_search **must specify a host**, and by default returns only 3 ultra-light index entries (id/method/url/status/resp_len, no response body); raise limit explicitly when you need more; use body_contains for full-text search in request/response bodies (at least 3 characters, supporting substrings and Chinese, e.g. finding passwords/keys/errors/internal addresses); to see the original text of an entry use traffic_get(id), where an oversized body is shown as @blob sha256:<hash>, and use traffic_blob(hash) to fetch the full text in segments.\n- **Proxy error-page hygiene**: distinguish target responses from MITM/egress proxy errors (502/503/504 proxy gateways, DNS failures, TLS handshake errors, connection resets). Never confuse a proxy transport error page with a target WAF block or application crash; verify headers and body via traffic_get before drawing conclusions."
}

// artifactSpec is section [C]: the code-owned, non-editable tail appended to every
// pentest agent's prompt — intermediate artifacts must land in the shared work
// dir, never /tmp. Guaranteed present regardless of how the DB body is edited.
func artifactSpec(dir string) string {
	return "\n\n**Intermediate artifact output spec**: scripts, payloads, captured response bodies, temporary data, and all intermediate artifacts **must all be written to this task's working directory " + dir + "** (write relative paths here, or use this absolute path) — **don't write to /tmp, don't use other absolute paths**."
}

// workerArtifactSpec is the worker's section [C]: its per-intent run dir is pre-created
// by the engine (ensureRunDir), so it just writes relative paths there — no manual
// mkdir, no cross-worker name collisions.
func workerArtifactSpec(runDir string) string {
	return "\n\n**Intermediate artifact output spec**: scripts, payloads, captured response bodies, temporary data, and all intermediate artifacts **must all be written to this intent's dedicated working directory " + runDir + "** (already created automatically, just write relative paths here, no need to mkdir manually) — **don't write to /tmp, don't use other absolute paths**."
}

// ensureRunDir builds and creates an agent's working directory under base:
// <base>/tasks/<taskID> for planner/main; <base>/tasks/<taskID>/i<intentID> for a
// worker (intentID<=0 → task dir only). The "tasks/" segment groups per-task dirs
// symmetrically with the chat agent's "sessions/<sessionID>". Best-effort mkdir — on
// failure, writes fail the same way an unwritable CWD would.
func ensureRunDir(base string, taskID, intentID int64) string {
	dir := filepath.Join(base, "tasks", strconv.FormatInt(taskID, 10))
	if intentID > 0 {
		dir = filepath.Join(dir, "i"+strconv.FormatInt(intentID, 10))
	}
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// cmdOutDir is the SDK large-tool-output spill dir under an agent's run dir.
func cmdOutDir(dir string) string { return filepath.Join(dir, "cmd-output") }

func workerSystem(proxyAddr, caCert, dataDir, runDir string) string {
	body := renderSystem("worker", workerDefaultTmpl, WorkerVars{ProxyAddr: proxyAddr, DataDir: dataDir, Now: nowStr()})
	// caCert is present only when the recording MITM is on, which is exactly when
	// the traffic_* tools are registered — so it gates the traffic-tool note.
	// Optional finding guidance is added for every role after tool resolution.
	return body + workerTrafficBlock(caCert != "") + workerArtifactSpec(runDir) + noiseProfileTail()
}

// renderIntentTask formats the claimed intent for the worker's launch USER message:
// the intent is the worker's whole job. It used to live in the system prompt; it now
// rides in the first user turn (together with the situational overview) so the system
// prompt stays static/role-only — same move as the planner's situational block.
// intentAssetIDs pulls the intent's target asset ids out of its payload
// (planner's add_intent stores them as a numeric asset_ids array). nil on absence
// or malformed payload.
func intentAssetIDs(intent *db.Node) []int64 {
	if intent == nil {
		return nil
	}
	var p struct {
		AssetIDs []int64 `json:"asset_ids"`
	}
	if err := json.Unmarshal(intent.Payload, &p); err != nil {
		return nil
	}
	return p.AssetIDs
}

func renderIntentTask(intent *db.Node) string {
	return fmt.Sprintf("\n\n[The intent you were assigned (your sole task this run: do only this one, produce only facts, stop when done)]:\n%s\nintent id: %d (pass it when writing back with record_fact / report_finding)", string(intent.Payload), intent.ID)
}

// renderWorkerGraphOverview folds the global situational snapshot into the worker's
// launch USER message for AWARENESS ONLY. The framing is deliberately strong: the overview
// must NOT widen the worker's job — it still does only its assigned intent. Its sole
// purpose is letting the worker read context (existing facts/assets/hints)
// so it avoids redundant work and doesn't re-derive what others already found.
func renderWorkerGraphOverview(data map[string]any) string {
	// coverage is a signal for the planner to judge "which class is under-tested / whether to expand scope"; it conflicts with the worker's
	// responsibility boundary of "do only the assigned intent, don't chase uncovered points" → strip it from the worker's view. data is a new map
	// dedicated to this worker, so deleting the key doesn't affect the planner.
	delete(data, "coverage")
	b, err := json.Marshal(data)
	if err != nil {
		return "" // fall back silently: the worker just won't have the global context
	}
	return "\n\n[global exploration situation (read-only, to help you place your own intent in the big picture)]:\n" +
		"Below is the current exploration overview of the whole task. It serves two purposes: one, to know what others have already found so you don't duplicate it; two, to let you, while exploring your own intent, connect it to the global picture.\n" +
		"**Divergent thinking is good**: while exploring this intent, think deep and associate freely. The only boundary is — don't actually go execute another intent (that's another worker's job, scheduled by the planner). Whenever you associate a valuable lead (cross-asset interlock, a suspected entry to another exploitation chain, a globally suspicious point), **be sure to write it into a fact and hand it to the planner** — this is an important part of your output, not optional. Better to report one more for the planner to judge than to swallow it yourself.\n" +
		string(b)
}

// Execute runs one intent. hooks (the per-task Guard) gates every tool call; may
// be nil. emit, if non-nil, receives one ActivityRecord per execution step.
// notifyFinding, if non-nil, is called (intentID, summary) when this worker writes
// a finding (report_finding) so the task's planner wakes mid-flight — with context
// on which intent found what — instead of waiting for the worker to finish.
// Returns the terminal reason (so the engine can distinguish completed vs
// max_turns) and a per-kind breakdown of what was written back (so an intent that
// explored but persisted nothing isn't mistaken for done, and the engine can log
// facts/assets/findings separately instead of lumping them under "facts").
func (w *Worker) Execute(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string)) (harness.TerminalReason, WriteCounts, error) {
	return w.execute(ctx, name, taskID, as, ts, intent, hooks, emit, enr, notifyFinding, "", "")
}

// ExecuteWithMessage runs the next turn in the same intent conversation with a
// human-authored message. The HTTP handler does not edit the transcript;
// agentcore records the message as a normal user turn when this Worker starts.
// This keeps Worker continuation identical to the regular agent chat flow.
func (w *Worker) ExecuteWithMessage(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string), requestID, message string) (harness.TerminalReason, WriteCounts, error) {
	return w.execute(ctx, name, taskID, as, ts, intent, hooks, emit, enr, notifyFinding, strings.TrimSpace(requestID), strings.TrimSpace(message))
}

func (w *Worker) execute(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string), requestID, message string) (harness.TerminalReason, WriteCounts, error) {
	tsx := NewToolSet(ts, name)
	tsx.SetDB(w.pg)
	tsx.SetProvider(w.prov, w.model)
	tsx.SetFindingRecorder(w.findingRecorder)
	tsx.SetTaskID(taskID)
	tsx.SetWorkBase(w.workDir)
	coverageEnabled := as == nil || as.CoverageEnabled(taskID)
	tsx.SetCoverageEnabled(coverageEnabled)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetOwnerNode(intent.ID)         // assets this worker discovers anchor to its intent → visible to the task
	tsx.SetEnrich(enr)                  // async DNS/HTTP auto-completion for assets this worker writes
	tsx.SetNotifyFinding(notifyFinding) // wake the planner on the spot when report_finding lands, carrying "which intent + finding"
	// base = built-in worker tools ∪ host tools (traffic) ∪ default tools (incl. Bash);
	// then augment with the agent's visible skills/MCP. During the SDK settlement
	// phase, Bash is hidden via Settlement.DisabledTools (no local gating needed).
	base := append(tsx.WorkerTools(), w.extraTools...)
	// The worker deliberately gets no MultiEdit/Glob/Grep: use Edit for precise file edits, Bash (grep/find) for search,
	// to narrow the tool surface and cut low-value calls. The rest of the SDK default tools (Read/Write/Edit/LS/Bash/Sleep) stay as usual.
	base = append(base, defaultToolsExcept("MultiEdit", "Glob", "Grep")...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts), IntentID: intent.ID})
	tools, def, cleanup := AugmentTools(ctx, "worker", base)
	defer cleanup()

	// The intent is the worker's [sole responsibility, an invariant across the whole run] → put it, along with the launch instruction and the raw
	// data of the intent-anchored target assets, into the system prompt: system is re-assembled every run and never compacted away,
	// so the intent is always present in a long run, and resuming doesn't depend on whether the transcript history kept that first message. The cost is that system
	// mixes in volatile per-intent data and loses cross-intent cache reuse; this is a deliberate trade-off (losing the intent is far worse than saving tokens).
	// The divergence from the planner's "put the situation block in a user turn" is intentional: the planner is the one producing intents and has no single mandate,
	// the worker does. Only the [global situation overview] stays in the launch user message — it can degrade, tolerates staleness, and is harmless if compacted.
	// This intent's dedicated working directory <workDir>/tasks/<taskID>/i<intentID>, created first on the engine side.
	runDir := ensureRunDir(w.workDir, taskID, intent.ID)
	// The run-wide intent is not the current tool action. Do not forward it or
	// inherit a parent run's background into the action reviewer. Surface only
	// platform-registered test-owned object identifiers for this task (if any).
	var reviewBG intercept.ReviewBackground
	if w.pg != nil && taskID > 0 {
		if objs, err := w.pg.ListTestObjects(taskID); err == nil && len(objs) > 0 {
			ids := make([]string, 0, len(objs))
			for _, o := range objs {
				if id := strings.TrimSpace(o.Identifier); id != "" {
					ids = append(ids, id)
				}
			}
			reviewBG.RegisteredTestObjects = ids
		}
	}
	ctx = intercept.WithReviewContext(ctx, runDir, reviewBG)
	overview := renderWorkerGraphOverview(tsx.graphOverviewDataWith(false, nil))
	sysBody := workerSystem(w.proxyAddr, w.proxyCACert, w.workDir, runDir)
	if w.wantConstraints() {
		sysBody += constraintBlock(ts) // inject operation constraints (if any) into the system prompt; the worker strictly obeys them during execution
	}
	// Intent block → intent-anchored asset block → launch instruction, appended to the end of system in order (same appending scheme as constraintBlock).
	sysBody += renderIntentTask(intent)
	if as != nil {
		if ids := intentAssetIDs(intent); len(ids) > 0 {
			if assets, err := as.GetByIDs(ids); err == nil && len(assets) > 0 {
				if b, err := json.Marshal(assets); err == nil {
					sysBody += "\n\nTarget assets corresponding to this intent's asset_ids:\n" + string(b)
				}
				// These assets the intent explicitly targets → automatically included in the task test scope (same conservative
				// granularity as insertAssets). upsertTaskScope's ON CONFLICT DO NOTHING + the uq_task_scope
				// unique index guarantee no duplicate additions; a rerun/retry is likewise an idempotent no-op.
				// When the asset-coverage feature is off, the test scope (denominator) is no longer accumulated.
				if coverageEnabled {
					for _, a := range assets {
						_ = as.AddAutoScope(taskID, a.Type, a.Domain, a.URL, a.IP)
					}
				}
			}
		}
	}
	sysBody += "\n\nStart executing the one intent above: do only it, produce only facts, assets, findings, and stop when done."
	system, boundary := deferredSystem(sysBody, def)
	// The task-level deadline (injected via ctx) clamps this run's wall-clock budget + decides the wrap-up phrasing (see taskclock.go).
	tc := taskClockFrom(ctx)
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, w.runTimeout)
	settle := wrapupSettlement("worker", []string{"Bash"})
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("worker", []string{"Bash"}, clamped)
	}
	opts := agentcore.Options{
		Provider:        w.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		// WebFetch goes through the recording proxy, so its HTTP is traced like curl; loading the proxy CA lets the MITM-resigned
		// HTTPS cert [verify normally] (rather than turning verification off). Empty proxy = direct.
		EnableWebFetch: true,
		WebFetchProxy:  w.proxyAddr,
		WebFetchCACert: w.proxyCACert,
		// Web search (optional). ddgs needs no key; brave-free needs BraveKey; tavily needs TavilyKey.
		// WebSearchProxy is a standalone egress proxy (http/https/socks5), unrelated to the MITM proxy that records traffic; empty = direct.
		EnableWebSearch:       w.webSearch.Enabled,
		WebSearchBackend:      w.webSearch.Backend,
		BraveSearchAPIKey:     w.webSearch.BraveKey,
		TavilySearchAPIKey:    w.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: w.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  w.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   w.webSearch.DeepSeekModel,
		WebSearchProxy:        w.webSearch.Proxy,
		// Bash subcommands' HTTP goes through the recording proxy + trusts its CA by default (tools don't need -x/-k).
		BashEnv:    proxyEnv(w.proxyAddr, w.proxyCACert),
		WorkingDir: runDir,
		MaxTurns:   w.maxTurns, // 0 = unlimited (configurable in agent management)
		// Wall-clock budget, judged at round boundaries, not interrupting mid-way; 0 = unlimited. With a task-level deadline, clamp to min(own budget,
		// time remaining until the deadline), so this run naturally enters wrap-up when the task's time is up (see taskclock.go).
		MaxDuration: maxDur,
		// Hitting the budget (rounds OR duration) → the SDK runs one wrap-up turn (hiding Bash), writes back what was identified, avoiding a messy end.
		// When clamped (clamped by the task deadline), use PromptByReason: on timeout = task time up → task-timeout phrasing,
		// on step count = steps in the clamped window run out first → fall back to per-run phrasing. Non-clamped keeps pure per-run.
		Settlement: settle,
		// large tool output spills to cmd-output/ with a head + pointer (SDK tool.Capture);
		// full output preserved on disk. The truncation cap uses the SDK default (30000 characters).
		ToolOutputDir: cmdOutDir(runDir),
		Compaction:    compactionConfig(w.compactionWindow()), // long tool-heavy runs stay within the window
		Todos:         actool.NewTodoStore(),                  // session-level temporary todos (TodoWrite), purely for planning, discarded on exit
		NonStreaming:  w.nonStreaming(),                       // when this profile selects non-streaming, go through Provider.Complete
		MaxTokens:     w.maxTokens(),                          // 0 = send no cap, let the server default decide
	}
	if hooks != nil { // typed-nil guard: only set when concrete (avoids harness panic)
		opts.Hooks = refusalStopHooks{inner: hooks}
	}
	if w.tx != nil { // persist raw LLM conversation; one file per worked intent
		opts.Transcript = w.tx
		opts.SessionID = WorkerSessionID(ts.ID(), intent.ID)
	}
	intentID := intent.ID
	emitWrap := func(r db.Activity) {
		if emit != nil {
			r.NodeID, r.Worker = &intentID, name
			emit(r)
		}
	}
	// Intent / launch instruction / intent-anchored assets are already delivered with the system prompt (see sysBody assembly above).
	// This launch user message carries only the [global situation overview] — degradable big-picture context, harmless if compacted.
	// In the rare case the overview marshals to empty, fall back to a one-line launch phrase to avoid an empty first-round user message.
	input := overview
	if strings.TrimSpace(input) == "" {
		input = "Start executing the intent you were assigned in system: do only it, produce only facts, assets, findings, and stop when done."
	}

	// Experimental feature: when on, noa takes over context compression (archives centralized under <workDir>/noa/<SessionID>, persistent).
	noaSession := WorkerSessionID(ts.ID(), intent.ID)
	enableNoa(&opts, w.noaEnabledFn, w.workDir, noaSession, noaWarn(noaSession))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close() // release the session's background-task manager (temp dir + processes)

	// Resume prior conversation if this intent was paused/blocked/exhausted and is
	// being re-run. The transcript ID is deterministic per intent, so if a prior
	// session exists the worker continues from where it left off instead of
	// restarting from scratch.
	alreadyRecorded := false
	if w.tx != nil {
		_ = s.Resume(opts.SessionID)
		alreadyRecorded = requestID != "" && hasWorkerChatMessage(s.Messages(), requestID)
		if len(s.Messages()) > 0 && message == "" {
			seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
			input = "Continue executing."
		} else if len(s.Messages()) > 0 {
			seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
		}
	}
	if message != "" {
		if alreadyRecorded {
			input = "Continue executing the new intent from the last manual conversation input. Don't repeat actions already completed."
		} else if len(s.Messages()) > 0 {
			input = workerChatMarker(requestID) + "\n[New intent from manual conversation input]\n" + message +
				"\n\nExecute this manual input immediately, and after completing it decide from the context whether the original task needs to continue."
		} else {
			input += "\n\n" + workerChatMarker(requestID) + "\n[New intent from manual conversation input]\n" + message +
				"\n\nPrioritize executing this manual input."
		}
	}

	// Budgets + settlement are owned by the SDK (MaxTurns/MaxDuration + Settlement):
	// on hit it runs a wrap-up turn and finishes with ReasonMaxTurns/ReasonTimeout.
	// MaxDuration now interrupts an in-flight tool at the wall-clock deadline and
	// enters the wrap-up phase on the live ctx, so a run whose tool overran the budget
	// still settles (no external hard-timeout backstop needed). ctx itself carries only
	// pause / planner kill / shutdown, which the engine distinguishes and re-queues/stops.
	_, reason, err := captureRunSession(ctx, s, input, emitWrap)
	return reason, tsx.Writes(), err
}
