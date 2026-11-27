package traffic

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// maxReplayBody bounds the request body accepted by Replay.
	maxReplayBody = 8 * 1024 * 1024
	// maxReplayResponse caps the response body read and returned by Replay (2 MiB).
	maxReplayResponse = 2 * 1024 * 1024
	// maxReplayHeaders bounds the total number of request header values.
	maxReplayHeaders = 200

	defaultReplayTimeoutSec = 30
	maxReplayTimeoutSec     = 120
)

// ErrReplayInvalid marks a replay request rejected before anything is sent.
var ErrReplayInvalid = errors.New("invalid replay request")

// ErrReplayTooLarge marks a request body exceeding maxReplayBody.
var ErrReplayTooLarge = errors.New("replay body too large")

// ReplayRequest specifies an edited HTTP request to send via Replay.
type ReplayRequest struct {
	ExchangeID      string              `json:"exchange_id,omitempty"`
	Method          string              `json:"method"`
	URL             string              `json:"url"`
	Headers         map[string][]string `json:"headers,omitempty"`
	Body            string              `json:"body,omitempty"`
	BodyBase64      bool                `json:"body_base64,omitempty"`
	FollowRedirects bool                `json:"follow_redirects,omitempty"`
	TimeoutSeconds  int                 `json:"timeout_seconds,omitempty"`
}

// ReplayResponse holds the structured HTTP response returned by Replay.
type ReplayResponse struct {
	StatusCode int                 `json:"status_code"`
	Status     string              `json:"status"`
	Headers    map[string][]string `json:"headers"`
	Body       string              `json:"body"`
	BodyBase64 bool                `json:"body_base64,omitempty"`
	Truncated  bool                `json:"truncated,omitempty"`
	DurationMs int64               `json:"duration_ms"`
	FinalURL   string              `json:"final_url"`
	ExchangeID string              `json:"exchange_id,omitempty"`
}

// replayDropped are hop-by-hop and auto-framed headers that net/http recomputes
// or that must not be forwarded verbatim.
var replayDropped = map[string]bool{
	"Content-Length":      true,
	"Transfer-Encoding":   true,
	"Connection":          true,
	"Proxy-Connection":    true,
	"Proxy-Authorization": true,
	"Keep-Alive":          true,
	"Te":                  true,
	"Trailer":             true,
	"Expect":              true,
}

func replayInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrReplayInvalid, fmt.Sprintf(format, args...))
}

