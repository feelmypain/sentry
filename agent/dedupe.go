package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/report"
	"github.com/Autumn-27/norma/llm"
)

// FindingCandidate describes a finding about to be persisted so
// CheckDuplicateFinding can detect duplicates before insertion.
type FindingCandidate struct {
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name,omitempty"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	Evidence  string  `json:"evidence,omitempty"`
	CVE       string  `json:"cve,omitempty"`
	AssetIDs  []int64 `json:"asset_ids,omitempty"`
}

// DuplicateResult reports whether a candidate finding duplicates an existing one.
type DuplicateResult struct {
	IsDuplicate bool   `json:"is_duplicate"`
	DuplicateID int64  `json:"duplicate_id,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

const dedupeJudgeTimeout = 15 * time.Second

func normalizeSummaryKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func normalizeCVEKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if norm, err := report.NormalizeCVE(s); err == nil && norm != "" {
		return norm
	}
	return strings.ToUpper(s)
}

func hasAssetOverlap(a, b []int64) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	set := make(map[int64]bool, len(a))
	for _, id := range a {
		if id > 0 {
			set[id] = true
		}
	}
	for _, id := range b {
		if id > 0 && set[id] {
			return true
		}
	}
	return false
}

func mergeAssetIDs(a, b []int64) []int64 {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, id := range a {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range b {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "..."
}

func unwrapJSONFence(s string) string {
	t := strings.TrimSpace(s)
	if len(t) > 6 && strings.HasPrefix(t, "```") && strings.HasSuffix(t, "```") {
		t = strings.TrimSpace(t[3 : len(t)-3])
		if !strings.HasPrefix(t, "{") {
			if _, rest, ok := strings.Cut(t, "\n"); ok {
				t = strings.TrimSpace(rest)
			}
		}
	}
	return t
}

// CheckDuplicateFinding checks whether cand duplicates any existing finding node.
//
// 1. Deterministic fast path: exact normalized CVE + overlapping asset_ids (or both
//    unanchored), or same vulnclass + exact normalized summary match.
// 2. Optional LLM-as-a-judge path (when prov != nil): asks a compact 15s-bounded
//    completion whether cand is the same root cause on the same surface as an
//    existing finding ID, verifying membership in existing before accepting.
//    Fails open (IsDuplicate: false) on any LLM or parse error.
func CheckDuplicateFinding(ctx context.Context, prov llm.Provider, model string, cand FindingCandidate, existing []*db.Node) DuplicateResult {
	if len(existing) == 0 {
		return DuplicateResult{}
	}

	candCVE := normalizeCVEKey(cand.CVE)
	candClass := strings.ToLower(strings.TrimSpace(cand.VulnClass))
	candSum := normalizeSummaryKey(cand.Summary)

	type compactExisting struct {
		ID        int64   `json:"id"`
		VulnClass string  `json:"vulnclass,omitempty"`
		Name      string  `json:"name,omitempty"`
		Severity  string  `json:"severity,omitempty"`
		CVE       string  `json:"cve,omitempty"`
		AssetIDs  []int64 `json:"asset_ids,omitempty"`
		Summary   string  `json:"summary,omitempty"`
	}

	validIDs := make(map[int64]bool, len(existing))
	judgeItems := make([]compactExisting, 0, min(len(existing), 50))

	for _, n := range existing {
		if n == nil || n.ID <= 0 {
			continue
		}
		var p struct {
			VulnClass string  `json:"vulnclass"`
			Name      string  `json:"name"`
			Severity  string  `json:"severity"`
			Summary   string  `json:"summary"`
			CVE       string  `json:"cve"`
			AssetIDs  []int64 `json:"asset_ids"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		existAssets := mergeAssetIDs(n.Anchors, p.AssetIDs)
		existCVE := normalizeCVEKey(p.CVE)
		existClass := strings.ToLower(strings.TrimSpace(p.VulnClass))
		existSum := normalizeSummaryKey(p.Summary)

		// Deterministic rule 1: same normalized CVE on overlapping assets (or both unanchored).
		if candCVE != "" && existCVE != "" && candCVE == existCVE {
			if (len(cand.AssetIDs) == 0 && len(existAssets) == 0) || hasAssetOverlap(cand.AssetIDs, existAssets) {
				return DuplicateResult{
					IsDuplicate: true,
					DuplicateID: n.ID,
					Reason:      fmt.Sprintf("duplicate CVE %s on overlapping asset(s) (existing finding #%d)", candCVE, n.ID),
				}
			}
		}

		// Deterministic rule 2: same vulnclass + exact normalized summary match.
		if candClass != "" && existClass == candClass && candSum != "" && existSum == candSum {
			return DuplicateResult{
				IsDuplicate: true,
				DuplicateID: n.ID,
				Reason:      fmt.Sprintf("exact duplicate vulnclass (%s) and summary (existing finding #%d)", strings.TrimSpace(cand.VulnClass), n.ID),
			}
		}

		validIDs[n.ID] = true
		if len(judgeItems) < 50 {
			judgeItems = append(judgeItems, compactExisting{
				ID:        n.ID,
				VulnClass: p.VulnClass,
				Name:      p.Name,
				Severity:  p.Severity,
				CVE:       existCVE,
				AssetIDs:  existAssets,
				Summary:   truncateRunes(p.Summary, 300),
			})
		}
	}

	if prov == nil || len(judgeItems) == 0 {
		return DuplicateResult{}
	}

	payload, err := json.Marshal(map[string]any{
		"candidate": map[string]any{
			"vulnclass": cand.VulnClass,
			"name":      cand.Name,
			"severity":  cand.Severity,
			"cve":       candCVE,
			"asset_ids": cand.AssetIDs,
			"summary":   truncateRunes(cand.Summary, 400),
			"evidence":  truncateRunes(cand.Evidence, 400),
		},
		"existing": judgeItems,
	})
	if err != nil {
		return DuplicateResult{}
	}

	jctx, cancel := context.WithTimeout(ctx, dedupeJudgeTimeout)
	defer cancel()

	temp := 0.0
	_ = model
	req := llm.CompletionRequest{
		System: []string{
			"You are a security finding deduplication judge. Decide if the candidate finding describes the EXACT SAME root cause on the SAME target surface/asset as one of the existing findings. Different endpoints, parameters, assets, or root causes are NOT duplicates. Output ONLY a single JSON object: {\"is_duplicate\":true|false,\"duplicate_id\":<existing id or 0>,\"reason\":\"concise reason\"}.",
		},
		Messages:    []llm.Message{llm.UserText(string(payload))},
		MaxTokens:   256,
		Temperature: &temp,
		Thinking:    "disabled",
	}

	msg, _, _, err := prov.Complete(jctx, req)
	if err != nil {
		return DuplicateResult{}
	}
	raw := unwrapJSONFence(msg.Text())
	if raw == "" {
		return DuplicateResult{}
	}
	var parsed struct {
		IsDuplicate bool            `json:"is_duplicate"`
		DuplicateID json.RawMessage `json:"duplicate_id"`
		Reason      string          `json:"reason"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return DuplicateResult{}
	}
	dupID := pid(parsed.DuplicateID)
	if !parsed.IsDuplicate || dupID <= 0 || !validIDs[dupID] {
		return DuplicateResult{}
	}
	reason := strings.TrimSpace(parsed.Reason)
	if reason == "" {
		reason = fmt.Sprintf("matches existing finding #%d", dupID)
	}
	return DuplicateResult{
		IsDuplicate: true,
		DuplicateID: dupID,
		Reason:      reason,
	}
}
