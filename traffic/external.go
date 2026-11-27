package traffic

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/feelmypain/sentry/db"
)

// ExternalExchange is one captured request/response pair handed in from
// outside the MITM proxy (for example, an external ingestion endpoint).
// Header maps accept any casing; bodies are raw text.
type ExternalExchange struct {
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Status          int               `json:"status"`
	RequestHeaders  map[string]string `json:"requestHeaders"`
	RequestBody     string            `json:"requestBody"`
	ResponseHeaders map[string]string `json:"responseHeaders"`
	ResponseBody    string            `json:"responseBody"`
}

// RecordExternal stores an externally captured exchange through the same
// spill/blob/index path as proxy traffic, so ingested entries are
// indistinguishable from proxy-captured ones on the Traffic page and in
// full-text search.
func (t *Traffic) RecordExternal(e ExternalExchange) error {
	if t == nil || t.db == nil || t.stopping() {
		return errors.New("traffic store is not available")
	}
	u, err := url.Parse(strings.TrimSpace(e.URL))
	if err != nil || u.Host == "" || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("invalid url %q", redactURLUserinfo(e.URL))
	}
	u.User = nil

	method := strings.ToUpper(strings.TrimSpace(e.Method))
	if method == "" {
		return fmt.Errorf("empty method for %q", u.String())
	}
	if !validHTTPToken(method) {
		return fmt.Errorf("invalid method %q", e.Method)
	}
	if err := validateExternalHeaders(e.RequestHeaders); err != nil {
		return err
	}
	if err := validateExternalHeaders(e.ResponseHeaders); err != nil {
		return err
	}
	if e.Status < 0 || e.Status > 999 {
		return fmt.Errorf("invalid status %d", e.Status)
	}
	status := e.Status
	if status == 0 {
		status = 200
	}

	host := u.Hostname()
	canonicalURL := u.String()
	reqHead := fmt.Sprintf("%s %s %s\n%s", method, u.RequestURI(), "HTTP/1.1", headerLines(toHeaderMap(e.RequestHeaders)))
	respHead := fmt.Sprintf("HTTP %d\n%s", status, headerLines(toHeaderMap(e.ResponseHeaders)))
	reqCT := findFlatHeader(e.RequestHeaders, "Content-Type")
	respCT := findFlatHeader(e.ResponseHeaders, "Content-Type")

	// Bodies are spilled outside wmu and guarded by inflightBlobs so disk I/O
	// never blocks SQLite writers and concurrent GC cannot unlink them.
	reqB := t.spill([]byte(e.RequestBody), reqCT)
	defer t.releaseInflightBlob(reqB.hash)
	respB := t.spill([]byte(e.ResponseBody), respCT)
	defer t.releaseInflightBlob(respB.hash)

	t.wmu.Lock()
	defer t.wmu.Unlock()
	if t.stopping() {
		return errors.New("traffic store is closed")
	}

	n := t.seq.Add(1)
	now := time.Now()
	id := fmt.Sprintf("%d-%04d", now.Unix(), n%10000)

	if err := t.insertExchangeLocked(id, now.Unix(), host, method, db.TemplatePath(u.EscapedPath()), canonicalURL, status, respCT, len(e.RequestBody), len(e.ResponseBody), reqHead, reqB, respHead, respB); err != nil {
		log.Printf("[traffic] failed to ingest %s: %v", canonicalURL, err)
		return err
	}
	return nil
}

// insertExchangeLocked writes the index row, body row, blob references and FTS
// entry inside one transaction. Callers MUST hold t.wmu.
func (t *Traffic) insertExchangeLocked(id string, ts int64, host, method, urlTemplate, rawURL string, status int, contentType string, reqLen, respLen int, reqHead string, reqB storedBody, respHead string, respB storedBody) error {
	tx, err := t.db.Begin()
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	// path stays empty for db-resident exchanges; a non-empty path marks a legacy
	// row whose bodies still live in the old on-disk tree (see Get).
	res, err := tx.Exec(`INSERT OR REPLACE INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`,
		id, ts, host, method, urlTemplate, rawURL, status, contentType, reqLen, respLen)
	if err != nil {
		return fmt.Errorf("writing index: %w", err)
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("fetching rowid: %w", err)
	}

	if _, err := tx.Exec(`INSERT OR REPLACE INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`,
		id, reqHead, reqB.inline, nullIfEmpty(reqB.hash), respHead, respB.inline, nullIfEmpty(respB.hash)); err != nil {
		return fmt.Errorf("writing body: %w", err)
	}

	for _, h := range []string{reqB.hash, respB.hash} {
		if h == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`, h, id); err != nil {
			return fmt.Errorf("registering blob reference: %w", err)
		}
	}

	if t.fts {
		// The index is fed from memory, so a body that spilled to _blobs is still
		// fully searchable even though only its preview is stored inline.
		idx := strings.Join([]string{rawURL, reqHead, reqB.index, respHead, respB.index}, "\n")
		if _, err := tx.Exec(`INSERT INTO ex_fts(rowid,content) VALUES(?,?)`, rowid, idx); err != nil {
			return fmt.Errorf("writing full-text index: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}
	return nil
}

// validHTTPToken reports whether s is a non-empty RFC 9110 HTTP token
// (used for HTTP methods and header field names).
func validHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func validateExternalHeaders(h map[string]string) error {
	for k, v := range h {
		if !validHTTPToken(k) {
			return fmt.Errorf("invalid header name %q", k)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("header %s contains a line break or NUL byte", k)
		}
	}
	return nil
}

func findFlatHeader(h map[string]string, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func toHeaderMap(flat map[string]string) map[string][]string {
	m := make(map[string][]string, len(flat))
	for k, v := range flat {
		m[k] = []string{v}
	}
	return m
}
