package db

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	defaultAdminAuditLimit = 50
	maxAdminAuditLimit     = 200
)

// AdminAuditLog represents one immutable row in admin_audit_logs.
type AdminAuditLog struct {
	ID        int64          `json:"id"`
	Actor     string         `json:"actor"`
	Action    string         `json:"action"`
	Target    string         `json:"target"`
	Detail    map[string]any `json:"detail"`
	IP        string         `json:"ip"`
	CreatedAt time.Time      `json:"created_at"`
}

// AdminAuditFilter filters and paginates queries against admin_audit_logs.
type AdminAuditFilter struct {
	Actor  string
	Target string
	Action string
	Query  string
	Limit  int
	Offset int
}

func normalizeAdminAuditFilter(f AdminAuditFilter) AdminAuditFilter {
	f.Actor = strings.TrimSpace(f.Actor)
	f.Target = strings.TrimSpace(f.Target)
	f.Action = strings.TrimSpace(f.Action)
	f.Query = strings.TrimSpace(f.Query)
	if f.Limit <= 0 {
		f.Limit = defaultAdminAuditLimit
	} else if f.Limit > maxAdminAuditLimit {
		f.Limit = maxAdminAuditLimit
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	return f
}

// RecordAdminAudit appends an immutable administrative audit entry.
func (d *DB) RecordAdminAudit(actor, action, target string, detail map[string]any, ip string) error {
	detailJSON := []byte("{}")
	if detail != nil {
		b, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("marshal admin audit detail: %w", err)
		}
		detailJSON = jsonbClean(b)
	}
	_, err := d.Exec(
		`INSERT INTO admin_audit_logs (actor, action, target, detail, ip) VALUES ($1, $2, $3, $4::jsonb, $5)`,
		actor, action, target, string(detailJSON), ip,
	)
	return err
}

// ListAdminAudit returns matching audit log entries ordered by id DESC along
// with the total count of rows matching the filter.
func (d *DB) ListAdminAudit(f AdminAuditFilter) ([]AdminAuditLog, int, error) {
	f = normalizeAdminAuditFilter(f)

	var conds []string
	var args []any
	addEq := func(col, val string) {
		if val == "" {
			return
		}
		args = append(args, val)
		conds = append(conds, fmt.Sprintf("%s=$%d", col, len(args)))
	}
	addEq("actor", f.Actor)
	addEq("target", f.Target)
	addEq("action", f.Action)
	if f.Query != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		args = append(args, "%"+escaped+"%")
		p := fmt.Sprintf("$%d", len(args))
		conds = append(conds, fmt.Sprintf(
			`(actor ILIKE %s ESCAPE '\' OR target ILIKE %s ESCAPE '\' OR action ILIKE %s ESCAPE '\' OR detail::text ILIKE %s ESCAPE '\')`,
			p, p, p, p,
		))
	}

	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := d.QueryRow(`SELECT COUNT(*) FROM admin_audit_logs`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	pageArgs := make([]any, 0, len(args)+2)
	pageArgs = append(pageArgs, args...)
	pageArgs = append(pageArgs, f.Limit, f.Offset)
	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2

	rows, err := d.Query(
		fmt.Sprintf(
			`SELECT id, actor, action, target, detail, ip, created_at FROM admin_audit_logs%s ORDER BY id DESC LIMIT $%d OFFSET $%d`,
			where, limitIdx, offsetIdx,
		),
		pageArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := []AdminAuditLog{}
	for rows.Next() {
		var item AdminAuditLog
		var rawDetail []byte
		if err := rows.Scan(
			&item.ID,
			&item.Actor,
			&item.Action,
			&item.Target,
			&rawDetail,
			&item.IP,
			&item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		item.Detail = map[string]any{}
		if len(rawDetail) > 0 {
			_ = json.Unmarshal(rawDetail, &item.Detail)
			if item.Detail == nil {
				item.Detail = map[string]any{}
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
