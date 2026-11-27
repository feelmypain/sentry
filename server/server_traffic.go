package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/feelmypain/sentry/traffic"
)

func parseTrafficPageQuery(q url.Values) traffic.PageQuery {
	return traffic.PageQuery{
		Host:    q.Get("host"),
		Method:  q.Get("method"),
		Query:   q.Get("q"),
		Body:    q.Get("body"),
		Path:    q.Get("path"),
		Status:  q.Get("status"),
		RespMin: int64(atoiDefault(q.Get("resp_min"), -1)),
		RespMax: int64(atoiDefault(q.Get("resp_max"), -1)),
		Sort:    q.Get("sort"),
		Order:   q.Get("order"),
	}
}

func (s *Server) getTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"enabled": false, "exchanges": []any{}})
		return
	}
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 0)
	size := atoiDefault(q.Get("size"), 100)
	ex, matched, _ := tr.Page(traffic.PageQuery{
		Host:    q.Get("host"),
		Method:  q.Get("method"),
		Query:   q.Get("q"),
		Body:    q.Get("body"),
		Path:    q.Get("path"),
		Status:  q.Get("status"),
		RespMin: int64(atoiDefault(q.Get("resp_min"), -1)),
		RespMax: int64(atoiDefault(q.Get("resp_max"), -1)),
		Sort:    q.Get("sort"),
		Order:   q.Get("order"),
	}, page, size)
	count, _ := tr.Count() // global total, for the stat card
	writeJSON(w, 200, map[string]any{
		"enabled":   s.m.TrafficEnabled(), // reflect the capture toggle
		"proxy":     s.m.ProxyAddr(),
		"count":     count,   // total recorded (unfiltered)
		"total":     matched, // rows matching the current filter (for pagination)
		"page":      page,
		"size":      size,
		"exchanges": trafficDTOs(ex),
	})
}

// getTrafficHosts returns distinct recorded hosts with counts, for the page's
// target picker (pick a host → filter the list, then delete it).
func (s *Server) getTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"hosts": []any{}})
		return
	}
	hosts, err := tr.Hosts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"hosts": hosts})
}

// deleteTraffic removes recorded traffic for every host containing the query's
// host substring (the page's host filter is substring-based, so what you
// filtered is what gets deleted): index rows + each host's file tree, then
// garbage-collects blobs no remaining exchange references. Empty host → 400.
// Returns the number of exchanges deleted.
func (s *Server) deleteTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	if host == "" {
		writeErr(w, 400, "missing host")
		return
	}
	n, err := tr.DeleteHost(host)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteTrafficHosts removes traffic for a set of EXACT hosts (JSON body
// {"hosts": [...]}) — the batch path for the page's multi-select delete. Exact
// match, so picking "api.example.com" never sweeps "api.example.com.cn".
// Returns the number of exchanges deleted.
func (s *Server) deleteTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	var req struct {
		Hosts []string `json:"hosts"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	hosts := make([]string, 0, len(req.Hosts))
	for _, h := range req.Hosts {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		writeErr(w, 400, "missing hosts")
		return
	}
	n, err := tr.DeleteHostsExact(hosts)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteAllTraffic purges every recorded exchange, then compacts the index so
// the space is actually returned to the filesystem — an emptied index is the one
// moment a full rewrite is cheap. Evidence already bound to a finding lives in
// the evidence store and is deliberately left alone. Returns the number of
// exchanges deleted and the bytes of index reclaimed.
func (s *Server) deleteAllTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	n, reclaimed, err := tr.DeleteAll()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n, "reclaimed": reclaimed})
}

// getTrafficExchange returns the full raw request/response of one exchange,
// read on demand from the traffic tree (bodies are not in the paged list).
func (s *Server) getTrafficExchange(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeErr(w, 400, "missing id")
		return
	}
	req, resp, err := tr.Get(id)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"req": req, "resp": resp})
}

// getTrafficBlob streams one oversized body by its sha256. Bodies past the inline
// threshold are not carried by the exchange endpoint — it returns a preview plus
// an "@blob sha256:<hash>" pointer — so this is how the UI fetches them whole.
// Streamed rather than buffered: these are the bodies too large to hold in memory.
func (s *Server) getTrafficBlob(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	hash := strings.TrimSpace(r.URL.Query().Get("hash"))
	if hash == "" {
		writeErr(w, 400, "missing hash")
		return
	}
	f, size, err := tr.Blob(hash)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", hash+".bin"))
	if _, err := io.Copy(w, f); err != nil {
		log.Printf("[traffic] download of blob %s interrupted: %v", hash, err)
	}
}

// importTrafficHAR accepts a raw HAR 1.2 JSON document (capped at decodeMaxBytes,
// 32 MiB) and imports valid entries into the traffic store with deterministic IDs.
func (s *Server) importTrafficHAR(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, http.StatusServiceUnavailable, "traffic store is not available")
		return
	}
	body := r.Body
	if _, already := body.(*limitedBody); !already {
		body = http.MaxBytesReader(w, body, decodeMaxBytes)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "HAR payload exceeds 32 MiB limit")
			return
		}
		writeErr(w, http.StatusBadRequest, "failed to read HAR body: "+err.Error())
		return
	}
	res, err := tr.ImportHAR(raw, traffic.HARImportOptions{})
	if err != nil {
		if errors.Is(err, traffic.ErrInvalidHAR) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// exportTrafficHAR exports recorded traffic matching the query filters as an
// application/json HAR 1.2 archive with truncation headers.
func (s *Server) exportTrafficHAR(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, http.StatusServiceUnavailable, "traffic store is not available")
		return
	}
	pq := parseTrafficPageQuery(r.URL.Query())
	res, err := tr.ExportHARWithOptions(pq, traffic.HARExportOptions{CreatorVersion: BuildVersion})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sentry-traffic.har"`)
	w.Header().Set("X-Sentry-HAR-Count", strconv.Itoa(res.Count))
	w.Header().Set("X-Sentry-HAR-Total-Matched", strconv.Itoa(res.TotalMatched))
	w.Header().Set("X-Sentry-HAR-Truncated", strconv.FormatBool(res.Truncated))
	if res.Truncated && res.TruncatedReason != "" {
		w.Header().Set("X-Sentry-HAR-Truncated-Reason", res.TruncatedReason)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Data)
}

