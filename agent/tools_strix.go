package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// SetDB attaches the shared *db.DB handle so coverage ledger, shared threat
// model, and test-object registry tools can persist task-scoped records.
// Nil-safe: when nil, those tools return an explicit "unavailable without DB" error.
func (t *ToolSet) SetDB(pg *db.DB)   { t.pg = pg }
func (w *Worker) SetDB(pg *db.DB)    { w.pg = pg }
func (p *Planner) SetDB(pg *db.DB)   { p.pg = pg }
func (m *MainAgent) SetDB(pg *db.DB) { m.pg = pg }

// SetProvider attaches the LLM provider and model identifier to ToolSet so
// report_finding can run LLM-assisted duplicate detection against existing findings.
func (t *ToolSet) SetProvider(prov llm.Provider, model string) {
	t.prov = prov
	t.model = model
}

func (t *ToolSet) resolveTaskID() int64 {
	if t.taskID > 0 {
		return t.taskID
	}
	if t.ts != nil {
		if id, err := t.ts.TaskID(); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func (t *ToolSet) needDB(name string, run func(context.Context, int64, json.RawMessage) (actool.Result, error)) func(context.Context, json.RawMessage) (actool.Result, error) {
	return func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		if t.pg == nil {
			return actool.Errorf(name + " is unavailable without DB context"), nil
		}
		taskID := t.resolveTaskID()
		if taskID <= 0 {
			return actool.Errorf(name + " requires task context (active task_id)"), nil
		}
		return run(ctx, taskID, in)
	}
}

var (
	threatModelRequiredSections = []string{
		"Overview",
		"Trust Boundaries",
		"Attack Surface",
		"Severity Calibration",
	}
	mdHeadingRe = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*#*\s*$`)
)

// ValidateThreatModelSections verifies that contentMD contains Markdown headings
// for all required canonical threat model sections: Overview, Trust Boundaries,
// Attack Surface, and Severity Calibration.
func ValidateThreatModelSections(contentMD string) error {
	if strings.TrimSpace(contentMD) == "" {
		return fmt.Errorf("content_md is required and must include sections: %s", strings.Join(threatModelRequiredSections, ", "))
	}
	matches := mdHeadingRe.FindAllStringSubmatch(contentMD, -1)
	headings := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 2 {
			headings = append(headings, strings.ToLower(strings.TrimSpace(m[1])))
		}
	}
	var missing []string
	for _, req := range threatModelRequiredSections {
		needle := strings.ToLower(req)
		found := false
		for _, h := range headings {
			if strings.Contains(h, needle) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("threat model missing required section heading(s): %s (required: %s)",
			strings.Join(missing, ", "), strings.Join(threatModelRequiredSections, ", "))
	}
	return nil
}

// --- Coverage Ledger tools ---

var coverageOutcomeEnum = []string{
	db.CoverageReported,
	db.CoverageNoIssue,
	db.CoverageRuledOut,
	db.CoverageNotApplicable,
	db.CoverageNeedsFollowUp,
}

func (t *ToolSet) recordCoverage() actool.CoreTool {
	return writeTool("record_coverage",
		"Record a tested (surface, risk_area) entry in this task's risk-class coverage ledger. "+
			"Outcomes: reported | no_issue_found | ruled_out | not_applicable | needs_follow_up. "+
			"Evidence is mandatory for ruled_out (name the specific enforcing control verified via negative control), not_applicable, and needs_follow_up. "+
			"If an entry for (surface, risk_area) already exists, returns duplicate=true with existing entry_id so you can call update_coverage.",
		obj(map[string]any{
			"surface":   str("tested endpoint, route, service, or component"),
			"risk_area": str("vulnerability class or risk area tested (e.g. IDOR, SQLi, BFLA, SSRF, Auth)"),
			"outcome":   map[string]any{"type": "string", "enum": coverageOutcomeEnum, "description": "coverage outcome"},
			"evidence":  str("concrete proof/rationale (mandatory for ruled_out, not_applicable, needs_follow_up)"),
		}, "surface", "risk_area", "outcome"),
		t.needDB("record_coverage", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Surface  string `json:"surface"`
				RiskArea string `json:"risk_area"`
				Outcome  string `json:"outcome"`
				Evidence string `json:"evidence"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			a.Outcome = strings.TrimSpace(a.Outcome)
			if !db.ValidCoverageOutcome(a.Outcome) {
				return actool.Errorf(fmt.Sprintf("invalid outcome %q (expected one of: %s)", a.Outcome, strings.Join(coverageOutcomeEnum, ", "))), nil
			}
			if db.CoverageOutcomeRequiresEvidence(a.Outcome) && strings.TrimSpace(a.Evidence) == "" {
				return actool.Errorf(fmt.Sprintf("evidence is required when outcome is %q", a.Outcome)), nil
			}
			entry, dup, err := t.pg.RecordCoverageEntry(taskID, a.Surface, a.RiskArea, a.Outcome, a.Evidence, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if dup {
				return jsonResult(map[string]any{
					"ok":        false,
					"duplicate": true,
					"entry_id":  entry.ID,
					"entry":     entry,
					"message":   fmt.Sprintf("coverage entry #%d already exists for (%s, %s); call update_coverage with id=%d to update it", entry.ID, entry.Surface, entry.RiskArea, entry.ID),
				})
			}
			return jsonResult(map[string]any{
				"ok":       true,
				"entry_id": entry.ID,
				"entry":    entry,
			})
		}))
}

func (t *ToolSet) updateCoverage() actool.CoreTool {
	return writeTool("update_coverage",
		"Update an existing coverage ledger entry by id, preserving prior outcome/evidence transitions in its history.",
		obj(map[string]any{
			"id":       idp("existing coverage entry id"),
			"outcome":  map[string]any{"type": "string", "enum": coverageOutcomeEnum, "description": "new coverage outcome"},
			"evidence": str("updated evidence/rationale (mandatory for ruled_out, not_applicable, needs_follow_up)"),
		}, "id", "outcome"),
		t.needDB("update_coverage", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				ID       json.RawMessage `json:"id"`
				Outcome  string          `json:"outcome"`
				Evidence string          `json:"evidence"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id := pid(a.ID)
			if id <= 0 {
				return actool.Errorf("id is required"), nil
			}
			a.Outcome = strings.TrimSpace(a.Outcome)
			if !db.ValidCoverageOutcome(a.Outcome) {
				return actool.Errorf(fmt.Sprintf("invalid outcome %q (expected one of: %s)", a.Outcome, strings.Join(coverageOutcomeEnum, ", "))), nil
			}
			if db.CoverageOutcomeRequiresEvidence(a.Outcome) && strings.TrimSpace(a.Evidence) == "" {
				return actool.Errorf(fmt.Sprintf("evidence is required when outcome is %q", a.Outcome)), nil
			}
			updated, err := t.pg.UpdateCoverageEntry(taskID, id, a.Outcome, a.Evidence, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"ok":    true,
				"entry": updated,
			})
		}))
}

