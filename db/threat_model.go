package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ThreatModelAmendment is an append-only discovery note recorded against a
// target's shared threat model.
type ThreatModelAmendment struct {
	Author    string    `json:"author,omitempty"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

// ThreatModel is a per-target shared threat model document for a task.
type ThreatModel struct {
	ID         int64                  `json:"id"`
	TaskID     int64                  `json:"task_id"`
	TargetKey  string                 `json:"target_key"`
	ContentMD  string                 `json:"content_md"`
	Amendments []ThreatModelAmendment `json:"amendments"`
	UpdatedBy  string                 `json:"updated_by,omitempty"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
}

const threatModelCols = `id, task_id, target_key, content_md, amendments, updated_by, created_at, updated_at`

// NormalizeThreatTargetKey normalizes a host, URL, or repository key by
// trimming whitespace, lowercasing, trimming trailing slashes, and defaulting
// empty inputs to "default".
func NormalizeThreatTargetKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "default"
	}
	return s
}

func scanThreatModel(sc interface{ Scan(...any) error }) (*ThreatModel, error) {
	var m ThreatModel
	var amendRaw []byte
	if err := sc.Scan(
		&m.ID, &m.TaskID, &m.TargetKey, &m.ContentMD, &amendRaw,
		&m.UpdatedBy, &m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		return nil, err
	}
	m.Amendments = []ThreatModelAmendment{}
	if len(amendRaw) > 0 {
		_ = json.Unmarshal(amendRaw, &m.Amendments)
		if m.Amendments == nil {
			m.Amendments = []ThreatModelAmendment{}
		}
	}
	return &m, nil
}

// GetThreatModel fetches the threat model for (taskID, targetKey), or (nil, nil)
// when none exists yet.
func (d *DB) GetThreatModel(taskID int64, targetKey string) (*ThreatModel, error) {
	key := NormalizeThreatTargetKey(targetKey)
	m, err := scanThreatModel(d.QueryRow(
		`SELECT `+threatModelCols+`
		 FROM task_threat_models
		 WHERE task_id = $1 AND lower(target_key) = lower($2)`,
		taskID, key,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// ListThreatModels returns all threat models for taskID, newest-updated first.
// Always returns a non-nil slice on success.
func (d *DB) ListThreatModels(taskID int64) ([]ThreatModel, error) {
	rows, err := d.Query(
		`SELECT `+threatModelCols+`
		 FROM task_threat_models
		 WHERE task_id = $1
		 ORDER BY updated_at DESC, id DESC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ThreatModel{}
	for rows.Next() {
		m, err := scanThreatModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// SaveThreatModel upserts the baseline Markdown content for (taskID, targetKey).
// Existing amendments are preserved unless clearAmendments is true (for example,
// when the planner incorporates prior amendments into a refreshed baseline).
func (d *DB) SaveThreatModel(taskID int64, targetKey, contentMD, actor string, clearAmendments bool) (*ThreatModel, error) {
	if taskID <= 0 {
		return nil, errors.New("task_id must be positive")
	}
	key := NormalizeThreatTargetKey(targetKey)
	contentMD = utf8Clean(contentMD)
	actor = strings.TrimSpace(utf8Clean(actor))

	amendExpr := `task_threat_models.amendments`
	if clearAmendments {
		amendExpr = `'[]'::jsonb`
	}
	return scanThreatModel(d.QueryRow(
		`INSERT INTO task_threat_models (task_id, target_key, content_md, updated_by)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (task_id, lower(target_key)) DO UPDATE
		 SET content_md = EXCLUDED.content_md,
		     amendments = `+amendExpr+`,
		     updated_by = EXCLUDED.updated_by,
		     updated_at = NOW()
		 RETURNING `+threatModelCols,
		taskID, key, contentMD, actor,
	))
}

// AmendThreatModel atomically appends a discovery note to the target's threat
// model amendments JSONB array, creating a stub row if no baseline exists yet so
// concurrent workers never clobber one another's discoveries.
func (d *DB) AmendThreatModel(taskID int64, targetKey, note, actor string) (*ThreatModel, error) {
	if taskID <= 0 {
		return nil, errors.New("task_id must be positive")
	}
	note = strings.TrimSpace(utf8Clean(note))
	if note == "" {
		return nil, errors.New("amendment note is required")
	}
	key := NormalizeThreatTargetKey(targetKey)
	actor = strings.TrimSpace(utf8Clean(actor))

	patchJSON, err := json.Marshal([]ThreatModelAmendment{{
		Author:    actor,
		Note:      note,
		CreatedAt: time.Now().UTC(),
	}})
	if err != nil {
		return nil, err
	}

	return scanThreatModel(d.QueryRow(
		`INSERT INTO task_threat_models (task_id, target_key, content_md, amendments, updated_by)
		 VALUES ($1, $2, '', $3::jsonb, $4)
		 ON CONFLICT (task_id, lower(target_key)) DO UPDATE
		 SET amendments = task_threat_models.amendments || EXCLUDED.amendments,
		     updated_by = CASE WHEN EXCLUDED.updated_by <> '' THEN EXCLUDED.updated_by ELSE task_threat_models.updated_by END,
		     updated_at = NOW()
		 RETURNING `+threatModelCols,
		taskID, key, string(patchJSON), actor,
	))
}
