package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// allowLocalTargets decides whether delivering a message to loopback / link-local addresses is allowed.
//
// Rejected by default. These address ranges are not where an IM robot or a
// public email server lives, and what they can reach is sensitive: the admin
// port of another service on the same host, and the cloud metadata endpoint
// (169.254.169.254, which can read out instance credentials). The destination is
// admin-configured, but an XSS/CSRF-borrowed admin session, or a second person
// sharing the same JWT, could change the config to read the response content
// back — doJSON writes the first 200 bytes of a 4xx/5xx response body into
// last_error, and the delivery history endpoint echoes it, which is a semi-blind
// read primitive.
//
// But a "local SMTP relay" (postfix on 127.0.0.1:25) is a common self-hosted
// email setup, and a blanket ban would block people. So leave an explicit escape
// hatch rather than hard-coding an allowance: set SENTRY_NOTIFY_ALLOW_LOCAL=1 to allow it.
//
// Exported as AllowLocalTargetsEnv so tests can explicitly turn it on — the test
// cases in this package and the server package heavily use httptest fake
// receivers on 127.0.0.1, which the guard would otherwise all block.
const AllowLocalTargetsEnv = "SENTRY_NOTIFY_ALLOW_LOCAL"

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// isBlockedDialIP reports whether a target IP falls in the address ranges "not allowed to deliver to by default".
//
// It only rejects loopback, link-local (including cloud metadata
// 169.254.169.254), unspecified, and multicast.
// It does **not** reject RFC1918 private networks: an internal self-hosted
// Mattermost / SMTP relay is a very common legitimate use, and blocking them too
// would make the feature outright unusable in real environments. This trade-off
// is deliberate — the defense must block genuinely sensitive targets without
// breaking normal deployments.
func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// An IPv4-mapped IPv6 (::ffff:127.0.0.1) must be restored to IPv4 before checking, otherwise the check is bypassed.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockInternalDial is the Control hook of the http.Transport dialer, checking the target address **at connection time**.
//
// Why it is at the dial stage and not only validated at config-save time: this
// is the real enforcement point. It covers both ways of bypassing config
// validation — DNS rebinding (resolving to a public IP at validation time and an
// internal one at actual connection) and redirects (we already reject cross-host
// hops, but a same-host hop can still point the path elsewhere).
func blockInternalDial(_, address string, _ syscall.RawConn) error {
	if allowLocalTargets() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("could not parse target address %q", host)
	}
	if isBlockedDialIP(ip) {
		return fmt.Errorf("refusing to deliver to loopback/link-local address %s (set %s=1 if you really need to deliver to a local service)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// notifyTransport only adds a dial guard on top of the default Transport.
// Using Clone preserves all of the default tuning (connection pool, HTTP/2,
// timeouts, proxy, etc.), avoiding changing other behavior just to add one check.
var notifyTransport = func() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{}
	}
	clone := t.Clone()
	clone.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: blockInternalDial}).DialContext
	return clone
}()

// httpClient is the client shared by all channel deliveries.
//
// It deliberately does **not** reuse the project's global egress proxy (the
// server-side GlobalProxy): that proxy is for penetration-target traffic and is
// often an unstable tunnel, and the availability of notifications should not be
// held hostage to the target network's jitter. IM push can connect directly. The
// timeout is 15 seconds — a peer slower than that is effectively already faulted.
//
// Reject cross-host redirects: this feature's destinations are all a "single
// fixed endpoint" shape and should not normally redirect to another host; and
// these vendors' credentials (DingTalk's access_token, WeCom's key, Telegram's
// bot token) are **right in the URL**, so following a cross-host hop hands the
// credential to the redirect target. Same-host hops (e.g. a trailing slash) are still allowed.
var httpClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: notifyTransport,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("refusing cross-host redirect (%s → %s)", via[0].URL.Host, req.URL.Host)
		}
		return nil
	},
}

// respBodyLimit caps the size of the response body read. A misbehaving peer may
// return a huge payload, while we only need the error code and a short error description to show in the delivery history.
const respBodyLimit = 8 << 10

