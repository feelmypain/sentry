package notify

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// This file covers two related hardenings:
//   ① a delivery address must not use the server as a pivot to hit the internal
//      network / cloud metadata (SSRF)
//   ② address-validation error messages must not leak credentials embedded in
//      the address
//
// About the test environment: many cases in this package use httptest fake
// receivers on 127.0.0.1, which the guard blocks by default. So TestMain turns
// AllowLocalTargetsEnv on globally, and each SSRF case below explicitly clears
// it to assert the **deny-by-default** behavior.

func TestMain(m *testing.M) {
	// Let the regular cases reach the local fake receivers; the SSRF cases clear
	// this temporarily on their own.
	_ = os.Setenv(AllowLocalTargetsEnv, "1")
	os.Exit(m.Run())
}

// TestDialGuardRejectsLoopbackByDefault is the core assertion of the SSRF
// protection: under the default config, delivering to a loopback address must
// be rejected at the **connection layer**.
func TestDialGuardRejectsLoopbackByDefault(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "") // close the escape hatch = default behavior
	_, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("by default, delivery to a loopback address should not be allowed")
	}
	if hit {
		t.Fatal("the request already reached the local service — the guard did not take effect")
	}
	// The error must guide the user on how to open it up (a local SMTP relay is
	// a legitimate config).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("the rejection message should explain how to explicitly open it up: %v", err)
	}
}

// TestDialGuardAllowsLoopbackWhenOptedIn is the reverse case: once explicitly
// enabled it must work, otherwise legitimate deployments like a local postfix /
// internal relay get killed wholesale.
func TestDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("delivery should work once explicitly opened up: %v", err)
	}
}

func TestIsBlockedDialIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1",
		"169.254.169.254", // cloud metadata endpoint — the main reason this function exists
		"169.254.1.1", "fe80::1",
		"0.0.0.0", "::",
		"224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", // the IPv4-mapped form must be unwrapped before judging, otherwise it's a bypass
		"",
	}
	for _, s := range blocked {
		if !isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s should be rejected", s)
		}
	}
	// RFC1918 private networks are **deliberately allowed**: a self-hosted
	// internal Mattermost / SMTP relay is a common legitimate use. This
	// assertion pins the trade-off down — if someone later casually adds a
	// private-network check, this fails and forces a conscious decision (rather
	// than silently killing a batch of deployments).
	allowed := []string{"10.0.0.5", "172.16.3.4", "192.168.1.10", "8.8.8.8", "2606:4700::1111"}
	for _, s := range allowed {
		if isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s should be allowed (private networks are a common legitimate delivery target)", s)
		}
	}
}

// TestValidateHTTPURLRejectsLiteralPrivateTargets covers the config-stage
// pre-check: a literal IP should be rejected on save, not left to fail on the
// first delivery.
func TestValidateHTTPURLRejectsLiteralPrivateTargets(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	for _, raw := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
	} {
		if err := validateHTTPURL(raw); err == nil {
			t.Errorf("%s should be rejected at the config stage", raw)
		}
	}
	// Public and private addresses pass as usual (private networks are left to
	// the dial stage, which doesn't block there).
	for _, raw := range []string{"https://oapi.dingtalk.com/robot/send", "http://10.0.0.9/hook"} {
		if err := validateHTTPURL(raw); err != nil {
			t.Errorf("%s should pass validation: %v", raw, err)
		}
	}
}

// TestValidateHTTPURLErrorNeverLeaksCredentials is the branch the audit pointed
// out I missed last round.
//
// When url.Parse **fails** it returns a *url.Error whose Error() contains the
// full original address. Last round I only redacted the error returned by
// http.Client.Do and missed this one; and the "permanent failure path" cases I
// added back then (file://, gopher://, ftp://) actually all parse successfully
// via url.Parse and go down the scheme branch, so all-green proved nothing about
// this path — a false assurance.
func TestValidateHTTPURLErrorNeverLeaksCredentials(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/%zz?access_token=" + leakProbeToken,         // invalid percent escape
		"https://a.example.com:port/x?access_token=" + leakProbeToken, // non-numeric port
		"http://[::1?access_token=" + leakProbeToken,                  // unbalanced brackets
	}
	for _, raw := range cases {
		// First confirm this input **actually** makes url.Parse fail. Without
		// this step, the case might unknowingly go down a different branch (that's
		// exactly how last round's false assurance happened).
		if _, err := url.Parse(raw); err == nil {
			t.Errorf("%q should have failed to parse, otherwise this case doesn't cover the target branch", raw)
			continue
		}
		err := validateHTTPURL(raw)
		if err == nil {
			t.Errorf("%q should fail validation", raw)
			continue
		}
		assertNoSecret(t, err.Error(), leakProbeToken)
	}
	// Confirm the channel-layer wrapper doesn't carry the address out either.
	t.Setenv(AllowLocalTargetsEnv, "")
	err := (dingTalkChannel{}).Validate(map[string]any{"webhook": cases[0]})
	if err == nil {
		t.Fatal("an invalid address should fail validation")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestEmailDialGuardRejectsLoopbackByDefault covers the SMTP channel's dial guard.
//
// The email channel once used a bare net.Dialer, the single gap in the whole
// SSRF protection: a host set to 169.254.169.254 or 127.0.0.1 could connect
// directly, and when smtp.NewClient's handshake fails it wraps the peer's reply
// line into the error, which is echoed back via last_error by the delivery
// history API — exactly the half-blind read primitive the other channels
// already closed; the "connection refused vs timeout" timing difference can also
// be used to probe ports.
//
// This package's TestMain turns AllowLocalTargetsEnv on globally (many cases use
// fake receivers on 127.0.0.1), so this case must clear it itself — otherwise
// the test passes whether the guard is present or not, which is precisely why
// the gap went undetected by any test originally.
func TestEmailDialGuardRejectsLoopbackByDefault(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "") // close the escape hatch = default behavior
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Fatal("by default, delivering email to a loopback address should not be allowed")
	}
	// The connection should never even be established: the guard blocks it in the
	// Control hook, so EHLO can never be sent.
	if f.sawCommand("EHLO") || f.sawCommand("HELO") {
		t.Fatal("the SMTP session was already established — the guard did not take effect")
	}
	// The error must guide the user on how to open it up (a local postfix relay
	// is a legitimate config).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("the rejection message should explain how to explicitly open it up: %v", err)
	}
}

// TestEmailDialGuardAllowsLoopbackWhenOptedIn is the paired reverse case: once
// explicitly enabled it must deliver normally. A self-hosted internal SMTP /
// local relay is a very common deployment; the guard must not be a blunt instrument.
func TestEmailDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("a local SMTP should be deliverable once explicitly opened up: %v", err)
	}
	if !f.sawCommand("EHLO") {
		t.Fatal("did not see EHLO — the session was not actually established")
	}
}