// replayTraffic sends an operator-edited HTTP request, routing through the
// recording proxy when capture is enabled (unless record=false). Accepts headers
// as either Record<string, string> or Record<string, string[]>, and body_base64
// as either a base64 payload string or a boolean flag paired with body.
func (s *Server) replayTraffic(w http.ResponseWriter, r *http.Request) {
	var raw struct {
		ExchangeID      string                     `json:"exchange_id,omitempty"`
		Method          string                     `json:"method"`
		URL             string                     `json:"url"`
		Headers         map[string]json.RawMessage `json:"headers,omitempty"`
		Body            string                     `json:"body,omitempty"`
		BodyBase64      json.RawMessage            `json:"body_base64,omitempty"`
		FollowRedirects bool                       `json:"follow_redirects,omitempty"`
		TimeoutSeconds  int                        `json:"timeout_seconds,omitempty"`
		Record          *bool                      `json:"record,omitempty"`
	}
	if err := decode(r, &raw); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid replay request: "+err.Error())
		return
	}
	headers := make(map[string][]string, len(raw.Headers))
	for k, v := range raw.Headers {
		var single string
		if err := json.Unmarshal(v, &single); err == nil {
			headers[k] = []string{single}
			continue
		}
		var multi []string
		if err := json.Unmarshal(v, &multi); err == nil {
			headers[k] = multi
			continue
		}
		writeErr(w, http.StatusBadRequest, "invalid header value for "+k)
		return
	}
	req := traffic.ReplayRequest{
		ExchangeID:      raw.ExchangeID,
		Method:          raw.Method,
		URL:             raw.URL,
		Headers:         headers,
		Body:            raw.Body,
		FollowRedirects: raw.FollowRedirects,
		TimeoutSeconds:  raw.TimeoutSeconds,
	}
	if len(raw.BodyBase64) > 0 && string(raw.BodyBase64) != "null" {
		var bFlag bool
		if err := json.Unmarshal(raw.BodyBase64, &bFlag); err == nil {
			req.BodyBase64 = bFlag
		} else {
			var bStr string
			if err := json.Unmarshal(raw.BodyBase64, &bStr); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid body_base64 field")
				return
			}
			if bStr != "" {
				req.Body = bStr
				req.BodyBase64 = true
			}
		}
	}
	proxyAddr := ""
	wantRecord := raw.Record == nil || *raw.Record
	if wantRecord && s.m != nil {
		proxyAddr = s.m.ProxyAddr()
	}
	resp, err := traffic.Replay(r.Context(), req, proxyAddr)
	if err != nil {
		switch {
		case errors.Is(err, traffic.ErrReplayTooLarge):
			writeErr(w, http.StatusRequestEntityTooLarge, err.Error())
		case errors.Is(err, traffic.ErrReplayInvalid):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			writeErr(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	out := map[string]any{
		"status_code": resp.StatusCode,
		"status":      resp.Status,
		"headers":     resp.Headers,
		"body":        resp.Body,
		"truncated":   resp.Truncated,
		"duration_ms": resp.DurationMs,
		"final_url":   resp.FinalURL,
	}
	if resp.BodyBase64 {
		out["body"] = ""
		out["body_base64"] = resp.Body
	}
	if resp.ExchangeID != "" {
		out["exchange_id"] = resp.ExchangeID
	}
	writeJSON(w, http.StatusOK, out)
}