// doJSON sends one request and returns the response body (length-capped).
//
// When payload is nil an empty body is sent (for GET or platforms that do not
// require a body). The key-values in headers are attached as-is, for the generic Webhook's custom headers.
//
// Error classification is this function's core responsibility: network-layer
// failures and 5xx/408/429 are classified as "retryable", and other 4xx as
// "permanent" — retrying a 403 just repeats the same error three times in the log.
func doJSON(ctx context.Context, method, url string, headers map[string]string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			// A serialization failure is a local bug (a config field has the wrong type), and retrying will not help.
			return nil, Permanent(fmt.Errorf("failed to build request body: %w", err))
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		// An invalid URL — most likely the user mistyped the address, a permanent failure.
		// Again, err cannot be passed through here: url.Parse's error text contains the full URL.
		return nil, Permanent(fmt.Errorf("invalid request URL: %s", redactRequestTarget(url)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// Connection refused, DNS failure, timeout — mostly transient faults, left to backoff retry.
		//
		// The error text must be redacted before being passed outward. Reason:
		// http.Client.Do returns a *url.Error whose Error() is `Op "fullURL":
		// underlying error`, and these vendors' credentials are **right in the
		// URL** (DingTalk access_token, WeCom key, Feishu hook id, Telegram
		// /bot<token>/). Without redaction, the credential would flow along this
		// error string to four places: notification_deliveries' last_error
		// (persisted in plaintext), the delivery history endpoint's response
		// (**bypassing the channel config's masking**), the server logs, and the
		// 502 text the test-send endpoint returns to the frontend.
		return nil, fmt.Errorf("request failed: %s", redactTransportError(err))
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, respBodyLimit))
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	// 429 (rate limited) and 408 (timeout) are worth retrying; other 4xx are config or permission problems where retrying is pointless.
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("peer rate-limited or timed out (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("peer service error (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	return nil, Permanent(fmt.Errorf("peer rejected the request (HTTP %d): %s", resp.StatusCode, snippet(raw)))
}

// snippet compresses a response body into a short single line, for error messages. A response may contain newlines and lots of whitespace,
// and dropping it straight into last_error would break the delivery history page layout.
func snippet(raw []byte) string {
	return OneLine(string(raw), 200)
}

// redactRequestTarget compresses a destination URL to "scheme://host/…", for error messages.
//
// This is the only address-redaction unit in this package, deliberately made
// **blunt enough**: everything except the scheme and host is discarded. The
// reason is there is no "general and safe" way to tell which part of a URL is the
// credential:
//
//	DingTalk   credential in the query     /robot/send?access_token=xxx
//	WeCom      credential in the query     /cgi-bin/webhook/send?key=xxx
//	Feishu     credential in the **last path segment** /open-apis/bot/v2/hook/<hook_id>
//	Telegram   credential in the **mid path** /bot<token>/sendMessage
//
// "Keeping only the useful part" would require patching per channel, and missing
// any one vendor is a credential leak. Keeping the host is already enough for
// troubleshooting (DNS not resolving, cannot connect, wrong certificate are all
// locatable), and which specific robot it is can be recognized from the masked
// tail hint in the channel config.
//
// On parse failure it returns a fixed placeholder — it never echoes the raw string out.
func redactRequestTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(address unparseable)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactTransportError strips the address from a transport-layer error, keeping only the underlying cause.
//
// A *url.Error's structure is {Op, URL, Err}, and its Error() prints the URL
// along with it. Here we explicitly take the Err field, bypassing its Error() —
// more reliable than string replacement after the fact, because replacement has
// to correctly handle the many URL-encoded/escaped variants and easily misses some.
func redactTransportError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := ""
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			host = u.Host
		}
		if uerr.Err != nil {
			return fmt.Sprintf("%s %s: %s", uerr.Op, host, uerr.Err)
		}
		return fmt.Sprintf("%s %s: unknown error", uerr.Op, host)
	}
	// A non-*url.Error (e.g. an error returned by the redirect policy) may also carry an address, so route all through redaction.
	return redactURLsInText(err.Error())
}

// redactURLsInText replaces http(s) URLs appearing in a piece of text with their redacted form.
//
// Used as a fallback for errors where no structured field is available (redirect
// policy errors, third-party libraries' custom errors). It only recognizes the
// http/https prefix and splits on whitespace and quotes — a URL does not contain either.
func redactURLsInText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			end := len(rest)
			if j := strings.IndexAny(rest, " \t\n\"'"); j >= 0 {
				end = j
			}
			b.WriteString(redactRequestTarget(rest[:end]))
			i += end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
