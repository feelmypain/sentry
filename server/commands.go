package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/feelmypain/sentry/db"
)

// pgListCommands returns tool executions (any tool) from the activity table.
func (s *Server) pgListCommands(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 0)
	size := atoiDefault(q.Get("size"), 50)
	keyword := q.Get("q")
	expID := commandTaskFilter(q.Get("task"))
	if !isOwner(r) {
		if expID == nil {
			writeErr(w, http.StatusForbidden, "owner role required")
			return
		}
		if !s.authorizeExplorationID(r, *expID) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
	}

	records, total, err := s.m.PG().ListCommands(expID, keyword, page, size)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"commands": records, "total": total})
}

// pgToolStats returns per-tool call counts for the tool-execution history, under
// the same task/keyword filters the list takes — the summary describes the whole
// filtered set, not the page on screen.
func (s *Server) pgToolStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	expID := commandTaskFilter(q.Get("task"))
	if !isOwner(r) {
		if expID == nil {
			writeErr(w, http.StatusForbidden, "owner role required")
			return
		}
		if !s.authorizeExplorationID(r, *expID) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
	}
	pg := s.m.PG()
	if pg == nil {
		writeJSON(w, 200, map[string]any{"stats": []db.ToolStat{}})
		return
	}
	stats, err := pg.ToolStats(expID, q.Get("q"))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"stats": stats})
}

// commandTaskFilter parses the ?task= exploration id. Absent or unparsable → nil
// (no filter), matching the list endpoint's long-standing lenient behaviour.
func commandTaskFilter(v string) *int64 {
	if v == "" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// pgListLLMRecords returns paginated LLM call records.
func (s *Server) pgListLLMRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 0)
	size := atoiDefault(q.Get("size"), 50)
	model := q.Get("model")
	session := q.Get("session")
	task := strings.TrimSpace(q.Get("task"))
	if !isOwner(r) {
		if task == "" {
			writeErr(w, http.StatusForbidden, "owner role required")
			return
		}
		tid, err := strconv.ParseInt(task, 10, 64)
		if err != nil || !s.authorizeTaskID(r, tid) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
	}

	pg := s.m.PG()
	records, total, err := pg.ListLLMRecords(model, session, task, page, size)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	pricingByProfile, modelByProfile := profilePricingMap(pg)
	enriched := make([]enrichedLLMRecord, 0, len(records))
	for _, rec := range records {
		enriched = append(enriched, enrichLLMRecord(rec, pricingByProfile, modelByProfile))
	}
	writeJSON(w, 200, map[string]any{"records": enriched, "total": total})
}

// pgTokenByModel returns a task's LLM token usage grouped by model, from the
// always-on llm_usage metering ledger. Accurate even with per-agent model bindings,
// pool rotation/failover, and interrupted runs (every call is metered on success or
// error). No recording toggle required.
func (s *Server) pgTokenByModel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("task"))
	if id == "" {
		writeErr(w, 400, "missing task")
		return
	}
	if !isOwner(r) {
		tid, err := strconv.ParseInt(id, 10, 64)
		if err != nil || !s.authorizeTaskID(r, tid) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
	}
	pg := s.m.PG()
	if pg == nil {
		writeJSON(w, 200, map[string]any{"models": []enrichedModelTokenStat{}})
		return
	}
	models, err := pg.TokenByModel(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	pricingByProfile, modelByProfile := profilePricingMap(pg)
	enriched := make([]enrichedModelTokenStat, 0, len(models))
	for _, m := range models {
		enriched = append(enriched, enrichModelTokenStat(m, pricingByProfile, modelByProfile))
	}
	writeJSON(w, 200, map[string]any{"models": enriched})
}

// pgUsageStats returns global llm_usage aggregates for the dashboard's "new" token
// view: per-profile totals (all-time) + per-(profile, day) buckets for the daily
// chart. Sourced from the always-on metering ledger, so it is accurate across
// per-agent bindings, pool rotation, and interrupted runs.
func (s *Server) pgUsageStats(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeJSON(w, 200, map[string]any{"by_profile": []enrichedProfileUsage{}, "daily": []db.ProfileDayUsage{}})
		return
	}
	days := atoiDefault(r.URL.Query().Get("days"), 365)
	byProfile, err := pg.UsageByProfile()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	daily, err := pg.UsageDaily(days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	pricingByProfile, modelByProfile := profilePricingMap(pg)
	enriched := make([]enrichedProfileUsage, 0, len(byProfile))
	for _, u := range byProfile {
		enriched = append(enriched, enrichProfileUsage(u, pricingByProfile, modelByProfile))
	}
	writeJSON(w, 200, map[string]any{"by_profile": enriched, "daily": daily})
}

// pgLLMTasks returns distinct recorded tasks with counts, for the page's task
// picker (pick a task → filter the list, then delete its conversations).
func (s *Server) pgLLMTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.m.PG().LLMTasks()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !isOwner(r) {
		filtered := make([]db.LLMTask, 0, len(tasks))
		for _, item := range tasks {
			tid, err := strconv.ParseInt(item.TaskID, 10, 64)
			if err == nil && s.authorizeTaskID(r, tid) {
				filtered = append(filtered, item)
			}
		}
		tasks = filtered
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks})
}

// pgDeleteLLMRecords removes all LLM records for one exact task_id (the same
// match the task picker uses). Empty task → 400. Returns rows deleted.
func (s *Server) pgDeleteLLMRecords(w http.ResponseWriter, r *http.Request) {
	task := strings.TrimSpace(r.URL.Query().Get("task"))
	if task == "" {
		writeErr(w, 400, "missing task")
		return
	}
	if !isOwner(r) {
		tid, err := strconv.ParseInt(task, 10, 64)
		if err != nil || !s.authorizeTaskID(r, tid) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
	}
	n, err := s.m.PG().DeleteLLMRecords(task)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// pgGetLLMRecord returns a single LLM record with full request/response bodies.
func (s *Server) pgGetLLMRecord(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid id")
		return
	}
	rec, err := s.m.PG().GetLLMRecord(id)
	if err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if !isOwner(r) {
		allowed := false
		if rec.TaskID != "" {
			if tid, err := strconv.ParseInt(rec.TaskID, 10, 64); err == nil {
				allowed = s.authorizeTaskID(r, tid)
			}
		} else if strings.HasPrefix(rec.SessionID, "conv-") {
			if cid, err := strconv.ParseInt(strings.TrimPrefix(rec.SessionID, "conv-"), 10, 64); err == nil {
				allowed = s.authorizeConversationID(r, cid)
			}
		}
		if !allowed {
			writeErr(w, 404, "not found")
			return
		}
	}
	pricingByProfile, modelByProfile := profilePricingMap(s.m.PG())
	writeJSON(w, 200, enrichLLMRecord(*rec, pricingByProfile, modelByProfile))
}
