package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/llm"
)

type stubLLMProvider struct {
	completeFn func(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error)
	streamFn   func(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error]
}

func (s stubLLMProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if s.completeFn != nil {
		return s.completeFn(ctx, req)
	}
	return llm.Message{}, "end_turn", llm.Usage{}, nil
}

func (s stubLLMProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	if s.streamFn != nil {
		return s.streamFn(ctx, req)
	}
	return func(yield func(llm.StreamEvent, error) bool) {}
}

func assistantMsg(text string) llm.Message {
	return llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}},
	}
}

func makeFindingNode(id int64, payload map[string]any, anchors ...int64) *db.Node {
	raw, _ := json.Marshal(payload)
	return &db.Node{
		ID:      id,
		Kind:    db.KindFinding,
		Payload: raw,
		Anchors: anchors,
	}
}

func TestCheckDuplicateFindingDeterministicAndJudge(t *testing.T) {
	existing := []*db.Node{
		makeFindingNode(101, map[string]any{
			"vulnclass": "RCE",
			"name":      "Log4Shell",
			"severity":  "critical",
			"summary":   "JNDI lookup via User-Agent header on login endpoint",
			"cve":       "CVE-2021-44228",
		}, 10, 11),
		makeFindingNode(202, map[string]any{
			"vulnclass": "SQLi",
			"name":      "Order search SQLi",
			"severity":  "high",
			"summary":   "Boolean SQL injection in /api/orders?q= parameter",
		}, 20),
	}

	// 1. Deterministic CVE match with overlapping asset_ids (case-insensitive CVE).
	res := CheckDuplicateFinding(t.Context(), nil, "", FindingCandidate{
		VulnClass: "RCE",
		Severity:  "critical",
		Summary:   "Different wording for same CVE",
		CVE:       "cve-2021-44228",
		AssetIDs:  []int64{11, 99},
	}, existing)
	if !res.IsDuplicate || res.DuplicateID != 101 {
		t.Fatalf("expected CVE duplicate of 101, got %+v", res)
	}

	// 2. Same CVE on DISJOINT assets must NOT trigger deterministic fast-path duplicate.
	res = CheckDuplicateFinding(t.Context(), nil, "", FindingCandidate{
		VulnClass: "RCE",
		Severity:  "critical",
		Summary:   "Same CVE on another host",
		CVE:       "CVE-2021-44228",
		AssetIDs:  []int64{99},
	}, existing)
	if res.IsDuplicate {
		t.Fatalf("disjoint assets should not trigger deterministic CVE duplicate: %+v", res)
	}

	// 3. Deterministic exact vulnclass + normalized summary match (whitespace/case normalized).
	res = CheckDuplicateFinding(t.Context(), nil, "", FindingCandidate{
		VulnClass: "sqli",
		Severity:  "high",
		Summary:   "  boolean   SQL injection in /api/orders?q= parameter  ",
	}, existing)
	if !res.IsDuplicate || res.DuplicateID != 202 {
		t.Fatalf("expected summary duplicate of 202, got %+v", res)
	}

	// 4. LLM judge match with valid existing ID membership check.
	judgeMatch := stubLLMProvider{
		completeFn: func(_ context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return assistantMsg("```json\n{\"is_duplicate\":true,\"duplicate_id\":202,\"reason\":\"same SQLi parameter on /api/orders\"}\n```"), "end_turn", llm.Usage{}, nil
		},
	}
	res = CheckDuplicateFinding(t.Context(), judgeMatch, "judge-model", FindingCandidate{
		VulnClass: "SQLi",
		Severity:  "high",
		Summary:   "Time-based SQL injection on /api/orders q filter",
	}, existing)
	if !res.IsDuplicate || res.DuplicateID != 202 || !strings.Contains(res.Reason, "/api/orders") {
		t.Fatalf("expected LLM judge duplicate of 202, got %+v", res)
	}

	// 5. LLM judge returning hallucinated/non-existent duplicate_id MUST be rejected (fail-open).
	judgeHallucinated := stubLLMProvider{
		completeFn: func(_ context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return assistantMsg(`{"is_duplicate":true,"duplicate_id":999999,"reason":"hallucinated"}`), "end_turn", llm.Usage{}, nil
		},
	}
	res = CheckDuplicateFinding(t.Context(), judgeHallucinated, "judge-model", FindingCandidate{
		VulnClass: "XSS",
		Severity:  "medium",
		Summary:   "Brand new XSS in /search",
	}, existing)
	if res.IsDuplicate {
		t.Fatalf("hallucinated duplicate_id must not be accepted: %+v", res)
	}

	// 6. Fail-open on LLM error and invalid JSON.
	for name, prov := range map[string]llm.Provider{
		"error": stubLLMProvider{completeFn: func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return llm.Message{}, "", llm.Usage{}, errors.New("upstream 503")
		}},
		"bad_json": stubLLMProvider{completeFn: func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			return assistantMsg("not valid json"), "end_turn", llm.Usage{}, nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckDuplicateFinding(t.Context(), prov, "m", FindingCandidate{
				VulnClass: "IDOR",
				Severity:  "high",
				Summary:   "Unrelated finding",
			}, existing)
			if got.IsDuplicate {
				t.Fatalf("expected fail-open IsDuplicate=false on %s, got %+v", name, got)
			}
		})
	}
}

