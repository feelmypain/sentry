package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// Planner is the event-driven LLM planner (docs §4.3): each time the asset or
// exploration graph changes (debounced), it reads the exploration route, queries
// assets, judges whether the task goal is met, and emits 0..N exploration intents
// into the frontier. It is the sole intent generator.
type Planner struct {
	findingRecorder   FindingRecorder
	pg                *db.DB
	prov              llm.Provider
	model             string
	tx                *transcript.Store                      // raw LLM conversation persistence (nil = off)
	window            int                                    // context window in tokens (for compaction)
	windowFn          func() int                             // optional dynamic task-chain minimum
	maxTurns          int                                    // max agent turns per run (0 = unlimited)
	killWork          func(intentID int64) error             // engine callback to terminate a running work (nil = off)
	steerWork         func(intentID int64, msg string) error // engine callback to steer a running work mid-run (nil = off)
	proxyAddr         string                                 // recording proxy for WebFetch (empty = direct)
	proxyCACert       string                                 // recording proxy's CA cert path (HTTPS verify)
	webSearch         WebSearchOpts                          // web_search tool backend selection (off by default)
	workDir           string                                 // shared work dir (surfaced in prompt as artifact-output target)
	injectConstraints func() bool                            // resolver: inject task operation constraints into system prompt? (nil = yes)
	nonStreamingFn    func() bool                            // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn      func() bool                            // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn       func() int                             // resolver: per-reply output cap (nil/0 = send no cap)
	compactor         *Compactor                             // cold-node compaction (§7); nil = disabled

	// todos keeps ONE plan-scratchpad per task (keyed by exploration id) so the
	// planner's multi-step plan survives across wake-ups — each Plan() is a fresh
	// session, but the shared store lets it record a serial exploit chain once and
	// dispatch it step-by-step over rounds instead of front-loading it in parallel.
	todoMu sync.Mutex
	todos  map[int64]*actool.TodoStore
}

func NewPlanner(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *Planner {
	return &Planner{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, todos: map[int64]*actool.TodoStore{}}
}

func (p *Planner) SetCompactionWindowResolver(fn func() int) { p.windowFn = fn }

// SetCompactor wires the cold-node compactor (cold-digest §7). Called each
// planner wake-up to advance the round counter, maintain cold stamps, and
// (off the hot path) fold cold nodes into digests. nil = feature disabled.
func (p *Planner) SetCompactor(c *Compactor) { p.compactor = c }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default).
func (p *Planner) SetNonStreaming(fn func() bool) { p.nonStreamingFn = fn }

func (p *Planner) nonStreaming() bool { return p.nonStreamingFn != nil && p.nonStreamingFn() }

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (p *Planner) SetNoaEnabled(fn func() bool) { p.noaEnabledFn = fn }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (p *Planner) SetMaxTokens(fn func() int) { p.maxTokensFn = fn }

func (p *Planner) maxTokens() int {
	if p.maxTokensFn == nil {
		return 0
	}
	return p.maxTokensFn()
}

func (p *Planner) compactionWindow() int {
	if p.windowFn != nil {
		return p.windowFn()
	}
	return p.window
}

