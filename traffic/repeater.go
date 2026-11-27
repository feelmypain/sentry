package traffic

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRepeatTimeoutSec = 20
	maxRepeatTimeoutSec     = 60
	maxRepeatBodyPreview    = 16 * 1024
	maxRepeatBodyDrain      = 32 * 1024 * 1024
	maxRepeatReqBodyBytes   = 32 * 1024 * 1024

	crossHostCredWarningCode = "captured_credentials_sent_to_another_host"
)

// RepeatRequestOpts controls how a captured HTTP exchange is mutated and replayed.
type RepeatRequestOpts struct {
	ID              string            `json:"id"`
	URL             string            `json:"url,omitempty"`
	Method          string            `json:"method,omitempty"`
	Params          map[string]string `json:"params,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Cookies         map[string]string `json:"cookies,omitempty"`
	Body            *string           `json:"body,omitempty"`
	FollowRedirects bool              `json:"follow_redirects,omitempty"`
	TimeoutSec      int               `json:"timeout_sec,omitempty"`
}

// RepeatResult is the structured outcome of replaying one captured exchange.
type RepeatResult struct {
	TrafficID      string            `json:"traffic_id,omitempty"`
	Status         int               `json:"status"`
	StatusText     string            `json:"status_text"`
	ElapsedMS      int64             `json:"elapsed_ms"`
	URL            string            `json:"url"`
	Method         string            `json:"method"`
	Headers        map[string]string `json:"headers"`
	BodyPreview    string            `json:"body_preview"`
	BodyTotalBytes int               `json:"body_total_bytes"`
	Truncated      bool              `json:"truncated"`
	Warnings       []string          `json:"warnings,omitempty"`
}

type capturedRequest struct {
	URL     string
	Method  string
	Host    string
	Headers http.Header
	Body    []byte
}

// RepeatRequest loads a captured exchange by ID, applies any requested URL,
// method, query parameter, header, cookie, or body overrides, and executes the
// resulting HTTP request. When the recording proxy is running, the request is
// routed through it so the replayed exchange is captured with its own traffic ID.
func (t *Traffic) RepeatRequest(ctx context.Context, opts RepeatRequestOpts) (*RepeatResult, error) {
	if t == nil || t.db == nil {
		return nil, errors.New("traffic store is not initialized")
	}
	id := strings.TrimSpace(opts.ID)
	if id == "" {
		return nil, errors.New("id is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	orig, err := t.loadCapturedRequest(id)
	if err != nil {
		return nil, err
	}

	origURL, err := parseHTTPURL(orig.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid captured url %q: %w", orig.URL, err)
	}

	targetURL := origURL
	if rawOverride := strings.TrimSpace(opts.URL); rawOverride != "" {
		parsed, parseErr := parseHTTPURL(rawOverride)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid url override %q: %w", rawOverride, parseErr)
		}
		targetURL = parsed
	} else {
		// Copy so mutating query params never aliases origURL.
		uCopy := *origURL
		targetURL = &uCopy
	}

	if len(opts.Params) > 0 {
		q := targetURL.Query()
		for k, v := range opts.Params {
			q.Set(k, v)
		}
		targetURL.RawQuery = q.Encode()
	}

	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(orig.Method))
	}
	if method == "" {
		method = http.MethodGet
	}

	// Clone original headers, stripping hop-by-hop and framing headers that
	// net/http manages or that must not be forwarded verbatim.
	headers := orig.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	stripHopByHopHeaders(headers)

	hadOrigAuth := hasHeaderValue(headers, "Authorization")
	hadOrigCookie := hasHeaderValue(headers, "Cookie")

	// Track which headers the caller explicitly touched so cross-host credential
	// protection distinguishes inherited credentials from intentional overrides.
	explicitHeaders := make(map[string]bool, len(opts.Headers))
	var explicitHost *string
	for k, v := range opts.Headers {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		ck := textproto.CanonicalMIMEHeaderKey(k)
		explicitHeaders[ck] = true
		if ck == "Host" {
			hv := strings.TrimSpace(v)
			explicitHost = &hv
			headers.Del("Host")
			continue
		}
		if v == "" {
			headers.Del(ck)
		} else {
			headers.Set(ck, v)
		}
	}

	// Let net/http handle Accept-Encoding / transparent gzip decompression
	// unless the caller explicitly asked for a specific Accept-Encoding header.
	if !explicitHeaders["Accept-Encoding"] {
		headers.Del("Accept-Encoding")
	}

	var warnings []string
	var warnMu sync.Mutex
	addWarning := func(w string) {
		warnMu.Lock()
		warnings = append(warnings, w)
		warnMu.Unlock()
	}

	crossHost := normalizeAuthority(origURL) != normalizeAuthority(targetURL)
	if crossHost {
		var stripped []string
		if hadOrigAuth && !explicitHeaders["Authorization"] {
			headers.Del("Authorization")
			stripped = append(stripped, "Authorization")
		}
		// Even when opts.Cookies is supplied, strip inherited Cookie values first
		// so previously captured session cookies never leak alongside new cookies.
		if hadOrigCookie && !explicitHeaders["Cookie"] {
			headers.Del("Cookie")
			stripped = append(stripped, "Cookie")
		}
		if len(stripped) > 0 {
			addWarning(fmt.Sprintf("%s: stripped inherited %s header(s) when replaying from %s to %s; pass them explicitly in headers/cookies to send them",
				crossHostCredWarningCode, strings.Join(stripped, ", "), normalizeAuthority(origURL), normalizeAuthority(targetURL)))
		}
	}

	if len(opts.Cookies) > 0 {
		applyCookiePatches(headers, opts.Cookies)
	}

	// Never carry stale framing headers; net/http sets Content-Length from body.
	headers.Del("Content-Length")
	headers.Del("Transfer-Encoding")
	headers.Del("Host")

	bodyBytes := orig.Body
	if opts.Body != nil {
		bodyBytes = []byte(*opts.Body)
	}

	timeoutSec := opts.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultRepeatTimeoutSec
	}
	if timeoutSec > maxRepeatTimeoutSec {
		timeoutSec = maxRepeatTimeoutSec
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, targetURL.String(), bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header = headers
	if len(bodyBytes) > 0 {
		req.ContentLength = int64(len(bodyBytes))
	} else {
		req.ContentLength = 0
	}
	if explicitHost != nil && *explicitHost != "" {
		req.Host = *explicitHost
	}

	proxyURL, proxied := t.repeaterProxyURL()
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // pentest repeater talks to MITM CA and self-signed targets
	}
	if proxied {
		transport.Proxy = http.ProxyURL(proxyURL)
	} else if up := t.upstream.Load(); up != nil {
		transport.Proxy = http.ProxyURL(up)
	}
	defer transport.CloseIdleConnections()

	initialAuth := normalizeAuthority(targetURL)
	client := &http.Client{
		Transport: transport,
		Timeout:   time.Duration(timeoutSec) * time.Second,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if !opts.FollowRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if normalizeAuthority(nextReq.URL) != initialAuth {
				var stripped []string
				if hasHeaderValue(nextReq.Header, "Authorization") {
					nextReq.Header.Del("Authorization")
					stripped = append(stripped, "Authorization")
				}
				if hasHeaderValue(nextReq.Header, "Cookie") {
					nextReq.Header.Del("Cookie")
					stripped = append(stripped, "Cookie")
				}
				if len(stripped) > 0 {
					addWarning(fmt.Sprintf("%s: stripped %s header(s) on redirect from %s to %s",
						crossHostCredWarningCode, strings.Join(stripped, ", "), initialAuth, normalizeAuthority(nextReq.URL)))
				}
			}
			return nil
		},
	}

	var beforeRowID int64
	if proxied {
		_ = t.db.QueryRow(`SELECT COALESCE(MAX(rowid), 0) FROM exchanges`).Scan(&beforeRowID)
	}

	start := time.Now()
	resp, err := client.Do(req)
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("execute replay request: %w", err)
	}
	defer resp.Body.Close()

	previewBuf, totalBytes, readErr := readBoundedPreview(resp.Body, maxRepeatBodyPreview, maxRepeatBodyDrain)
	if readErr != nil {
		return nil, fmt.Errorf("read response body: %w", readErr)
	}

	ct := resp.Header.Get("Content-Type")
	var bodyPreview string
	var truncated bool
	if isBinaryBody(ct, previewBuf) {
		head := binaryTag(ct, previewBuf)
		if totalBytes != len(previewBuf) {
			head = fmt.Sprintf("[binary %s, %d bytes, magic=%s]", defaultContentType(ct), totalBytes, hex.EncodeToString(clipBytes(previewBuf, 4)))
		}
		bodyPreview = head + "\nhex: " + hex.EncodeToString(clipBytes(previewBuf, 256))
		truncated = totalBytes > 256
	} else {
		bodyPreview = truncateUTF8(previewBuf, maxRepeatBodyPreview)
		truncated = totalBytes > len(bodyPreview)
	}

	finalURL := targetURL.String()
	finalMethod := method
	finalHost := targetURL.Hostname()
	if resp.Request != nil {
		if resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
			finalHost = resp.Request.URL.Hostname()
		}
		if resp.Request.Method != "" {
			finalMethod = resp.Request.Method
		}
	}

	trafficID := ""
	if proxied {
		trafficID = t.findRecordedExchangeID(beforeRowID, finalHost, finalMethod, finalURL)
	}

	statusText := strings.TrimSpace(strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode)))
	if statusText == "" {
		statusText = http.StatusText(resp.StatusCode)
	}

	return &RepeatResult{
		TrafficID:      trafficID,
		Status:         resp.StatusCode,
		StatusText:     statusText,
		ElapsedMS:      elapsedMS,
		URL:            finalURL,
		Method:         finalMethod,
		Headers:        compactHeaders(resp.Header),
		BodyPreview:    bodyPreview,
		BodyTotalBytes: totalBytes,
		Truncated:      truncated,
		Warnings:       warnings,
	}, nil
}

func (t *Traffic) loadCapturedRequest(id string) (*capturedRequest, error) {
	var rawURL, method, host, relPath string
	err := t.db.QueryRow(`SELECT url, method, host, path FROM exchanges WHERE id=?`, id).
		Scan(&rawURL, &method, &host, &relPath)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("exchange %s not found", id)
		}
		return nil, err
	}

	var reqHead string
	var reqBody []byte
	var reqBlob sql.NullString
	bodyErr := t.db.QueryRow(`SELECT req_head, req_body, req_blob FROM exchange_bodies WHERE id=?`, id).
		Scan(&reqHead, &reqBody, &reqBlob)
	if bodyErr == nil {
		if reqBlob.Valid && reqBlob.String != "" {
			fullBody, err := t.readFullBlob(reqBlob.String, maxRepeatReqBodyBytes)
			if err != nil {
				return nil, fmt.Errorf("read request blob %s: %w", reqBlob.String, err)
			}
			reqBody = fullBody
		}
		reqMethod, reqTarget, headers := parseRawRequestHead(reqHead)
		if method == "" {
			method = reqMethod
		}
		if rawURL == "" {
			rawURL = reconstructURL(host, headers.Get("Host"), reqTarget)
		}
		return &capturedRequest{
			URL:     rawURL,
			Method:  method,
			Host:    host,
			Headers: headers,
			Body:    reqBody,
		}, nil
	}
	if !errors.Is(bodyErr, sql.ErrNoRows) {
		return nil, bodyErr
	}

	// Legacy on-disk exchange fallback.
	if strings.TrimSpace(relPath) == "" {
		return nil, fmt.Errorf("exchange %s has no request body record", id)
	}
	rawBytes, err := os.ReadFile(filepath.Join(t.dir, relPath, "request.http"))
	if err != nil {
		return nil, fmt.Errorf("read legacy request for %s: %w", id, err)
	}
	headStr, bodyBytes := splitRawHTTP(rawBytes)
	if m := legacyBlobRefRe.FindSubmatch(bodyBytes); len(m) == 2 {
		if fullBody, blobErr := t.readFullBlob(string(m[1]), maxRepeatReqBodyBytes); blobErr == nil {
			bodyBytes = fullBody
		}
	}
	reqMethod, reqTarget, headers := parseRawRequestHead(headStr)
	if method == "" {
		method = reqMethod
	}
	if rawURL == "" {
		rawURL = reconstructURL(host, headers.Get("Host"), reqTarget)
	}
	return &capturedRequest{
		URL:     rawURL,
		Method:  method,
		Host:    host,
		Headers: headers,
		Body:    bodyBytes,
	}, nil
}

func (t *Traffic) readFullBlob(hash string, maxBytes int64) ([]byte, error) {
	f, size, err := t.Blob(hash)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if maxBytes > 0 && size > maxBytes {
		return nil, fmt.Errorf("request body blob exceeds limit (%d > %d bytes)", size, maxBytes)
	}
	return io.ReadAll(f)
}

func (t *Traffic) repeaterProxyURL() (*url.URL, bool) {
	if !t.proxyRunning.Load() || strings.TrimSpace(t.addr) == "" {
		return nil, false
	}
	raw := t.ProxyAddr()
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, false
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || port == "" || port == "0" {
		return nil, false
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	}
	return u, true
}

func (t *Traffic) findRecordedExchangeID(afterRowID int64, host, method, rawURL string) string {
	hostLower := strings.ToLower(strings.TrimSpace(host))
	var id string
	err := t.db.QueryRow(`SELECT id FROM exchanges WHERE rowid > ? AND LOWER(host)=? AND method=? AND url=? ORDER BY rowid DESC LIMIT 1`,
		afterRowID, hostLower, method, rawURL).Scan(&id)
	if err == nil && id != "" {
		return id
	}
	// Fallback in case the proxy normalized query or path encoding slightly differently.
	_ = t.db.QueryRow(`SELECT id FROM exchanges WHERE rowid > ? AND LOWER(host)=? AND method=? ORDER BY rowid DESC LIMIT 1`,
		afterRowID, hostLower, method).Scan(&id)
	return id
}

func splitRawHTTP(raw []byte) (head string, body []byte) {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return string(raw[:i]), raw[i+4:]
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return string(raw[:i]), raw[i+2:]
	}
	return string(raw), nil
}

func parseRawRequestHead(head string) (method, target string, headers http.Header) {
	headers = make(http.Header)
	head = strings.ReplaceAll(head, "\r\n", "\n")
	lines := strings.Split(head, "\n")
	for i, line := range lines {
		if i == 0 {
			fields := strings.Fields(strings.TrimSpace(line))
			if len(fields) >= 1 {
				method = fields[0]
			}
			if len(fields) >= 2 {
				target = fields[1]
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:colon])
		v := strings.TrimSpace(line[colon+1:])
		if k != "" {
			headers.Add(k, v)
		}
	}
	return method, target, headers
}

func reconstructURL(metaHost, headerHost, reqTarget string) string {
	if strings.HasPrefix(reqTarget, "http://") || strings.HasPrefix(reqTarget, "https://") {
		return reqTarget
	}
	h := strings.TrimSpace(headerHost)
	if h == "" {
		h = strings.TrimSpace(metaHost)
	}
	if h == "" {
		return ""
	}
	if reqTarget == "" {
		reqTarget = "/"
	} else if !strings.HasPrefix(reqTarget, "/") {
		reqTarget = "/" + reqTarget
	}
	return "http://" + h + reqTarget
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q (expected http or https)", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("missing host")
	}
	return u, nil
}

func normalizeAuthority(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func stripHopByHopHeaders(h http.Header) {
	// RFC 9110: strip headers nominated by Connection first.
	for _, connVal := range h.Values("Connection") {
		for _, tok := range strings.Split(connVal, ",") {
			if name := strings.TrimSpace(tok); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range []string{
		"Connection",
		"Keep-Alive",
		"Proxy-Connection",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"TE",
		"Trailer",
		"Trailers",
		"Transfer-Encoding",
		"Upgrade",
		"Content-Length",
		"Host",
	} {
		h.Del(name)
	}
}

func hasHeaderValue(h http.Header, key string) bool {
	for _, v := range h.Values(key) {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

type cookieKV struct {
	name  string
	value string
}

func applyCookiePatches(h http.Header, patches map[string]string) {
	var list []cookieKV
	idx := make(map[string]int)
	for _, hdr := range h.Values("Cookie") {
		for _, part := range strings.Split(hdr, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(part[:eq])
			val := strings.TrimSpace(part[eq+1:])
			if i, ok := idx[name]; ok {
				list[i].value = val
			} else {
				idx[name] = len(list)
				list = append(list, cookieKV{name: name, value: val})
			}
		}
	}

	keys := make([]string, 0, len(patches))
	for k := range patches {
		k = strings.TrimSpace(k)
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := patches[k]
		if i, ok := idx[k]; ok {
			list[i].value = v
		} else {
			idx[k] = len(list)
			list = append(list, cookieKV{name: k, value: v})
		}
	}

	if len(list) == 0 {
		h.Del("Cookie")
		return
	}
	parts := make([]string, len(list))
	for i, kv := range list {
		parts[i] = kv.name + "=" + kv.value
	}
	h.Set("Cookie", strings.Join(parts, "; "))
}

func readBoundedPreview(r io.Reader, previewLimit int, maxDrain int64) (preview []byte, total int, err error) {
	preview, err = io.ReadAll(io.LimitReader(r, int64(previewLimit)))
	if err != nil {
		return nil, 0, err
	}
	total = len(preview)
	if len(preview) == previewLimit {
		extra, drainErr := io.Copy(io.Discard, io.LimitReader(r, maxDrain))
		if drainErr != nil {
			return preview, total, drainErr
		}
		total += int(extra)
	}
	return preview, total, nil
}

func compactHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		if strings.EqualFold(k, "Set-Cookie") {
			out[k] = strings.Join(vals, "\n")
		} else {
			out[k] = strings.Join(vals, ", ")
		}
	}
	return out
}

func defaultContentType(ct string) string {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return "application/octet-stream"
	}
	return ct
}
