package agent

import (
	"context"

	"github.com/feelmypain/sentry/db"
)

// FindingRecorder is injected by the host; agents never synthesize or copy
// evidence bodies themselves. Its implementation owns the atomic write.
type FindingRecorder interface {
	Record(context.Context, db.RecordFindingInput, []db.TrafficRef) (*db.RecordedFinding, error)
}

// Tool-use guidance is appended without replacing the user's editable prompt.
// It does not require capture or claim that unavailable traffic tools exist.
const findingTrafficGuidance = "\n\n**Vulnerability traffic evidence (optional)**: when reporting a finding via report_finding, if you have HTTP request/response pairs you have reviewed and confirmed support the finding, use traffic_refs to bind their real IDs in reproduction order; domain and time are only candidate filters and do not imply a relationship. For non-HTTP findings such as TCP, or when nothing was captured or there is no exact match, omit it or pass []; keep command output, logs, and other verifiable evidence in evidence, and ideally explain why nothing was bound. Do not guess IDs, and do not re-probe just to fill in packets."

func (t *ToolSet) SetFindingRecorder(r FindingRecorder)   { t.findingRecorder = r }
func (w *Worker) SetFindingRecorder(r FindingRecorder)    { w.findingRecorder = r }
func (p *Planner) SetFindingRecorder(r FindingRecorder)   { p.findingRecorder = r }
func (m *MainAgent) SetFindingRecorder(r FindingRecorder) { m.findingRecorder = r }