// Replay validates req and sends it to the target URL, routing through the
// capture proxy when proxyAddr is non-empty or dialing directly otherwise.
// Response body reading is capped at 2 MiB; binary/non-UTF-8 responses are
// base64-encoded with BodyBase64 set to true.
func Replay(ctx context.Context, req ReplayRequest, proxyAddr string) (*ReplayResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	method := strings.TrimSpace(req.Method)
	if method == "" || strings.EqualFold(method, http.MethodConnect) {
		return nil, replayInvalid("method must be set and cannot be CONNECT")
	}
	if !validHTTPToken(method) {
		return nil, replayInvalid("method %q is not a valid HTTP token", method)
	}

	target, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil {
		return nil, replayInvalid("url: %v", err)
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, replayInvalid("url must use http or https scheme")
	}
	if target.Host == "" || target.Hostname() == "" {
		return nil, replayInvalid("url has no host")
	}
	if target.User != nil {
		return nil, replayInvalid("url must not carry user info; send an Authorization header instead")
	}

	var bodyBytes []byte
	if req.BodyBase64 {
		bodyBytes, err = base64.StdEncoding.DecodeString(req.Body)
		if err != nil {
			return nil, replayInvalid("invalid base64 body: %v", err)
		}
	} else if req.Body != "" {
		bodyBytes = []byte(req.Body)
	}
	if len(bodyBytes) > maxReplayBody {
		return nil, fmt.Errorf("%w: body is %d bytes, over the %d-byte limit", ErrReplayTooLarge, len(bodyBytes), maxReplayBody)
	}

	// Validate headers and collect headers nominated as hop-by-hop by Connection.
	connectionNamed := map[string]bool{}
	headerCount := 0
	for rawName, vals := range req.Headers {
		name := strings.TrimSpace(rawName)
		if !validHTTPToken(name) {
			return nil, replayInvalid("invalid header name %q", rawName)
		}
		headerCount += len(vals)
		if headerCount > maxReplayHeaders {
			return nil, replayInvalid("too many headers (over the limit of %d)", maxReplayHeaders)
		}
		for _, v := range vals {
			if strings.ContainsAny(v, "\r\n\x00") {
				return nil, replayInvalid("header %s contains a line break or NUL byte", name)
			}
		}
		if http.CanonicalHeaderKey(name) == "Connection" {
			for _, v := range vals {
				for _, tok := range strings.Split(v, ",") {
					if tok = strings.TrimSpace(tok); tok != "" {
						connectionNamed[http.CanonicalHeaderKey(tok)] = true
					}
				}
			}
		}
	}

	header := http.Header{}
	var explicitHost string
	for rawName, vals := range req.Headers {
		canonical := http.CanonicalHeaderKey(strings.TrimSpace(rawName))
		switch {
		case canonical == "Upgrade":
			return nil, replayInvalid("Upgrade requests cannot be replayed")
		case canonical == "Host":
			for _, v := range vals {
				if hv := strings.TrimSpace(v); hv != "" {
					explicitHost = hv
					break
				}
			}
		case replayDropped[canonical], connectionNamed[canonical]:
			// Recomputed by net/http or hop-by-hop.
		default:
			for _, v := range vals {
				header.Add(canonical, v)
			}
		}
	}
	if _, ok := header["User-Agent"]; !ok {
		// Suppress net/http's default User-Agent when the caller omitted one.
		header["User-Agent"] = []string{""}
	}

	transport := &http.Transport{
		TLSClientConfig:    &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // replay talks to MITM proxy CA and self-signed targets
		DisableCompression: true,
	}
	if proxyAddr = strings.TrimSpace(proxyAddr); proxyAddr != "" {
		proxyURL, err := parseReplayProxyURL(proxyAddr)
		if err != nil {
			return nil, err
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	defer transport.CloseIdleConnections()

	timeoutSec := req.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = defaultReplayTimeoutSec
	}
	if timeoutSec > maxReplayTimeoutSec {
		timeoutSec = maxReplayTimeoutSec
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, method, target.String(), bodyReader)
	if err != nil {
		return nil, replayInvalid("%v", err)
	}
	httpReq.Header = header
	if len(bodyBytes) > 0 {
		httpReq.ContentLength = int64(len(bodyBytes))
	}
	if explicitHost != "" {
		httpReq.Host = explicitHost
	}

	initialAuth := normalizeAuthority(target)
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if !req.FollowRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if normalizeAuthority(nextReq.URL) != initialAuth {
				nextReq.Header.Del("Authorization")
				nextReq.Header.Del("Cookie")
			}
			return nil
		},
	}

	start := time.Now()
	resp, err := client.Do(httpReq)
	durationMs := time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("replay %s %s: %w", method, target.Redacted(), err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplayResponse+1))
	if err != nil {
		return nil, fmt.Errorf("replay %s %s: reading response: %w", method, target.Redacted(), err)
	}
	truncated := false
	if len(data) > maxReplayResponse {
		data = data[:maxReplayResponse]
		truncated = true
	}

	respHeaders := make(map[string][]string, len(resp.Header))
	for k, vals := range resp.Header {
		cp := make([]string, len(vals))
		copy(cp, vals)
		respHeaders[k] = cp
	}

	var respBody string
	var respBase64 bool
	if len(data) > 0 {
		if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
			respBody = string(data)
		} else {
			respBody = base64.StdEncoding.EncodeToString(data)
			respBase64 = true
		}
	}

	finalURL := target.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	return &ReplayResponse{
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Headers:    respHeaders,
		Body:       respBody,
		BodyBase64: respBase64,
		Truncated:  truncated,
		DurationMs: durationMs,
		FinalURL:   finalURL,
	}, nil
}

func parseReplayProxyURL(raw string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, replayInvalid("invalid proxy address %q", raw)
	}
	switch u.Scheme {
	case "http", "https", "socks5":
	default:
		return nil, replayInvalid("unsupported proxy scheme %q", u.Scheme)
	}
	if host, port, splitErr := net.SplitHostPort(u.Host); splitErr == nil {
		if host == "" || host == "0.0.0.0" || host == "::" {
			u.Host = net.JoinHostPort("127.0.0.1", port)
		}
	}
	return u, nil
}