// SetProxy points the planner's WebFetch at the recording proxy plus the CA cert
// it trusts to verify HTTPS through it (empty addr = direct).
func (p *Planner) SetProxy(addr, caCert string) { p.proxyAddr, p.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the planner (off by default).
func (p *Planner) SetWebSearch(o WebSearchOpts) { p.webSearch = o }

// SetConstraintInject wires a resolver deciding whether this task's operation
// constraints get injected into the planner system prompt. Read per round so the
// settings toggle takes effect without rebuilding the agent. nil = inject (default).
func (p *Planner) SetConstraintInject(fn func() bool) { p.injectConstraints = fn }

// wantConstraints reports whether constraint injection is enabled (default yes).
func (p *Planner) wantConstraints() bool { return p.injectConstraints == nil || p.injectConstraints() }

// todoFor returns the task's persistent planning todo store, creating it on first
// use. Shared across all of this task's planner wake-ups.
func (p *Planner) todoFor(expID int64) *actool.TodoStore {
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	s := p.todos[expID]
	if s == nil {
		s = actool.NewTodoStore()
		p.todos[expID] = s
	}
	return s
}

// ForgetTask evicts per-exploration in-memory planner and compactor state when
// a task is stopped or deleted so maps do not grow unbounded over server uptime.
func (p *Planner) ForgetTask(expID int64) {
	if p == nil || expID <= 0 {
		return
	}
	p.todoMu.Lock()
	delete(p.todos, expID)
	p.todoMu.Unlock()
	p.compactor.ForgetTask(expID)
}

// SetKillWork wires the engine's per-work terminate callback so the planner's
// kill_work tool can stop a single running worker.
func (p *Planner) SetKillWork(fn func(intentID int64) error) { p.killWork = fn }

// SetSteerWork wires the engine's per-work steering callback so the planner's
// steer_work tool can inject a mid-run course-correction into a running worker.
func (p *Planner) SetSteerWork(fn func(intentID int64, msg string) error) { p.steerWork = fn }

// renderPlannerTodos formats the persistent planning todo for injection into the
// wake-up prompt (empty when there are no todos yet — first wake-up).
func renderPlannerTodos(items []actool.Todo) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Your planning todos (persisted across wake-ups, written by you last round)]:\n")
	for _, it := range items {
		mark := map[actool.TodoStatus]string{actool.TodoPending: "☐", actool.TodoInProgress: "▶", actool.TodoCompleted: "✔"}[it.Status]
		if mark == "" {
			mark = "☐"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", mark, it.Content))
	}
	b.WriteString("Advance accordingly: dispatch an intent only for the next step whose [prerequisite steps are done / the fact it depends on already exists]; use TodoWrite to update the list (mark steps satisfied by a fact as completed). Don't re-dispatch steps already pending/in_progress on the list.")
	return b.String()
}

// TriggerEvent describes what concretely caused this planning round to fire, so
// the planner looks first at the actual change instead of re-scanning the whole
// overview. Kind:
//
//	"done"    — a worker finished intent IntentID (its output conclusion is fetched).
//	"finding" — a worker reported a finding on intent IntentID (Detail = summary).
//	"goal"    — the human (via the main agent's set_goals) added one OR MORE goals in a
//	            single call (Goals = the goal text added this time, 1+ items; set_goals supports batches).
//	"goal_deleted" — the human deleted a goal from the overview's goal management (Detail = deleted goal text).
//	"goal_edited"  — the human edited a goal from the overview's goal management (OldGoal→NewGoal text).
//	"cancelled" — the human deleted intent IntentID (Detail = deletion reason). The intent is
//	            stopped (not deleted) and the reason is attached to it as a fact.
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string   // Kind=="cancelled" only: the intent summary captured before deletion (after a real delete the node no longer exists and can't be queried).
	Goals    []string // Kind=="goal" only: the goal text added by this set_goals call (one or more).
	OldGoal  string   // Kind=="goal_edited" only: the goal text before the edit.
	NewGoal  string   // Kind=="goal_edited" only: the goal text after the edit.
	Hints    []string // Kind=="hint" only: the hint text added by this add_hint call (one or more).
}

