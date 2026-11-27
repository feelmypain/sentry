package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Risk-class coverage ledger outcomes (task_coverage_entries.outcome).
const (
	CoverageReported      = "reported"
	CoverageNoIssue       = "no_issue_found"
	CoverageRuledOut      = "ruled_out"
	CoverageNotApplicable = "not_applicable"
	CoverageNeedsFollowUp = "needs_follow_up"
)

// ValidCoverageOutcome reports whether s is a valid risk-class coverage outcome.
func ValidCoverageOutcome(s string) bool {
	switch s {
	case CoverageReported, CoverageNoIssue, CoverageRuledOut, CoverageNotApplicable, CoverageNeedsFollowUp:
		return true
	}
	return false
}

// CoverageOutcomeRequiresEvidence reports whether the outcome requires
// non-empty supporting evidence (rationale or proof).
func CoverageOutcomeRequiresEvidence(s string) bool {
	switch s {
	case CoverageRuledOut, CoverageNotApplicable, CoverageNeedsFollowUp:
		return true
	}
	return false
}

// CoverageHistoryItem records a previous outcome state before an update.
type CoverageHistoryItem struct {
	Outcome   string    `json:"outcome"`
	Evidence  string    `json:"evidence,omitempty"`
	Worker    string    `json:"worker,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CoverageEntry is one (surface, risk_area) coverage ledger row for a task.
type CoverageEntry struct {
	ID        int64                 `json:"id"`
	TaskID    int64                 `json:"task_id"`
	Surface   string                `json:"surface"`
	RiskArea  string                `json:"risk_area"`
	Outcome   string                `json:"outcome"`
	Evidence  string                `json:"evidence,omitempty"`
	Worker    string                `json:"worker,omitempty"`
	History   []CoverageHistoryItem `json:"history"`
	CreatedAt time.Time             `json:"created_at"`
	UpdatedAt time.Time             `json:"updated_at"`
}

// CoverageLedgerSummary aggregates counts across coverage entries by outcome.
type CoverageLedgerSummary struct {
	Total         int `json:"total"`
	Reported      int `json:"reported"`
	NoIssueFound  int `json:"no_issue_found"`
	RuledOut      int `json:"ruled_out"`
	NotApplicable int `json:"not_applicable"`
	NeedsFollowUp int `json:"needs_follow_up"`
}

const coverageEntryCols = `id, task_id, surface, risk_area, outcome, evidence, worker, history, created_at, updated_at`

func scanCoverageEntry(sc interface{ Scan(...any) error }) (*CoverageEntry, error) {
	var e CoverageEntry
	var historyRaw []byte
	if err := sc.Scan(
		&e.ID, &e.TaskID, &e.Surface, &e.RiskArea, &e.Outcome, &e.Evidence, &e.Worker,
		&historyRaw, &e.CreatedAt, &e.UpdatedAt,
	); err != nil {
		return nil, err
	}
	e.History = []CoverageHistoryItem{}
	if len(historyRaw) > 0 {
		_ = json.Unmarshal(historyRaw, &e.History)
		if e.History == nil {
			e.History = []CoverageHistoryItem{}
		}
	}
	return &e, nil
}

// RecordCoverageEntry inserts a new (surface, risk_area) coverage ledger entry for taskID.
// If an entry for (task_id, lower(surface), lower(risk_area)) already exists, it returns
// (existingEntry, true, nil) without overwriting so callers can explicitly call
// UpdateCoverageEntry.
func (d *DB) RecordCoverageEntry(taskID int64, surface, riskArea, outcome, evidence, worker string) (entry *CoverageEntry, duplicate bool, err error) {
	if taskID <= 0 {
		return nil, false, errors.New("task_id must be positive")
	}
	surface = strings.TrimSpace(utf8Clean(surface))
	riskArea = strings.TrimSpace(utf8Clean(riskArea))
	outcome = strings.TrimSpace(outcome)
	evidence = strings.TrimSpace(utf8Clean(evidence))
	worker = strings.TrimSpace(utf8Clean(worker))
	if surface == "" {
		return nil, false, errors.New("surface is required")
	}
	if riskArea == "" {
		return nil, false, errors.New("risk_area is required")
	}
	if !ValidCoverageOutcome(outcome) {
		return nil, false, fmt.Errorf("invalid coverage outcome %q", outcome)
	}
	if CoverageOutcomeRequiresEvidence(outcome) && evidence == "" {
		return nil, false, fmt.Errorf("coverage outcome %q requires non-empty evidence", outcome)
	}

	e, err := scanCoverageEntry(d.QueryRow(
		`INSERT INTO task_coverage_entries (task_id, surface, risk_area, outcome, evidence, worker)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (task_id, lower(surface), lower(risk_area)) DO NOTHING
		 RETURNING `+coverageEntryCols,
		taskID, surface, riskArea, outcome, evidence, worker,
	))
	if err == nil {
		return e, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	existing, err := scanCoverageEntry(d.QueryRow(
		`SELECT `+coverageEntryCols+`
		 FROM task_coverage_entries
		 WHERE task_id = $1 AND lower(surface) = lower($2) AND lower(risk_area) = lower($3)`,
		taskID, surface, riskArea,
	))
	if err != nil {
		return nil, false, err
	}
	return existing, true, nil
}

// UpdateCoverageEntry appends the previous outcome state to the entry's history JSONB
// and updates outcome, evidence, worker, and updated_at.
func (d *DB) UpdateCoverageEntry(taskID, id int64, outcome, evidence, worker string) (*CoverageEntry, error) {
	if taskID <= 0 || id <= 0 {
		return nil, errors.New("task_id and id must be positive")
	}
	outcome = strings.TrimSpace(outcome)
	evidence = strings.TrimSpace(utf8Clean(evidence))
	worker = strings.TrimSpace(utf8Clean(worker))
	if !ValidCoverageOutcome(outcome) {
		return nil, fmt.Errorf("invalid coverage outcome %q", outcome)
	}
	if CoverageOutcomeRequiresEvidence(outcome) && evidence == "" {
		return nil, fmt.Errorf("coverage outcome %q requires non-empty evidence", outcome)
	}

	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var prev CoverageHistoryItem
	if err := tx.QueryRow(
		`SELECT outcome, evidence, worker, updated_at
		 FROM task_coverage_entries
		 WHERE task_id = $1 AND id = $2
		 FOR UPDATE`,
		taskID, id,
	).Scan(&prev.Outcome, &prev.Evidence, &prev.Worker, &prev.UpdatedAt); err != nil {
		return nil, err
	}
	prev.UpdatedAt = prev.UpdatedAt.UTC()
	patchJSON, err := json.Marshal([]CoverageHistoryItem{prev})
	if err != nil {
		return nil, err
	}

	updated, err := scanCoverageEntry(tx.QueryRow(
		`UPDATE task_coverage_entries
		 SET history = history || $3::jsonb,
		     outcome = $4,
		     evidence = $5,
		     worker = $6,
		     updated_at = NOW()
		 WHERE task_id = $1 AND id = $2
		 RETURNING `+coverageEntryCols,
		taskID, id, string(patchJSON), outcome, evidence, worker,
	))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// ListCoverageEntries returns all risk-class coverage entries for taskID,
// newest-updated first. Always returns a non-nil slice on success.
func (d *DB) ListCoverageEntries(taskID int64) ([]CoverageEntry, error) {
	rows, err := d.Query(
		`SELECT `+coverageEntryCols+`
		 FROM task_coverage_entries
		 WHERE task_id = $1
		 ORDER BY updated_at DESC, id DESC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CoverageEntry{}
	for rows.Next() {
		e, err := scanCoverageEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// SummarizeCoverageEntries aggregates counts across entries by coverage outcome.
func SummarizeCoverageEntries(entries []CoverageEntry) CoverageLedgerSummary {
	var s CoverageLedgerSummary
	for _, e := range entries {
		s.Total++
		switch e.Outcome {
		case CoverageReported:
			s.Reported++
		case CoverageNoIssue:
			s.NoIssueFound++
		case CoverageRuledOut:
			s.RuledOut++
		case CoverageNotApplicable:
			s.NotApplicable++
		case CoverageNeedsFollowUp:
			s.NeedsFollowUp++
		}
	}
	return s
}
