package guard

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/intercept"
)

func preCall(g *Guard, tool string, rawJSON string) (bool, string) {
	b, msg, _ := g.Hooks().PreToolUse(context.Background(), tool, json.RawMessage(rawJSON))
	return b, msg
}

func TestArgvAllowKeepsDenyAndBlocksBypass(t *testing.T) {
	ic := intercept.New(nil)
	ic.SetRulesForTest([]db.InterceptRule{
		{ID: 1, Name: "no force flag", Enabled: true, Priority: 50, MatchTarget: "tool_input", MatchType: "string",
			Pattern: "--force", Action: "deny", Message: "force flag is forbidden"},
		{ID: 2, Name: "argv allow nmap", Enabled: true, Priority: -100, MatchTarget: "tool_input", MatchType: "argv",
			Pattern: `["nmap"]`, Action: "allow"},
		{ID: 3, Name: "argv allow python (must be ignored)", Enabled: true, Priority: -100, MatchTarget: "tool_input", MatchType: "argv",
			Pattern: `["python3"]`, Action: "allow"},
		{ID: 4, Name: "deny all Bash fallback", Enabled: true, Priority: -1000, MatchTarget: "tool_name", MatchType: "string",
			Pattern: "Bash", Action: "deny", Message: "unapproved bash"},
	})
	g := NewWithInterceptor(ic)

	// Higher-priority deny wins over argv allow.
	if blocked, msg := preCall(g, "Bash", `{"command":"nmap --force 10.0.0.1"}`); !blocked || !strings.Contains(msg, "force flag is forbidden") {
		t.Fatalf("deny over argv allow: blocked=%v msg=%q", blocked, msg)
	}
	// Clean simple command matches argv allow.
	if blocked, msg := preCall(g, "Bash", `{"command":"nmap -sV 10.0.0.1"}`); blocked {
		t.Fatalf("clean nmap blocked: %q", msg)
	}
	// Standard system bin dir matches argv allow.
	if blocked, msg := preCall(g, "Bash", `{"command":"/usr/bin/nmap -sV 10.0.0.1"}`); blocked {
		t.Fatalf("standard-path /usr/bin/nmap blocked: %q", msg)
	}
	// Untrusted path, chaining, substitution, redirection, and denylisted interpreter all miss allow and hit fallback deny.
	for _, cmd := range []string{
		"/tmp/nmap 10.0.0.1",
		"./nmap 10.0.0.1",
		"nmap 10.0.0.1 && id",
		"nmap 10.0.0.1 | cat",
		"nmap $(id)",
		"nmap 10.0.0.1 > /tmp/out",
		"python3 -c 'import os'",
	} {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		if blocked, msg := preCall(g, "Bash", string(raw)); !blocked || !strings.Contains(msg, "unapproved bash") {
			t.Errorf("%q: blocked=%v msg=%q, want fallback deny", cmd, blocked, msg)
		}
	}
	// Blocked calls must not leave spurious "allow" entries in Audit().
	allowCount := 0
	for _, e := range g.Audit() {
		if e.Action == "allow" {
			allowCount++
		}
	}
	if allowCount != 2 {
		t.Fatalf("audit allow entries = %d, want 2 (only the two permitted nmap calls)", allowCount)
	}
}

func TestBrokenRegexFailsClosedThroughGuard(t *testing.T) {
	ic := intercept.New(nil)
	ic.SetRulesForTest([]db.InterceptRule{
		{ID: 7, Name: "broken deny", Enabled: true, Priority: 100, MatchTarget: "tool_input", MatchType: "regex",
			Pattern: "(unclosed", Action: "deny"},
	})
	g := NewWithInterceptor(ic)
	blocked, msg := preCall(g, "Bash", `{"command":"ls -la"}`)
	if !blocked || !strings.Contains(msg, "does not compile") {
		t.Fatalf("broken regex must fail closed: blocked=%v msg=%q", blocked, msg)
	}
}

func TestGuardHelpersForwardCleanly(t *testing.T) {
	if toks, err := ValidateArgvRule("gh pr list"); err != nil || !slices.Equal(toks, []string{"gh", "pr", "list"}) {
		t.Fatalf("ValidateArgvRule: %q %v", toks, err)
	}
	if _, err := ValidateArgvRule("bash"); err == nil {
		t.Fatal("ValidateArgvRule accepted bash")
	}
	if toks, err := ExtractArgvPrefix("curl -s https://example.com"); err != nil || !slices.Equal(toks, []string{"curl"}) {
		t.Fatalf("ExtractArgvPrefix: %q %v", toks, err)
	}
	if toks, err := AlwaysAllowPrefix("Bash", []byte(`{"command":"nmap -p 80 10.0.0.1"}`)); err != nil || !slices.Equal(toks, []string{"nmap"}) {
		t.Fatalf("AlwaysAllowPrefix: %q %v", toks, err)
	}
	if got := ComputeRiskLevel("Bash", []byte(`{"command":"rm -rf /tmp/test"}`)); got != "high" {
		t.Fatalf("ComputeRiskLevel(rm -rf) = %q, want high", got)
	}
	if got := ComputeRiskLevel("WebFetch", []byte(`{"url":"https://example.com","method":"POST"}`)); got != "medium" {
		t.Fatalf("ComputeRiskLevel(POST) = %q, want medium", got)
	}
	if got := ComputeRiskLevel("Bash", []byte(`{"command":"ls -la"}`)); got != "low" {
		t.Fatalf("ComputeRiskLevel(ls) = %q, want low", got)
	}
	if rep := ScoreRisk("Edit", []byte(`{"file_path":"/etc/passwd"}`)); rep.Level != "high" || rep.Score < 70 {
		t.Fatalf("ScoreRisk(/etc/passwd) = %+v", rep)
	}
}
