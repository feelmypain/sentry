package traffic

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// Tools exposes traffic lookup to work agents so they query already-captured
// traffic instead of re-curling the same resource (token + dedup win).
func (t *Traffic) Tools() []actool.CoreTool {
	allow := func(context.Context, json.RawMessage, permission.Context) permission.Decision {
		return permission.Allowed()
	}
	ro := func(json.RawMessage) bool { return true }

	search := actool.Build(actool.Spec{
		Name:        "traffic_search",
		Description: TrafficSearchDescription,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":          map[string]any{"type": "string", "description": "Filter by host (required; e.g. '107.172.96.177', '107.172.96.177:8082', or 'http://107.172.96.177:8082/path')"},
				"contains":      map[string]any{"type": "string", "description": "URL substring filter (optional, e.g. 'api' / 'login')"},
				"body_contains": map[string]any{"type": "string", "description": "Body full-text search (optional, at least 3 characters), matching the headers and bodies of requests/responses, e.g. 'password' / 'root:x:0' / 'internal test'"},
				"limit":         map[string]any{"type": "integer", "description": "Results per page, default 3, maximum 10"},
				"page":          map[string]any{"type": "integer", "description": "Page number, starting from 0, default 0 (paginated by ts in descending order)"},
			},
			"required": []any{"host"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Host, Contains string
				BodyContains   string `json:"body_contains"`
				Limit          int
				Page           int
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Host) == "" {
				return actool.Errorf("host is a required parameter: specify a bare host, host:port, or a full URL to avoid a full-database scan."), nil
			}
			rows, err := t.query(a.Host, a.Contains, a.BodyContains, a.Page, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(rows) == 0 {
				return actool.Text("No matching traffic."), nil
			}
			// Trim down to the minimal index: keep only the fields needed to locate a record + status code/length, with no response content.
			type liteRow struct {
				ID      string `json:"id"`
				Method  string `json:"method"`
				URL     string `json:"url"`
				Status  int    `json:"status"`
				RespLen int    `json:"resp_len"`
			}
			lite := make([]liteRow, 0, len(rows))
			for _, r := range rows {
				lite = append(lite, liteRow{ID: r.ID, Method: r.Method, URL: r.URL, Status: r.Status, RespLen: r.RespLen})
			}
			b, _ := json.Marshal(lite)
			return actool.Text(string(b)), nil
		},
	})

	get := actool.Build(actool.Spec{
		Name:        "traffic_get",
		Description: "Fetch the raw request/response of one captured exchange by id (truncated if too large). Use it together with traffic_search to avoid repeating curl.",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string", "description": "the id returned by traffic_search"}},
			"required":   []any{"id"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct{ ID string }
			_ = json.Unmarshal(in, &a)
			req, resp, err := t.Get(a.ID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("=== REQUEST ===\n" + clip(req, 2500) + "\n\n=== RESPONSE ===\n" + clip(resp, 4000)), nil
		},
	})

	blob := actool.Build(actool.Spec{
		Name:        "traffic_blob",
		Description: "Read the raw text of an oversized request/response body in segments. The part shown in traffic_get as '…[truncated] @blob sha256:<hash>' lives here; pass that hash to retrieve the full content. Returns at most 8KB per call; use offset to keep reading further (the result reports the total length). Suited to browsing backup files, source-code leaks, large JSON exports, and other responses that exceed the inline threshold.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hash":   map[string]any{"type": "string", "description": "the 64-character hexadecimal value after @blob sha256: in traffic_get"},
				"offset": map[string]any{"type": "integer", "description": "starting byte offset, default 0"},
				"length": map[string]any{"type": "integer", "description": "number of bytes to read this time, default and maximum 8192"},
			},
			"required": []any{"hash"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Hash   string
				Offset int64
				Length int64
			}
			_ = json.Unmarshal(in, &a)
			if a.Length <= 0 || a.Length > maxBlobRead {
				a.Length = maxBlobRead
			}
			data, total, err := t.BlobRange(a.Hash, a.Offset, a.Length)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(data) == 0 {
				return actool.Text(fmt.Sprintf("Offset %d is already past the content length (total %d bytes).", a.Offset, total)), nil
			}
			head := fmt.Sprintf("[offset=%d this=%d total=%d]\n", a.Offset, len(data), total)
			if isBinaryBody("", data) {
				return actool.Text(head + "Binary content, showing the first 512 bytes in hexadecimal:\n" + hex.EncodeToString(clipBytes(data, 512))), nil
			}
			return actool.Text(head + truncateUTF8(data, len(data))), nil
		},
	})

	sitemap := actool.Build(actool.Spec{
		Name:        "traffic_sitemap",
		Description: "Summarize captured HTTP endpoints as a sitemap aggregated by (host, normalized path), including observed HTTP methods, status codes, hit counts, and the latest exchange ID/timestamp for each endpoint. Use this to map a target's discovered attack surface before picking specific exchanges to inspect or replay.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":  map[string]any{"type": "string", "description": "Optional host filter (bare host, host:port, or full URL). Omit to summarize all captured hosts."},
				"limit": map[string]any{"type": "integer", "description": "Maximum number of endpoints to return (default 100, maximum 500)."},
			},
		},
		ReadOnly:    ro,
		Concurrent:  ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Host  string `json:"host"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			entries, err := t.Sitemap(a.Host, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(entries) == 0 {
				return actool.Text("No matching traffic."), nil
			}
			b, _ := json.Marshal(entries)
			return actool.Text(string(b)), nil
		},
	})

	repeat := actool.Build(actool.Spec{
		Name:        "traffic_repeat",
		Description: "Actively replay a previously captured HTTP exchange (by id from traffic_search or traffic_sitemap) with optional mutations to URL, method, query params, headers (empty string removes a header), cookies, or body. Redirects are NOT followed by default (set follow_redirects=true to follow). When replaying to a different host than the original capture, inherited Authorization and Cookie headers are stripped with a warning unless explicitly provided. When the recording proxy is active, the replayed request is routed through it and returns its new traffic_id.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":     map[string]any{"type": "string", "description": "Captured exchange ID to replay (required)."},
				"url":    map[string]any{"type": "string", "description": "Optional override target URL (http/https). Omit to replay the original URL."},
				"method": map[string]any{"type": "string", "description": "Optional override HTTP method (e.g. GET, POST, PUT, DELETE)."},
				"params": map[string]any{
					"type":                 "object",
					"description":          "Optional query parameters to add or overwrite on the target URL.",
					"additionalProperties": map[string]any{"type": "string"},
				},
				"headers": map[string]any{
					"type":                 "object",
					"description":          "Optional HTTP header overrides; set a header value to empty string \"\" to remove it.",
					"additionalProperties": map[string]any{"type": "string"},
				},
				"cookies": map[string]any{
					"type":                 "object",
					"description":          "Optional cookies to add or overwrite in the Cookie header.",
					"additionalProperties": map[string]any{"type": "string"},
				},
				"body":             map[string]any{"type": "string", "description": "Optional replacement request body (omit to keep the original captured body; pass \"\" to clear it)."},
				"follow_redirects": map[string]any{"type": "boolean", "description": "Follow HTTP redirects (default false)."},
				"timeout_sec":      map[string]any{"type": "integer", "description": "Request timeout in seconds (default 20, max 60)."},
			},
			"required": []any{"id"},
		},
		ReadOnly:    func(json.RawMessage) bool { return false },
		Permissions: allow,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var opts RepeatRequestOpts
			if err := json.Unmarshal(in, &opts); err != nil {
				return actool.Errorf(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			res, err := t.RepeatRequest(ctx, opts)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			b, _ := json.Marshal(res)
			return actool.Text(string(b)), nil
		},
	})

	return []actool.CoreTool{search, get, blob, sitemap, repeat}
}

// SeedToolMetas returns the traffic tools built on a ZERO receiver, for seeding the
// tools catalog (metadata only — Name/Description/InputSchema). The handlers close
// over the nil receiver but are never invoked on this instance, so it is safe.
func SeedToolMetas() []actool.CoreTool { return (&Traffic{}).Tools() }

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n... [truncated, %d bytes total; full content in the traffic file tree] ...", len(s))
}