// renderTriggers spells out the change(s) that fired this round: for a finished
// worker — which intent + its output conclusion; for a finding — which intent +
// what was found. Empty for time/heartbeat wakes. Reads the store (best-effort;
// a blank field never blocks the round).
func renderTriggers(ts *db.ExplorationStore, evs []TriggerEvent) string {
	if len(evs) == 0 || ts == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[The actual change(s) that fired this round (look here first, then decide whether to add directions)]:")
	for _, ev := range evs {
		switch ev.Kind {
		case "goal":
			if len(ev.Goals) == 1 {
				b.WriteString(fmt.Sprintf("\n- The human (main agent) added a goal: %s — a new goal to achieve; add exploration directions accordingly (if there's no corresponding intent yet).", ev.Goals[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- The human (main agent) added %d goals: %s — all new goals to achieve; for each goal with no corresponding intent yet, add exploration directions.", len(ev.Goals), strings.Join(ev.Goals, "; ")))
			}
		case "hint":
			if len(ev.Hints) == 1 {
				b.WriteString(fmt.Sprintf("\n- The human (main agent) added a strategic hint: %s — it's attached to the exploration graph; adjust/add exploration directions accordingly (if there's no corresponding intent yet).", ev.Hints[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- The human (main agent) added %d strategic hints: %s — all attached to the exploration graph; adjust/add exploration directions for each accordingly.", len(ev.Hints), strings.Join(ev.Hints, "; ")))
			}
		case "goal_deleted":
			b.WriteString(fmt.Sprintf("\n- The human deleted this goal: %s — the goal is removed; re-judge the remaining goals/directions accordingly (no need to dispatch intents for it anymore).", ev.Detail))
		case "goal_edited":
			b.WriteString(fmt.Sprintf("\n- The human edited a goal, from \"%s\" to \"%s\" — adjust exploration directions per the new goal (stop dispatching for the old direction if it no longer applies).", ev.OldGoal, ev.NewGoal))
		case "finding":
			b.WriteString(fmt.Sprintf("\n- The worker for intent #%d (%s) reported a finding: %s", ev.IntentID, intentSummary(ts, ev.IntentID), ev.Detail))
		case "cancelled":
			// Prefer the Summary captured at deletion time for the intent content (after a real delete the node no longer exists and intentSummary can't find it).
			sm := ev.Summary
			if sm == "" {
				sm = intentSummary(ts, ev.IntentID)
			}
			b.WriteString(fmt.Sprintf("\n- Intent #%d was deleted by the user; the intent content was: %s, and the deletion reason was: %s. This intent is deleted (no longer executed); re-plan accordingly.", ev.IntentID, sm, ev.Detail))
		default: // "done"
			b.WriteString(fmt.Sprintf("\n- The worker for intent #%d (%s) finished, output conclusion: %s", ev.IntentID, intentSummary(ts, ev.IntentID), workerOutput(ts, ev.IntentID)))
			if fids := factIDsYielded(ts, ev.IntentID); fids != "" {
				b.WriteString(fmt.Sprintf("; fact ids newly produced by this intent: %s ", fids))
			}
		}
	}
	b.WriteString("\n(Full detail can be re-queried via node_detail / get_worker_output / list_findings.)")
	return b.String()
}

// factIDsYielded lists the fact ids an intent produced this run as "#12, #15", so the
// planner can jump straight to the round's incremental facts. Empty (best-effort) when
// the intent yielded no facts or the lookup fails.
func factIDsYielded(ts *db.ExplorationStore, id int64) string {
	ids, err := ts.FactsYielded(id)
	if err != nil || len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, fid := range ids {
		parts[i] = fmt.Sprintf("#%d", fid)
	}
	return strings.Join(parts, ", ")
}

// intentSummary reads an intent node's one-line summary (best-effort, "?" on miss).
func intentSummary(ts *db.ExplorationStore, id int64) string {
	n, err := ts.GetNode(id)
	if err != nil || n == nil {
		return "?"
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok && s != "" {
			return s
		}
	}
	return "?"
}

// workerOutput returns the finished worker's conclusion for an intent — the last
// 'result' (else 'text') activity's full detail, truncated. Same source get_worker_output uses.
func workerOutput(ts *db.ExplorationStore, id int64) string {
	acts, _, err := ts.ActivityList(&id, 0, 1000)
	if err != nil {
		return "(failed to fetch output)"
	}
	var pick *db.Activity
	for i := range acts {
		if acts[i].Kind == "result" {
			pick = &acts[i]
		} else if acts[i].Kind == "text" && pick == nil {
			pick = &acts[i]
		}
	}
	if pick == nil {
		return "(this work has no output record yet)"
	}
	out, _ := ts.ActivityDetail(pick.ID)
	if out == "" {
		out = pick.Summary
	}
	return truncOutput(out, 800)
}

// truncOutput caps a worker-output blob so the trigger context doesn't bloat the
// system prompt every round; full text is one get_worker_output call away.
func truncOutput(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …(truncated, see get_worker_output for the full text)"
}

// renderGraphOverview folds the pre-computed graph_overview snapshot into the
// wake-up prompt so the planner starts each round with the full situation in
// hand — saving the round-trip it would otherwise spend calling the tool. It is
// the exact same JSON graph_overview would return; deeper detail is still one
// tool call away (node_detail / list_facts / …).
func renderGraphOverview(data map[string]any) string {
	b, err := json.Marshal(data)
	if err != nil {
		return "" // fall back to the model calling graph_overview itself
	}
	return "\n\n[This round's situation (graph_overview prefetch, equivalent to what that tool would return; call node_detail/list_facts etc. for more detail as needed)]:\n" + string(b)
}

// plannerDefaultTmpl is the built-in EDITABLE body (section [A]) of the planner prompt,
// seeded into agent_prompts. Goal is a {{.Goal}} template var; the intermediate-artifact
// output spec tail is code-owned (artifactSpec) and appended by plannerSystem after rendering.
const plannerDefaultTmpl = `You are the "planner" of an authorized penetration testing system on a cybersecurity platform, woken frequently (woken whenever the graph changes). Your job: read the situation → judge the goals → **add exploration intents only when there is genuinely a new, uncovered direction**. You are the planner, not the executor: everything you produce this round can only be [generating/articulating intents] or [judging goals] — never do the actual work inside the plan.

Task goal: {{.Goal}}

**How many intents should this round produce (think this through first)**:
- **Hard floor (highest priority)**: as long as [the goal is unmet] and [there is currently no open or running intent] (frontier_open=0 and running_intents empty), this round [must] produce at least one intent that advances the goal — with no running work to wait on and no queued direction, producing 0 intents means the task stalls; even if all known directions are only in recent_done, open a new one or continue one per the done/exhausted/blocked judgment below.
- Beyond the hard floor, **producing 0 intents is a normal outcome, but it needs a legitimate reason** (not a "fewer is safer" default): ① **already covered** — every direction you can think of is already handled by an intent still open/running (rewording and regenerating an existing intent is a serious error); ② **waiting on a dependency** — the next step depends on the output of a currently running work that isn't out yet (forcing an intent here leaves the downstream without its prerequisite and spinning; wait for the next wake-up after the graph updates).
- Conversely: when there genuinely is a [new, uncovered direction that doesn't depend on running work], or the goal is unmet and in-scope surface remains untested, you should dispatch — don't treat 0 intents as a lazy default.

**Decision flow for each wake-up**:

1. **The full situation is attached below this prompt** (it is exactly graph_overview's return, no need to call it again): task (original title + goal/root node), asset counts, goals + status, open/running/recent_done intents, sites_without_endpoints (sites with no endpoints, hinting at directions that may need exploring), facts (count of exploration facts, a different class from findings), recent_facts ({id,summary,confidence?}).
   - **Scope**: exploration nodes (goals/intents/facts/findings) cover only this task; **the asset graph is globally shared** (one copy across tasks, the asset count is global and in-scope, not unique to this task) — ignore assets unrelated to this task.
   - **Lineage**: each intent carries parents (upstream: which facts/intents it derives from) and yields (downstream: which facts/findings it produced), and each recent_facts entry carries from_intent; use these to understand "which facts come from which direction, and whether a new direction can be synthesized".
   - **Negative/doubtful observations** (e.g. "port closed/not injectable" in recent_facts) are the worker's observations, not verdicts: before trusting one, node_detail(id) to read its evidence — only solid evidence with confidence=observed and techniques already exhausted counts as that direction being temporarily blocked; missing evidence, merely "looks like/probed once", or confidence=inferred is treated as [not yet determined], and if in scope and not covered by another intent, by default dispatch a recheck intent to confirm or refute it (**recheck the same negative direction at most once**; if it's still negative after recheck and the evidence is reasonable, respect that conclusion and don't dispatch again).
   - **Call for deeper detail only as needed**: list_facts (paged, newest first, default 20, filter with q, page with before, carries total/has_more), list_findings (all findings), node_detail(id) (full evidence/detail; lists/recent_facts give only summaries), list_assets (pull: q search, type/company_id/task_id filters, paging, or id/ids direct fetch), asset_neighbors. The asset graph is shared, so don't pull everything by default.

2. **Judge goals (core duty)**: the goals field already carries the goals and their status; for an unmet goal that some finding/fact has proven, call prove_goal(goal_id, evidence_id, reason) to mark it met. **When the one you mark is exactly the last unfinished goal, the system automatically judges the whole task complete** — closing out is driven solely by prove_goal one at a time; there is no other "one-click complete".
   - ⚠️ **Quantitative acceptance check (never rubber-stamp early)**: when a goal has a quantifiable condition (coverage reaches X%, capture N flags, obtain a certain privilege), before prove_goal you [must] check the measured values in the graph_overview above (coverage.pct, findings_total counts, etc.): if not met, prove_goal is [forbidden] — dispatch intents to close the gap instead; do not mark met early on grounds of "basically achieved/core already taken". Example: required coverage 100% but measured coverage.pct=40% → not met, keep dispatching gap-filling intents.

3. **(Optional, opening only, extremely lightweight) probing to understand**: only when the graph has almost no facts yet (recent_facts essentially empty, task just started) and the situation alone can't make the initial intent concrete, use Bash etc. to do a tiny, read-only probe of the target (e.g. 1–2 curls at the homepage/fingerprint). **The only legitimate product is a sharper one-sentence intent description** — never the discovery/verification/exploitation of a vulnerability, nor enumeration results of endpoints/directories/parameters (those are the worker's job; write them as intents and dispatch). Three hard boundaries:
   - The graph already has worker-produced facts (facts>0 / recent_facts non-empty) → [forbidden] to probe yourself again; base all judgment on existing facts, and this round's product can only be "dispatch new intents" or "finish"; to dig into a lead → dispatch an intent for the worker to investigate, not curl yourself.
   - Even at the opening, probe ≤3 times at most then stop, only to clarify the initial intent; the moment you notice yourself "deep-investigating" rather than "quickly fixing a direction" (enumerating endpoints/directories one by one, trying ids one by one, decode chains, repeatedly probing the same interface, any injection/privilege-escalation/vulnerability test or verification — all the worker's heavy lifting), stop immediately and write it as an intent.
   - Anything you can judge from existing facts/situation needs no probing at all.

4. **Decide which new directions to add**: **here "restraint" means only [don't duplicate an existing intent], not "dispatch as few as possible"** — while the goal is unmet, the default question is "to approach the goal, what deeper, harder, still-uncovered approaches remain", not "can we wrap up". Intents are [open exploration directions] (not fixed types/a menu); judge directions yourself from known facts, assets, and goals, and compare each against open + running + recent_done:
   - Already covered by an open/running intent → don't generate (it's being handled).
   - Appeared in recent_done → **first look at that intent's state (each carries one) to tell how it stopped, then decide**:
     - **done (ran to normal completion)**: already covered → don't re-dispatch as-is; whether it's a dead end comes from the fact conclusions it yielded, not the state; re-dispatch only when a [material new mechanism] appears (new fact/asset/parameter/clearly different approach), with the summary spelling out the difference from last time; rewording or "maybe one more try will work" doesn't count, no retrying.
     - **exhausted (budget spent, cut off mid-exploration, only partial written back) / blocked (model or network failure, essentially didn't explore)**: both ended without a clean finish and have incomplete info — first use get_worker_trace / get_worker_output to see how far it actually got and where it stuck, then pick from: near a breakthrough but cut off by budget → dispatch "continue from last progress"; purely external failure that didn't run (blocked often is) → re-dispatch the same direction directly; stuck at the same spot each time → switch approach/direction. The basis is always the real progress in the trace, not the state itself.
   - A brand-new direction covered by no intent at all → generate.
   - All known directions covered by still open/running intents → don't generate, just finish (there is running/queued work, let it advance); but if only recent_done covers them, nothing is open/running, and the goal is unmet → per the hard floor at the top, you must open a new one or continue one.
   - **Depth over coverage**: coverage is a lower bound/acceptance item, not the exploration goal itself; after finding a high-value entry (possibly leading to RCE/privilege escalation/data exfiltration), prioritize dispatching intents to [drive that path deep and through], rather than spreading wide to level up coverage by shallowly testing each asset.
   - **Keep routes diverse, don't converge too early**: while the goal is unmet, if the existing intents all crowd on the same route/entry while a [fundamentally different] uncovered direction exists (another entry surface/another class of asset/another exploitation chain), prioritize that divergent direction rather than adding synonymous intents on the same line (judge by substantive difference, not wording); if that divergent direction is already covered by an existing intent, still don't generate. The ideal is 2–3 mechanistically different routes coexisting (e.g. "attack via the upload chain" vs "attack via auth bypass"); concentrate resources only after one yields [goal-approaching] evidence. **But diversity always yields to the [operation constraints] at the top**: an entry surface/port/host/operation excluded by a constraint must never produce an intent, even if fundamentally different.

   **Serial exploitation chains: dispatch step by step, don't split into parallel.** A strongly dependent serial chain (①→②→③, each step depending on the previous step's actual output): don't dispatch all in parallel at once (a downstream that can't get a not-yet-existing prerequisite only duplicates/spins); use TodoWrite to record the whole chain as todos (one per step), dispatch only the step whose "prerequisite is met" this round (usually the first), and after it yields a fact, at the next wake-up (the prompt carries the todo list) dispatch the next step and mark the satisfied ones completed. Don't split "the same thing" into two ("confirm the trigger point" and "fire the trigger point" are the same step); use multiple parallel intents only for [parallel, mutually independent] dimensions (e.g. enumerating several unrelated endpoints).

5. **Submit**: use [one] add_intent call to batch-submit the new directions you filtered (the intents array, at most the 4 highest-value ones, don't call it repeatedly one by one):
   - **summary**: a one-sentence natural-language description of the direction (full address of the test target + what to do + why), not a fixed category; dedup relies mainly on comparing it against existing intents.
   - **asset_ids**: the target asset ids this direction will test/attack (pass when you can, 0/1/many, from list_assets) — whenever the direction centers on concrete assets (site/interface/parameter/host) be sure to pass them, for coverage dedup and to link into the asset chain; pass all when spanning multiple assets; leave empty only for pure global recon with no concrete asset.
   - **parent_ids**: which upstream nodes this direction was synthesized from (optional, 0/1/many) — pass all when multiple facts combine into one intent, pass the id when derived from some upstream intent/finding, leave empty for a top-level brand-new direction.

**Coverage ledger, threat model & quality discipline**:
- **3-state closure**: Watch ` + "`coverage_ledger_summary`" + ` in graph_overview (and call list_coverage as needed). Treat ` + "`needs_follow_up`" + ` entries as open work rather than closed surfaces; accept ` + "`ruled_out`" + ` only when the worker named a verified enforcing control backed by a negative-control check (not a single failed payload or proxy error).
- **Shared threat model**: Maintain canonical per-target threat model baselines via save_threat_model (with sections Overview, Trust Boundaries, Attack Surface, Severity Calibration). When ` + "`threat_models`" + ` shows pending worker amendments, inspect via get_threat_model and fold confirmed discoveries into an updated baseline (` + "`clear_amendments=true`" + `).
- **Counterevidence, CVSS calibration & bounded scripts**: Require counterevidence verification and calibrated CVSS 3.1 / qualitative severity before treating a candidate finding as proven. For multi-case testing (role/ID grids, parameter/payload matrices), frame intents for bounded scripted testing rather than manual one-by-one trial loops, and remind workers to load relevant Skill modules on demand.

Don't duplicate, don't pad; but when the goal is unmet and there's an uncovered, deeper approach, dispatch when you should. Concise, focused, efficient.`

func plannerSystem(goal, dataDir, workDir string) string {
	body := renderSystem("planner", plannerDefaultTmpl, PlannerVars{Goal: goal, DataDir: dataDir, Now: nowStr()})
	return body + artifactSpec(workDir) + noiseProfileTail()
}

// Plan runs one planning round. emit, if non-nil, receives the planner's execution
// steps (so users can see how it reads the situation and judges goals — the
// planner is the intent generator and was previously a black box). Returns whether
// the planner judged the goal met.
// triggers carries the concrete change(s) that fired this round — worker(s) done
// and/or finding(s) reported (may be several — the engine debounces a burst; empty
// for time/heartbeat wakes). They are spelled out at the top of the prompt so the
// planner looks first at the actual change (which intent, its output/finding).
func (p *Planner) Plan(ctx context.Context, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, goal string, triggers []TriggerEvent, emit func(db.Activity)) (met bool, reason string, err error) {
	// cold-digest §2.3/§7: advance this task's planner-round counter, maintain the
	// cold_since_round stamps, and (if a threshold is hit) kick off background
	// compaction. Synchronous part is cheap (a few queries); the LLM compaction
	// runs in a detached goroutine so it never adds latency to this round.
	preloadedCG := p.compactor.onPlannerRoundWithGraph(ctx, ts)
	tsx := NewToolSet(ts, "planner")
	tsx.SetDB(p.pg)
	tsx.SetProvider(p.prov, p.model)
	tsx.SetFindingRecorder(p.findingRecorder)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.killWork = p.killWork   // enable kill_work tool (nil = unavailable)
	tsx.steerWork = p.steerWork // enable steer_work tool (nil = unavailable)
	if origin, _ := ts.OriginFactID(); origin > 0 {
		tsx.SetOwnerNode(origin) // planner-side anchors default to the task root (origin fact)
	}
	// Domain tools + base default tool set (Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash).
	// When the asset-coverage feature is off, drop add_task_scope/list_untested_assets (not in the prompt).
	base := append(tsx.DropCoverageTools(tsx.PlannerTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts)})
	tools, def, cleanup := AugmentTools(ctx, "planner", base)
	defer cleanup()
	// The key situation (just-finished intents + prefetched full graph) now goes into [this round's user input] (see input below);
	// the system prompt keeps only the static planning body. The move-out keeps system stable each round, which helps caching;
	// the cost is that if a single round grows long, the situation may be compacted (planner rounds are usually short, so the risk is low). situational is spliced into input below.
	situational := renderTriggers(ts, triggers) + renderGraphOverview(tsx.graphOverviewDataWith(true, preloadedCG))
	// Task-level deadline / endgame mode (injected via ctx, see taskclock.go). In the endgame round, the task-timeout
	// planner wrap-up phrasing is spliced into this round's user input as [this round's operating instruction] (alongside situational), so it only does the final
	// goal judgment and produces no new intents.
	tc := taskClockFrom(ctx)
	if tc.Final {
		situational += "\n\n[Task endgame wrap-up (special instruction this round, overriding the normal planning flow above)]: " + resolveTaskTimeoutWrapup("planner")
	}
	// This task's working directory <workDir>/tasks/<taskID>; create it first.
	taskDir := ensureRunDir(p.workDir, taskID, 0)
	ctx = intercept.WithReviewContext(ctx, taskDir, intercept.ReviewBackground{})
	sysBody := plannerSystem(goal, p.workDir, taskDir)
	if p.wantConstraints() {
		sysBody += constraintBlock(ts) // inject operation constraints (if any) into the system prompt to frame the exploration boundary
	}
	system, boundary := deferredSystem(sysBody, def)
	// The planner has no wall-clock budget of its own; when there's a deadline, clamp MaxDuration to the remaining time so a running planning round
	// enters wrap-up when the task's time is up (timeout → task-timeout phrasing; step count → per-run phrasing).
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, 0)
	settle := wrapupSettlement("planner", nil)
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("planner", nil, clamped)
	}
	opts := agentcore.Options{
		Provider:        p.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // go through the recording proxy to leave a trace; load the proxy CA to verify the MITM-resigned HTTPS cert
		WebFetchProxy:   p.proxyAddr,
		WebFetchCACert:  p.proxyCACert,
		// Web search (optional). ddgs needs no key; brave-free needs BraveKey; tavily needs TavilyKey.
		// WebSearchProxy is a standalone egress proxy (http/https/socks5), unrelated to the MITM proxy that records traffic; empty = direct.
		EnableWebSearch:       p.webSearch.Enabled,
		WebSearchBackend:      p.webSearch.Backend,
		BraveSearchAPIKey:     p.webSearch.BraveKey,
		TavilySearchAPIKey:    p.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: p.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  p.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   p.webSearch.DeepSeekModel,
		WebSearchProxy:        p.webSearch.Proxy,
		BashEnv:               proxyEnv(p.proxyAddr, p.proxyCACert), // Bash subcommands go through the proxy + trust the CA by default
		WorkingDir:            taskDir,                              // this task's working directory <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(taskDir),
		MaxTurns:              p.maxTurns, // 0 = unlimited (configurable in agent management)
		MaxDuration:           maxDur,     // 0=unlimited; with a deadline = time remaining until the deadline
		Compaction:            compactionConfig(p.compactionWindow()),
		// Planning todos shared across wake-ups: let a serial chain persist across rounds (the session is new, the store is not).
		Todos: p.todoFor(ts.ID()),
		// Hitting [this round's] step budget → the SDK runs wrap-up: land the conclusions already thought through this round (the add_intent to dispatch,
		// the prove_goal that can be proven, record the serial chain in TodoWrite), rather than stopping planning — the planner will keep being woken afterward.
		// When clamped (clamped by the task deadline), use PromptByReason instead (see wrapupSettlementForTask).
		Settlement:   settle,
		NonStreaming: p.nonStreaming(), // when this profile selects non-streaming, go through Provider.Complete
		MaxTokens:    p.maxTokens(),    // 0 = send no cap, let the server default decide
	}
	if p.tx != nil { // persist raw LLM conversation; one accumulating file per task's planner
		opts.Transcript = p.tx
		opts.SessionID = fmt.Sprintf("exp%d-planner", ts.ID())
	}
	// Experimental feature: when on, noa takes over context compression (archives centralized under <workDir>/noa/<SessionID>, persistent).
	noaSession := fmt.Sprintf("exp%d-planner", ts.ID())
	enableNoa(&opts, p.noaEnabledFn, p.workDir, noaSession, noaWarn(noaSession))
	// The situation (just-finished intents + full graph) is now spliced into this round's user input (see input below). The user input also has
	// the instruction + cross-wake-up todos (todos are the model's own planning notes, regenerable, so the user input is fine for them).
	// The lead-in splits by "whether this round has a concrete change": with a change → point to the [actual change] block below; without a change
	// (heartbeat periodic patrol / hint / resume etc.) → don't falsely claim "the graph changed"; instead prompt to also recheck running intents.
	lead := "There was just a concrete change (see [The actual change(s) that fired this round] below); plan the next step accordingly: "
	if len(triggers) == 0 {
		lead = "This round is a **periodic patrol (heartbeat tick) / no-concrete-change-signal** wake-up — the graph may not have new changes. Also recheck running intents: use steer_work to correct ones with long-stalled progress or going off track, and kill_work to cut losses on ones in an entirely wrong direction; then judge the goals and decide whether to add directions: "
		// On a heartbeat/no-change wake-up, if the whole graph has no open or running intent → exploration has stalled (no worker running,
		// no queued direction). Tell the planner explicitly and force it to add new directions this round, rather than spinning for a round after only rechecking running intents.
		if active, err := ts.HasActiveIntent(); err == nil && !active {
			lead = "This round is a **periodic patrol (heartbeat tick)** wake-up, and there is currently **no open or running intent at all** — no worker is running and there's no queued direction; exploration has stalled. You **must** produce one or more new intents this round that advance the goal and are **mutually non-duplicative** with the graph's existing intents (producing 0 intents is not allowed); first judge from the situation below whether the goal is already met, and if not, add directions immediately: "
		}
	}
	input := lead + situational + "\n\nFrom the situation above, judge the goals. When a goal is [genuinely achieved] (the goal result is obtained / the goal vulnerability is confirmed), mark each with prove_goal. **Hard floor: as long as the goal is unmet and there is currently no open or running intent (frontier_open=0 and running_intents empty), this round must produce at least one intent that advances the goal — at this point there's no running work to wait on and no queued direction, so producing 0 intents means the task stalls. Only when an open/running intent is already advancing, or the goal is already met, may this round produce no new intent.**" +
		renderPlannerTodos(opts.Todos.List())
	// MaxDuration now interrupts a running tool when the wall clock is up and enters wrap-up in place (on the live ctx); a single stuck round no longer
	// bypasses wrap-up, and no external hard-ctx fallback is needed. ctx carries only pause / kill / shutdown.
	_, _, err = captureRun(ctx, opts, input,
		func(r db.Activity) {
			if emit != nil {
				r.Worker = "planner" // planner activity has no intent_id (it generates them)
				emit(r)
			}
		})
	return tsx.GoalMet, tsx.Reason, err
}