func (t *ToolSet) listCoverage() actool.CoreTool {
	return readTool("list_coverage",
		"List risk-class coverage ledger entries and outcome summary counts for this task. Optional outcome filter.",
		obj(map[string]any{
			"outcome": str("optional filter: reported | no_issue_found | ruled_out | not_applicable | needs_follow_up"),
		}),
		t.needDB("list_coverage", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Outcome string `json:"outcome"`
			}
			_ = json.Unmarshal(in, &a)
			filter := strings.TrimSpace(a.Outcome)
			if filter != "" && !db.ValidCoverageOutcome(filter) {
				return actool.Errorf(fmt.Sprintf("invalid outcome filter %q", filter)), nil
			}
			entries, err := t.pg.ListCoverageEntries(taskID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			summary := db.SummarizeCoverageEntries(entries)
			if filter != "" {
				filtered := make([]db.CoverageEntry, 0, len(entries))
				for _, e := range entries {
					if e.Outcome == filter {
						filtered = append(filtered, e)
					}
				}
				entries = filtered
			}
			return jsonResult(map[string]any{
				"summary": summary,
				"entries": entries,
			})
		}))
}

// --- Shared Threat Model tools ---

func (t *ToolSet) getThreatModel() actool.CoreTool {
	return readTool("get_threat_model",
		"Read this task's shared target threat model(s) and pending worker amendments. Omit target_key to list all target threat models.",
		obj(map[string]any{
			"target_key": str("optional host/URL/repo key (omit to return all threat models for this task)"),
		}),
		t.needDB("get_threat_model", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TargetKey string `json:"target_key"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.TargetKey) != "" {
				tm, err := t.pg.GetThreatModel(taskID, a.TargetKey)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if tm == nil {
					return jsonResult(map[string]any{
						"found":      false,
						"target_key": db.NormalizeThreatTargetKey(a.TargetKey),
					})
				}
				return jsonResult(map[string]any{
					"found":        true,
					"threat_model": tm,
				})
			}
			models, err := t.pg.ListThreatModels(taskID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"threat_models": models,
				"total":         len(models),
			})
		}))
}

func (t *ToolSet) saveThreatModel() actool.CoreTool {
	return writeTool("save_threat_model",
		"Save the canonical Markdown threat model baseline for a target. Must contain headings for: Overview, Trust Boundaries, Attack Surface, and Severity Calibration. Set clear_amendments=true after incorporating pending worker amendments.",
		obj(map[string]any{
			"target_key":       str("target host, URL, or repo key (defaults to 'default')"),
			"content_md":       str("Markdown threat model with required sections: Overview, Trust Boundaries, Attack Surface, Severity Calibration"),
			"clear_amendments": map[string]any{"type": "boolean", "description": "optional: clear pending amendments after merging them into content_md"},
		}, "content_md"),
		t.needDB("save_threat_model", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TargetKey       string `json:"target_key"`
				ContentMD       string `json:"content_md"`
				ClearAmendments bool   `json:"clear_amendments"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if err := ValidateThreatModelSections(a.ContentMD); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			tm, err := t.pg.SaveThreatModel(taskID, a.TargetKey, a.ContentMD, t.worker, a.ClearAmendments)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"ok":           true,
				"threat_model": tm,
			})
		}))
}

