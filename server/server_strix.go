package server

import (
	"net/http"
	"sort"
	"strings"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/llmrec"
)

// ---------- task-scoped coverage ledger, threat model & test objects ----------

// taskCoverageLedger serves GET /api/tasks/{id}/coverage-ledger.
func (s *Server) taskCoverageLedger(w http.ResponseWriter, r *http.Request) {
	t, ok := s.resolveAuthorizedTask(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	taskID, err := parseTaskID(t.ID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	entries, err := pg.ListCoverageEntries(taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []db.CoverageEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"summary": db.SummarizeCoverageEntries(entries),
	})
}

// taskThreatModel serves GET /api/tasks/{id}/threat-model.
func (s *Server) taskThreatModel(w http.ResponseWriter, r *http.Request) {
	t, ok := s.resolveAuthorizedTask(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	taskID, err := parseTaskID(t.ID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	models, err := pg.ListThreatModels(taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if models == nil {
		models = []db.ThreatModel{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models": models,
	})
}

// taskTestObjects serves GET /api/tasks/{id}/test-objects.
func (s *Server) taskTestObjects(w http.ResponseWriter, r *http.Request) {
	t, ok := s.resolveAuthorizedTask(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	taskID, err := parseTaskID(t.ID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	objects, err := pg.ListTestObjects(taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if objects == nil {
		objects = []db.TestObject{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"objects": objects,
	})
}

// ---------- LLM USD cost & cache hit-rate telemetry enrichment ----------

type enrichedProfileUsage struct {
	db.ProfileUsage
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
}

type enrichedModelTokenStat struct {
	db.ModelTokenStat
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
}

type enrichedLLMRecord struct {
	db.LLMRecord
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
}

// profilePricingMap loads all LLM profiles from PG and returns:
//   - byName: profile name → configured pricing override
//   - modelByProfile: profile name → configured model identifier
func profilePricingMap(pg *db.DB) (byName map[string]*llmrec.ProfilePricing, modelByProfile map[string]string) {
	byName = map[string]*llmrec.ProfilePricing{}
	modelByProfile = map[string]string{}
	if pg == nil {
		return byName, modelByProfile
	}
	profs, err := pg.ListProfiles()
	if err != nil {
		return byName, modelByProfile
	}
	for _, p := range profs {
		if p == nil || p.Name == "" {
			continue
		}
		byName[p.Name] = &llmrec.ProfilePricing{
			InputPerMTok:       p.InputCostPerMTok,
			OutputPerMTok:      p.OutputCostPerMTok,
			CachedInputPerMTok: p.CachedInputCostPerMTok,
			ZeroCost:           p.ZeroCost,
		}
		if p.Model != "" {
			modelByProfile[p.Name] = p.Model
		}
	}
	return byName, modelByProfile
}

// pricingForModel deterministically finds an explicit custom pricing override
// (custom non-zero rate or zero_cost=true) from any profile targeting model.
// Returns nil when no matching profile defines an override, letting
// llmrec.EstimateCostUSD fall back to built-in model rates.
func pricingForModel(model string, byName map[string]*llmrec.ProfilePricing, modelByProfile map[string]string) *llmrec.ProfilePricing {
	target := strings.TrimSpace(model)
	if target == "" || len(byName) == 0 || len(modelByProfile) == 0 {
		return nil
	}
	names := make([]string, 0, len(modelByProfile))
	for name, profModel := range modelByProfile {
		if strings.EqualFold(strings.TrimSpace(profModel), target) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		p := byName[name]
		if p != nil && (p.ZeroCost || p.InputPerMTok > 0 || p.OutputPerMTok > 0) {
			return p
		}
	}
	return nil
}

func enrichProfileUsage(u db.ProfileUsage, pricingByProfile map[string]*llmrec.ProfilePricing, modelByProfile map[string]string) enrichedProfileUsage {
	var custom *llmrec.ProfilePricing
	if pricingByProfile != nil {
		custom = pricingByProfile[u.ProfileName]
	}
	model := ""
	if modelByProfile != nil {
		model = modelByProfile[u.ProfileName]
	}
	if model == "" {
		model = u.ProfileName
	}
	return enrichedProfileUsage{
		ProfileUsage: u,
		EstimatedCostUSD: llmrec.EstimateCostUSD(
			model,
			int64(u.InputTokens),
			int64(u.OutputTokens),
			int64(u.CacheReadTokens),
			int64(u.CacheWriteTokens),
			custom,
		),
		CacheHitRate: llmrec.CacheHitRate(int64(u.InputTokens), int64(u.CacheReadTokens)),
	}
}

func enrichModelTokenStat(m db.ModelTokenStat, pricingByProfile map[string]*llmrec.ProfilePricing, modelByProfile map[string]string) enrichedModelTokenStat {
	custom := pricingForModel(m.Model, pricingByProfile, modelByProfile)
	return enrichedModelTokenStat{
		ModelTokenStat: m,
		EstimatedCostUSD: llmrec.EstimateCostUSD(
			m.Model,
			int64(m.InputTokens),
			int64(m.OutputTokens),
			int64(m.CacheReadTokens),
			int64(m.CacheWriteTokens),
			custom,
		),
		CacheHitRate: llmrec.CacheHitRate(int64(m.InputTokens), int64(m.CacheReadTokens)),
	}
}

func enrichLLMRecord(rec db.LLMRecord, pricingByProfile map[string]*llmrec.ProfilePricing, modelByProfile map[string]string) enrichedLLMRecord {
	var custom *llmrec.ProfilePricing
	if pricingByProfile != nil && rec.ProfileName != "" {
		custom = pricingByProfile[rec.ProfileName]
	}
	model := rec.Model
	if model == "" && modelByProfile != nil && rec.ProfileName != "" {
		model = modelByProfile[rec.ProfileName]
	}
	return enrichedLLMRecord{
		LLMRecord: rec,
		EstimatedCostUSD: llmrec.EstimateCostUSD(
			model,
			int64(rec.InputTokens),
			int64(rec.OutputTokens),
			int64(rec.CacheRead),
			int64(rec.CacheWrite),
			custom,
		),
		CacheHitRate: llmrec.CacheHitRate(int64(rec.InputTokens), int64(rec.CacheRead)),
	}
}