func TestBoundAndSpillOutput(t *testing.T) {
	dir := t.TempDir()

	// Within bounds: returned verbatim, no .tool-output dir created.
	small := "line1\nline2\nline3"
	if got := BoundAndSpillOutput(dir, "Bash", small, 10, 1024); got != small {
		t.Fatalf("small output unexpectedly modified: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".tool-output")); !os.IsNotExist(err) {
		t.Fatalf("expected no .tool-output directory when within bounds")
	}

	// Exceeding maxLines spills full content to <workDir>/.tool-output/<sanitized-tool>-<ts>.txt.
	var lines []string
	for i := 1; i <= 50; i++ {
		lines = append(lines, "row-"+strings.Repeat("x", 10)+"-"+string(rune('A'+(i%26))))
	}
	big := strings.Join(lines, "\n")
	bounded := BoundAndSpillOutput(dir, "nuclei/scan:v2!", big, 10, 4096)
	if !strings.Contains(bounded, ".tool-output") || !strings.Contains(bounded, "50 lines") {
		t.Fatalf("missing spill notice/path: %q", bounded)
	}
	if !strings.HasPrefix(bounded, lines[0]) || !strings.HasSuffix(bounded, lines[len(lines)-1]) {
		t.Fatalf("expected head and tail preserved in bounded preview: %q", bounded)
	}

	entries, err := os.ReadDir(filepath.Join(dir, ".tool-output"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 spill file, err=%v count=%d", err, len(entries))
	}
	fname := entries[0].Name()
	if !strings.HasPrefix(fname, "nuclei_scan_v2-") || !strings.HasSuffix(fname, ".txt") {
		t.Fatalf("unexpected sanitized spill filename: %q", fname)
	}
	fullPath := filepath.Join(dir, ".tool-output", fname)
	if !strings.Contains(bounded, fullPath) {
		t.Fatalf("bounded output missing exact spill path %q: %q", fullPath, bounded)
	}
	disk, err := os.ReadFile(fullPath)
	if err != nil || string(disk) != big {
		t.Fatalf("spilled file content mismatch: err=%v len=%d want=%d", err, len(disk), len(big))
	}
}

func TestWrapStreamIdleTimeout(t *testing.T) {
	// 1. Stalled stream cancels with idle timeout error.
	stalled := stubLLMProvider{
		streamFn: func(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
			return func(yield func(llm.StreamEvent, error) bool) {
				if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "chunk1"}, nil) {
					return
				}
				<-ctx.Done()
			}
		},
	}
	wrapped := WrapStreamIdleTimeout(stalled, 50*time.Millisecond)
	var gotText strings.Builder
	var gotErr error
	for ev, err := range wrapped.Stream(t.Context(), llm.CompletionRequest{}) {
		if err != nil {
			gotErr = err
			break
		}
		gotText.WriteString(ev.Text)
	}
	if gotText.String() != "chunk1" {
		t.Fatalf("lost pre-stall chunk: %q", gotText.String())
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "idle timeout") {
		t.Fatalf("expected idle timeout error, got %v", gotErr)
	}

	// 2. Active stream emitting chunks faster than idleTimeout succeeds cleanly.
	active := stubLLMProvider{
		streamFn: func(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
			return func(yield func(llm.StreamEvent, error) bool) {
				for _, chunk := range []string{"a", "b", "c", "d"} {
					select {
					case <-time.After(15 * time.Millisecond):
					case <-ctx.Done():
						return
					}
					if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: chunk}, nil) {
						return
					}
				}
			}
		},
	}
	wrappedActive := WrapStreamIdleTimeout(active, 80*time.Millisecond)
	gotText.Reset()
	for ev, err := range wrappedActive.Stream(t.Context(), llm.CompletionRequest{}) {
		if err != nil {
			t.Fatalf("active stream unexpectedly failed: %v", err)
		}
		gotText.WriteString(ev.Text)
	}
	if gotText.String() != "abcd" {
		t.Fatalf("active stream text = %q, want abcd", gotText.String())
	}
}