func (t *ToolSet) amendThreatModel() actool.CoreTool {
	return writeTool("amend_threat_model",
		"Atomically append a factual architectural/trust-boundary discovery note to a target's shared threat model without overwriting the planner's baseline.",
		obj(map[string]any{
			"target_key": str("target host, URL, or repo key (defaults to 'default')"),
			"note":       str("concise factual discovery to append to the threat model"),
		}, "note"),
		t.needDB("amend_threat_model", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TargetKey string `json:"target_key"`
				Note      string `json:"note"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if strings.TrimSpace(a.Note) == "" {
				return actool.Errorf("note is required"), nil
			}
			tm, err := t.pg.AmendThreatModel(taskID, a.TargetKey, a.Note, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"ok":              true,
				"target_key":      tm.TargetKey,
				"amendment_count": len(tm.Amendments),
				"threat_model":    tm,
			})
		}))
}

// --- Test-Object Registry tools ---

func (t *ToolSet) registerTestObject() actool.CoreTool {
	return writeTool("register_test_object",
		"Register an identifier created or provisioned as a test-owned object (test account, tenant, record ID, uploaded file) for this engagement. Registered identifiers are surfaced to the operational-safety approval judge; secret keys in details are stripped automatically.",
		obj(map[string]any{
			"identifier": str("unique non-secret identifier for the test object (e.g. username, email, record ID, filename)"),
			"kind":       str("object kind (e.g. account, tenant, record, file, object)"),
			"details":    map[string]any{"type": "object", "description": "optional non-secret metadata about the test object (credential keys are stripped)"},
		}, "identifier"),
		t.needDB("register_test_object", func(_ context.Context, taskID int64, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Identifier string         `json:"identifier"`
				Kind       string         `json:"kind"`
				Details    map[string]any `json:"details"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if strings.TrimSpace(a.Identifier) == "" {
				return actool.Errorf("identifier is required"), nil
			}
			o, err := t.pg.RegisterTestObject(taskID, a.Identifier, a.Kind, "agent", a.Details, t.worker)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"ok":          true,
				"test_object": o,
			})
		}))
}

func (t *ToolSet) listTestObjects() actool.CoreTool {
	return readTool("list_test_objects",
		"List all test-owned objects registered for this task (test accounts, records, uploaded artifacts).",
		obj(map[string]any{}),
		t.needDB("list_test_objects", func(_ context.Context, taskID int64, _ json.RawMessage) (actool.Result, error) {
			objs, err := t.pg.ListTestObjects(taskID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"test_objects": objs,
				"total":        len(objs),
			})
		}))
}
