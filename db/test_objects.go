package db

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// TestObject records a non-secret test artifact or entity (user, tenant, record ID,
// uploaded file, etc.) created or used during a task so workers can coordinate
// authorization and cleanup testing safely.
type TestObject struct {
	ID         int64          `json:"id"`
	TaskID     int64          `json:"task_id"`
	Identifier string         `json:"identifier"`
	Kind       string         `json:"kind"`
	Source     string         `json:"source"`
	Details    map[string]any `json:"details"`
	Worker     string         `json:"worker,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

const testObjectCols = `id, task_id, identifier, kind, source, details, worker, created_at`

var sensitiveTestObjectKeyParts = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"private_key",
	"cookie",
	"authorization",
}

func isSensitiveTestObjectKey(key string) bool {
	normalized := strings.ReplaceAll(strings.ToLower(key), "-", "_")
	for _, part := range sensitiveTestObjectKeyParts {
		if strings.Contains(normalized, part) {
			return true
		}
	}
	return false
}

func sanitizeTestObjectValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return SanitizeTestObjectDetails(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = sanitizeTestObjectValue(item)
		}
		return out
	default:
		return v
	}
}

// SanitizeTestObjectDetails returns a copy of in with any keys whose names
// indicate secrets or credentials removed (recursively across nested maps and
// slices). Always returns a non-nil map.
func SanitizeTestObjectDetails(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isSensitiveTestObjectKey(k) {
			continue
		}
		out[k] = sanitizeTestObjectValue(v)
	}
	return out
}

func scanTestObject(sc interface{ Scan(...any) error }) (*TestObject, error) {
	var o TestObject
	var detailsRaw []byte
	if err := sc.Scan(
		&o.ID, &o.TaskID, &o.Identifier, &o.Kind, &o.Source, &detailsRaw, &o.Worker, &o.CreatedAt,
	); err != nil {
		return nil, err
	}
	o.Details = map[string]any{}
	if len(detailsRaw) > 0 {
		_ = json.Unmarshal(detailsRaw, &o.Details)
		if o.Details == nil {
			o.Details = map[string]any{}
		}
	}
	return &o, nil
}

// RegisterTestObject upserts a test object keyed by (task_id, lower(identifier)).
// Details are sanitized via SanitizeTestObjectDetails before persistence and
// merged with any existing details on conflict.
func (d *DB) RegisterTestObject(taskID int64, identifier, kind, source string, details map[string]any, worker string) (*TestObject, error) {
	if taskID <= 0 {
		return nil, errors.New("task_id must be positive")
	}
	identifier = strings.TrimSpace(utf8Clean(identifier))
	if identifier == "" {
		return nil, errors.New("identifier is required")
	}
	kind = strings.TrimSpace(utf8Clean(kind))
	if kind == "" {
		kind = "object"
	}
	source = strings.TrimSpace(utf8Clean(source))
	if source == "" {
		source = "agent"
	}
	worker = strings.TrimSpace(utf8Clean(worker))

	sanitized := SanitizeTestObjectDetails(details)
	detailsJSON, err := json.Marshal(sanitized)
	if err != nil {
		return nil, err
	}

	return scanTestObject(d.QueryRow(
		`INSERT INTO task_test_objects (task_id, identifier, kind, source, details, worker)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6)
		 ON CONFLICT (task_id, lower(identifier)) DO UPDATE
		 SET kind = EXCLUDED.kind,
		     source = EXCLUDED.source,
		     details = task_test_objects.details || EXCLUDED.details,
		     worker = CASE WHEN EXCLUDED.worker <> '' THEN EXCLUDED.worker ELSE task_test_objects.worker END
		 RETURNING `+testObjectCols,
		taskID, identifier, kind, source, string(detailsJSON), worker,
	))
}

// ListTestObjects returns all registered test objects for taskID in creation order.
// Always returns a non-nil slice on success.
func (d *DB) ListTestObjects(taskID int64) ([]TestObject, error) {
	rows, err := d.Query(
		`SELECT `+testObjectCols+`
		 FROM task_test_objects
		 WHERE task_id = $1
		 ORDER BY created_at ASC, id ASC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TestObject{}
	for rows.Next() {
		o, err := scanTestObject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}