func TestValidateThreatModelSections(t *testing.T) {
	valid := `# Target Threat Model

## Overview
Public API backed by PostgreSQL.

## Trust Boundaries
Browser <-> API Gateway <-> Internal Billing Service.

## Attack Surface
REST endpoints /api/v1/* and webhook receiver.

## Severity Calibration
Cross-tenant data access = High/Critical; verbose stack traces = Low.
`
	if err := ValidateThreatModelSections(valid); err != nil {
		t.Fatalf("valid threat model rejected: %v", err)
	}

	// Numbered / differing heading depths should also pass.
	numbered := "### 1. Overview\nx\n#### 2. Trust Boundaries\ny\n# Attack Surface\nz\n## Severity Calibration\nw\n"
	if err := ValidateThreatModelSections(numbered); err != nil {
		t.Fatalf("numbered valid threat model rejected: %v", err)
	}

	// Missing sections must fail and name the missing sections.
	incomplete := "## Overview\nOnly overview\n## Attack Surface\nEndpoints\n"
	err := ValidateThreatModelSections(incomplete)
	if err == nil {
		t.Fatal("expected error for missing required threat model sections")
	}
	if !strings.Contains(err.Error(), "Trust Boundaries") || !strings.Contains(err.Error(), "Severity Calibration") {
		t.Fatalf("error did not list missing sections: %v", err)
	}
}

func TestStrixToolsNilDBAndReportFindingValidation(t *testing.T) {
	// Strix DB tools must fail cleanly (no panic) when pg == nil.
	ts := NewToolSet(nil, "worker-1")
	ts.SetTaskID(1)
	for _, tl := range ts.PlannerTools() {
		switch tl.Name() {
		case "record_coverage", "update_coverage", "list_coverage",
			"get_threat_model", "save_threat_model", "amend_threat_model",
			"register_test_object", "list_test_objects":
			res, err := tl.Call(t.Context(), json.RawMessage(`{}`), nil)
			if err != nil {
				t.Fatalf("%s returned transport err: %v", tl.Name(), err)
			}
			if !res.IsError || !strings.Contains(res.Flatten(), "unavailable without DB") {
				t.Fatalf("%s expected unavailable-without-DB error, got IsError=%v %q", tl.Name(), res.IsError, res.Flatten())
			}
		}
	}

	// BuiltinToolSeeds must contain all 8 Strix tools with expected agent bindings.
	seeds := BuiltinToolSeeds()
	byKey := make(map[string]ToolSeed, len(seeds))
	for _, s := range seeds {
		byKey[s.Key] = s
	}
	hasAgent := func(agents []string, want string) bool {
		for _, a := range agents {
			if a == want {
				return true
			}
		}
		return false
	}
	for _, key := range []string{
		"record_coverage", "update_coverage", "list_coverage",
		"get_threat_model", "amend_threat_model",
		"register_test_object", "list_test_objects",
	} {
		s, ok := byKey[key]
		if !ok || !hasAgent(s.Agents, "worker") || !hasAgent(s.Agents, "planner") {
			t.Errorf("seed %q expected bound to worker+planner, got ok=%v agents=%v", key, ok, s.Agents)
		}
	}
	if s, ok := byKey["save_threat_model"]; !ok || !hasAgent(s.Agents, "planner") || hasAgent(s.Agents, "worker") {
		t.Errorf("save_threat_model expected planner-only, got ok=%v agents=%v", ok, s.Agents)
	}
}

func TestStrixToolsEndToEndWithDB(t *testing.T) {
	d := testDB(t)
	defer d.Close()

	task, err := d.CreateTask("strix tools e2e", "verify coverage, threat model, test objects, finding calibration", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)

	ts := NewToolSet(d.Exploration(task.ExplorationID), "worker-1")
	ts.SetDB(d)
	ts.SetTaskID(task.ID)

	// 1. report_finding validates medium confidence requires confidence_rationale.
	res, err := ts.addFinding().Call(t.Context(), json.RawMessage(`{"vulnclass":"XSS","severity":"low","summary":"missing rationale","confidence":"medium"}`), nil)
	if err != nil || !res.IsError || !strings.Contains(res.Flatten(), "confidence_rationale") {
		t.Fatalf("expected confidence_rationale error, got err=%v res=%s", err, res.Flatten())
	}

	// 2. report_finding calibrates severity from cvss_breakdown and persists metadata.
	res, err = ts.addFinding().Call(t.Context(), json.RawMessage(`{
		"vulnclass":"SQLi",
		"name":"Search SQLi",
		"severity":"low",
		"summary":"Unauthenticated SQL injection in /search",
		"evidence":"sqlmap confirmed",
		"cvss_breakdown":{"av":"N","ac":"L","pr":"N","ui":"N","s":"U","c":"H","i":"H","a":"H"},
		"cwe":"89",
		"cve":"cve-2025-12345",
		"confidence":"high",
		"counterevidence":"clean parameter returned normal 200",
		"remediation":"use parameterized queries",
		"assumptions":"public endpoint",
		"poc_script":"curl https://target/search?q=1%27"
	}`), nil)
	if err != nil || !strings.HasPrefix(res.Flatten(), "finding recorded: ") {
		t.Fatalf("report_finding failed: err=%v res=%s", err, res.Flatten())
	}
	var rec db.RecordedFinding
	if err := json.Unmarshal([]byte(strings.SplitN(res.Flatten(), "\n", 2)[1]), &rec); err != nil {
		t.Fatal(err)
	}
	f, err := d.GetFinding(rec.FindingID)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if f.Severity != "critical" || f.CVSSScore != 9.8 || f.CVSSVector != "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H" ||
		f.CWE != "CWE-89" || f.CVE != "CVE-2025-12345" || f.Remediation != "use parameterized queries" || f.PoCScript == "" {
		t.Fatalf("unexpected persisted finding metadata: %+v", f)
	}

	// 3. Duplicate submission is blocked and returns duplicate_of.
	dupRes, err := ts.addFinding().Call(t.Context(), json.RawMessage(`{
		"vulnclass":"SQLi",
		"severity":"critical",
		"summary":"Unauthenticated SQL injection in /search",
		"evidence":"duplicate"
	}`), nil)
	if err != nil || dupRes.IsError {
		t.Fatalf("duplicate report_finding error: %v %s", err, dupRes.Flatten())
	}
	var dupOut struct {
		OK          bool  `json:"ok"`
		DuplicateOf int64 `json:"duplicate_of"`
	}
	if err := json.Unmarshal([]byte(dupRes.Flatten()), &dupOut); err != nil || dupOut.OK || dupOut.DuplicateOf != rec.NodeID {
		t.Fatalf("expected duplicate_of=%d, got %s", rec.NodeID, dupRes.Flatten())
	}

	// 4. Coverage ledger tools: enforce evidence on ruled_out, detect duplicate, update history.
	covErr, _ := ts.recordCoverage().Call(t.Context(), json.RawMessage(`{"surface":"/api/admin","risk_area":"BFLA","outcome":"ruled_out"}`), nil)
	if !covErr.IsError {
		t.Fatalf("expected error when ruled_out lacks evidence: %s", covErr.Flatten())
	}
	covOK, _ := ts.recordCoverage().Call(t.Context(), json.RawMessage(`{"surface":"/api/admin","risk_area":"BFLA","outcome":"needs_follow_up","evidence":"need admin role check"}`), nil)
	if covOK.IsError {
		t.Fatalf("record_coverage failed: %s", covOK.Flatten())
	}
	var covCreated struct {
		OK      bool  `json:"ok"`
		EntryID int64 `json:"entry_id"`
	}
	if err := json.Unmarshal([]byte(covOK.Flatten()), &covCreated); err != nil || !covCreated.OK || covCreated.EntryID <= 0 {
		t.Fatalf("bad record_coverage output: %s", covOK.Flatten())
	}
	covDup, _ := ts.recordCoverage().Call(t.Context(), json.RawMessage(`{"surface":"/api/admin","risk_area":"BFLA","outcome":"ruled_out","evidence":"RequireAdmin"}`), nil)
	if !strings.Contains(covDup.Flatten(), `"duplicate":true`) {
		t.Fatalf("expected duplicate response from record_coverage, got %s", covDup.Flatten())
	}
	covUpd, _ := ts.updateCoverage().Call(t.Context(), json.RawMessage(`{"id":`+strings.TrimSpace(jsonNumber(covCreated.EntryID))+`,"outcome":"ruled_out","evidence":"Enforced by RequireAdmin middleware"}`), nil)
	if covUpd.IsError || !strings.Contains(covUpd.Flatten(), `"ruled_out"`) {
		t.Fatalf("update_coverage failed: %s", covUpd.Flatten())
	}

	// 5. Shared threat model + amendments + test objects + graph_overview integration.
	tmBad, _ := ts.saveThreatModel().Call(t.Context(), json.RawMessage(`{"target_key":"api.example","content_md":"## Overview\nmissing rest"}`), nil)
	if !tmBad.IsError {
		t.Fatalf("expected missing section error from save_threat_model")
	}
	tmGood, _ := ts.saveThreatModel().Call(t.Context(), json.RawMessage(`{"target_key":"api.example","content_md":"## Overview\na\n## Trust Boundaries\nb\n## Attack Surface\nc\n## Severity Calibration\nd"}`), nil)
	if tmGood.IsError {
		t.Fatalf("save_threat_model failed: %s", tmGood.Flatten())
	}
	tmAmend, _ := ts.amendThreatModel().Call(t.Context(), json.RawMessage(`{"target_key":"api.example","note":"Discovered /internal/debug"}`), nil)
	if tmAmend.IsError || !strings.Contains(tmAmend.Flatten(), `"amendment_count":1`) {
		t.Fatalf("amend_threat_model failed: %s", tmAmend.Flatten())
	}
	toReg, _ := ts.registerTestObject().Call(t.Context(), json.RawMessage(`{"identifier":"test-acct-1","kind":"account","details":{"email":"test-acct-1@ex.test","password":"secret"}}`), nil)
	if toReg.IsError || strings.Contains(toReg.Flatten(), "secret") {
		t.Fatalf("register_test_object failed or leaked secret: %s", toReg.Flatten())
	}

	overview := ts.graphOverviewData()
	if overview["coverage_ledger_summary"] == nil {
		t.Fatalf("graph_overview missing coverage_ledger_summary: %+v", overview)
	}
	if overview["threat_models"] == nil {
		t.Fatalf("graph_overview missing threat_models: %+v", overview)
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
