package intercept

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"testing"

	"github.com/feelmypain/sentry/db"
)

func TestArgvArityTable(t *testing.T) {
	for _, c := range []struct {
		argv, want []string
	}{
		{[]string{"git", "push", "origin", "main"}, []string{"git", "push"}},
		{[]string{"git", "config", "user.name", "x"}, []string{"git", "config", "user.name"}},
		{[]string{"npm", "install", "left-pad"}, []string{"npm", "install"}},
		{[]string{"npm", "run", "build", "--watch"}, []string{"npm", "run", "build"}},
		{[]string{"docker", "compose", "up", "-d"}, []string{"docker", "compose", "up"}},
		{[]string{"kubectl", "rollout", "status", "x"}, []string{"kubectl", "rollout", "status"}},
		{[]string{"gh", "pr", "list", "--json"}, []string{"gh", "pr", "list"}},
		{[]string{"nmap", "-p", "80", "x"}, []string{"nmap"}},
		{[]string{"unknowntool", "a", "b"}, []string{"unknowntool"}},
		{[]string{"git"}, []string{"git"}},
		{nil, []string{}},
	} {
		if got := ArgvPrefixOf(c.argv); !slices.Equal(got, c.want) {
			t.Errorf("prefix(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestArgvPrefixParsing(t *testing.T) {
	ok := []struct {
		cmd  string
		want []string
	}{
		{"nmap -p 80 10.0.0.1", []string{"nmap"}},
		{"git push --force origin main", []string{"git", "push"}},
		{"  git   push  ", []string{"git", "push"}},
		{`'git' "push" origin`, []string{"git", "push"}},
		{`git 'pu'"sh"`, []string{"git", "push"}},
		{`nmap "a b" 'c;d'`, []string{"nmap"}},
		{`nmap *.txt ~/scan`, []string{"nmap"}},
		{`ls -la # $(id) in comment`, []string{"ls"}},
		{"npm run build", []string{"npm", "run", "build"}},
		{"/usr/bin/gh pr list", []string{"/usr/bin/gh", "pr", "list"}},
	}
	for _, c := range ok {
		got, err := ArgvPrefix(c.cmd)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("ArgvPrefix(%q) = %q, %v; want %q", c.cmd, got, err, c.want)
		}
	}
	refused := []string{
		"",
		"nmap x; rm -rf /",
		"nmap x && id",
		"nmap x || id",
		"nmap x | tee out",
		"(nmap x)",
		"{ nmap x; }",
		"! nmap x",
		"nmap $(id)",
		"nmap `id`",
		`nmap "$(id)"`,
		"nmap x$(id)y",
		"nmap <(id)",
		"nmap $HOME",
		`nmap "${x}"`,
		"nmap $((1+2))",
		"nmap @(a|b)",
		"$X push",
		"git $SUB",
		"git *",
		"git ~",
		`g\it push`,
		"git -C /repo push",
		"git --no-pager log",
		"if true; then nmap x; fi",
		"for i in 1; do nmap; done",
		"nmap x\nid",
		"time nmap x",
		"export X=1",
		"'' push",
		"nmap 'unterminated",
	}
	for _, cmd := range refused {
		if got, err := ArgvPrefix(cmd); err == nil {
			t.Errorf("ArgvPrefix(%q) = %q, want refusal", cmd, got)
		}
	}
}

func refusedWith(t *testing.T, want error, cmds ...string) {
	t.Helper()
	for _, cmd := range cmds {
		if _, err := ParseSimpleCommand(cmd); !errors.Is(err, want) {
			t.Errorf("ParseSimpleCommand(%q) error = %v, want %v", cmd, err, want)
		}
		input, _ := json.Marshal(map[string]string{"command": cmd})
		for _, p := range [][]string{{"nmap"}, {"command"}, {"builtin"}, {"env"}} {
			if argvRuleMatches(p, "Bash", input) {
				t.Errorf("%q matched argv rule %q", cmd, p)
			}
		}
	}
}

func TestArgvRejectsSpecialShellForms(t *testing.T) {
	refusedWith(t, errBackground, "nmap x &", "nmap -p 80 x&")
	refusedWith(t, errRedirect, "nmap x > out", "nmap x >> out", "nmap x 2>&1", "nmap x < in",
		"nmap x <<EOF\nhi\nEOF", "nmap x <<< hi", "nmap x &> out", "> out nmap x")
	refusedWith(t, errAssign, "FOO=bar nmap x", "LD_PRELOAD=/tmp/x.so nmap", "A=1 B=2 nmap x", "PATH=. nmap")
	refusedWith(t, errWrapper, "command nmap x", "command -p rm -rf /", "builtin echo x", "env nmap x",
		"env FOO=1 nmap", "/usr/bin/env nmap", "exec nmap x", "eval nmap x", `"command" rm x`)
}

func TestArgvRuleMatching(t *testing.T) {
	bash := func(cmd string) []byte {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	for _, c := range []struct {
		pattern []string
		tool    string
		cmd     string
		want    bool
	}{
		{[]string{"nmap"}, "Bash", "nmap -p 80 x", true},
		{[]string{"nmap"}, "Bash", "/usr/bin/nmap -p 80 x", true},
		{[]string{"nmap"}, "Bash", "/bin/nmap x", true},
		{[]string{"nmap"}, "Bash", "/usr/local/bin/nmap x", true},
		{[]string{"nmap"}, "Bash", "/tmp/nmap x", false},
		{[]string{"nmap"}, "Bash", "./nmap x", false},
		{[]string{"nmap"}, "Bash", "/usr/bin/../tmp/nmap x", false},
		{[]string{"nmap"}, "Bash", "NMAP -p 80 x", false},
		{[]string{"nmap"}, "Bash", "nmapx -p 80 x", false},
		{[]string{"nmap"}, "Bash", "nmap x; rm -rf /", false},
		{[]string{"nmap"}, "Bash", "nmap $(rm -rf /)", false},
		{[]string{"nmap"}, "Bash", "nmap x`id`", false},
		{[]string{"nmap"}, "shell_open", "nmap x", false},
		{[]string{"/usr/bin/nmap"}, "Bash", "/usr/bin/nmap -p 80 x", true},
		{[]string{"/usr/bin/nmap"}, "Bash", "nmap -p 80 x", false},
		{[]string{"gh", "pr", "list"}, "Bash", "gh pr list --limit 5", true},
		{[]string{"gh", "pr", "list"}, "Bash", "/usr/bin/gh pr list --limit 5", true},
		{[]string{"gh", "pr", "list"}, "Bash", "gh pr delete 1", false},
		{[]string{"gh", "pr", "list"}, "Bash", "gh -R org/repo pr list", false},
		{[]string{"mytool", "sub"}, "Bash", "mytool sub --flag", true},
		{[]string{"mytool", "sub"}, "Bash", "mytool other", false},
	} {
		if got := argvRuleMatches(c.pattern, c.tool, bash(c.cmd)); got != c.want {
			t.Errorf("%q on %s %q = %v, want %v", c.pattern, c.tool, c.cmd, got, c.want)
		}
	}
	if argvRuleMatches([]string{"nmap"}, "Bash", []byte(`not json`)) {
		t.Error("unreadable input matched")
	}
}

func TestValidateArgvRuleAndDenylist(t *testing.T) {
	for _, valid := range []struct {
		pattern string
		want    []string
	}{
		{`["nmap"]`, []string{"nmap"}},
		{`["gh","pr","list"]`, []string{"gh", "pr", "list"}},
		{`nmap`, []string{"nmap"}},
		{`gh pr list`, []string{"gh", "pr", "list"}},
		{`curl`, []string{"curl"}},
	} {
		got, err := ValidateArgvRule(valid.pattern)
		if err != nil || !slices.Equal(got, valid.want) {
			t.Errorf("ValidateArgvRule(%q) = %q, %v; want %q", valid.pattern, got, err, valid.want)
		}
	}

	deniedProgs := []string{
		"sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "tcsh",
		"python", "python2", "python3", "python3.11", "/usr/bin/python3.11",
		"node", "deno", "bun", "perl", "perl5", "ruby", "ruby3.2", "php", "php8.2", "lua",
		"awk", "gawk", "mawk", "nawk",
		"env", "/usr/bin/env", "sudo", "su", "doas", "xargs", "find", "exec", "eval",
		"ssh", "docker", "kubectl", "powershell", "pwsh", "cmd", "cmd.exe", "CMD.EXE",
		"rm", "mkfs", "mkfs.ext4", "git", "npm",
	}
	for _, prog := range deniedProgs {
		if !ArgvAllowDenied(prog) {
			t.Errorf("ArgvAllowDenied(%q) = false, want true", prog)
		}
		if _, err := ValidateArgvRule(prog); err == nil {
			t.Errorf("ValidateArgvRule(%q) accepted denylisted program", prog)
		}
		jsonPat, _ := json.Marshal([]string{prog})
		if _, err := ValidateArgvRule(string(jsonPat)); err == nil {
			t.Errorf("ValidateArgvRule(%s) accepted denylisted program", jsonPat)
		}
	}

	badSyntax := []string{
		"",
		"   ",
		"nmap | grep open",
		"nmap x && id",
		"nmap x || id",
		"nmap x; id",
		"(nmap x)",
		"nmap > out.txt",
		"nmap $(id)",
		"nmap *",
		"nmap -sV",
		`["nmap","-sV"]`,
		`[]`,
		`["a","b","c","d","e","f","g","h","i"]`,
	}
	for _, p := range badSyntax {
		if got, err := ValidateArgvRule(p); err == nil {
			t.Errorf("ValidateArgvRule(%q) = %q, want error", p, got)
		}
	}
}

func TestAlwaysAllowPrefixAndExtract(t *testing.T) {
	bash := func(cmd string) []byte {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	if got, err := ExtractArgvPrefix("gh pr list --limit 5"); err != nil || !slices.Equal(got, []string{"gh", "pr", "list"}) {
		t.Fatalf("ExtractArgvPrefix(gh pr list) = %q, %v", got, err)
	}
	if got, err := AlwaysAllowPrefix("Bash", bash("nmap -p 80 10.0.0.1")); err != nil || !slices.Equal(got, []string{"nmap"}) {
		t.Fatalf("AlwaysAllowPrefix(nmap) = %q, %v", got, err)
	}
	for _, bad := range []struct {
		tool  string
		input []byte
	}{
		{"shell_open", bash("nmap x")},
		{"Bash", bash("nmap x; id")},
		{"Bash", bash("python3 -c 'import os'")},
		{"Bash", bash("bash -c id")},
		{"Bash", bash("cmd.exe /c whoami")},
		{"Bash", []byte(`{}`)},
	} {
		if got, err := AlwaysAllowPrefix(bad.tool, bad.input); err == nil {
			t.Errorf("AlwaysAllowPrefix(%s, %s) = %q, want error", bad.tool, bad.input, got)
		}
	}
}

func TestArgvDenyAndFailClosedRules(t *testing.T) {
	ic := New(nil)
	ic.SetRulesForTest([]db.InterceptRule{
		{ID: 1, Name: "deny rm", Enabled: true, Priority: 50, MatchTarget: "tool_input", MatchType: "argv", Pattern: `["rm"]`, Action: "deny"},
		{ID: 2, Name: "allow python (denylisted)", Enabled: true, Priority: 40, MatchTarget: "tool_input", MatchType: "argv", Pattern: `["python3"]`, Action: "allow"},
		{ID: 3, Name: "allow nmap", Enabled: true, Priority: 10, MatchTarget: "tool_input", MatchType: "argv", Pattern: `["nmap"]`, Action: "allow"},
	})
	// Compound deny catches rm inside chained commands, wrappers, and bash -c.
	for _, cmd := range []string{
		"rm -rf /tmp/x",
		"echo ok && rm -rf /tmp/x",
		"sudo rm /tmp/x",
		"env FOO=1 /bin/rm /tmp/x",
		`bash -c "rm -rf /tmp/x"`,
		`eval "rm /tmp/x"`,
	} {
		input, _ := json.Marshal(map[string]string{"command": cmd})
		dec, ok := ic.Match("Bash", input)
		if !ok || dec.Action != "deny" || dec.RuleID != 1 {
			t.Errorf("compound deny failed for %q: %+v %v", cmd, dec, ok)
		}
	}
	// Denylisted allow rule is neutralized at match time.
	if dec, ok := ic.Match("Bash", []byte(`{"command":"python3 x.py"}`)); ok {
		t.Errorf("denylisted argv allow matched: %+v", dec)
	}
	// Allowed simple command passes.
	if dec, ok := ic.Match("Bash", []byte(`{"command":"nmap -sV 10.0.0.1"}`)); !ok || dec.Action != "allow" || dec.RuleID != 3 {
		t.Errorf("nmap allow: %+v %v", dec, ok)
	}
	// Broken regex / argv on deny or ask fails closed; broken allow permits nothing.
	ic.SetRulesForTest([]db.InterceptRule{
		{ID: 10, Name: "broken allow", Enabled: true, Priority: 100, MatchTarget: "tool_input", MatchType: "regex", Pattern: "(", Action: "allow"},
		{ID: 11, Name: "broken ask", Enabled: true, Priority: 90, MatchTarget: "tool_input", MatchType: "regex", Pattern: "[z-a]", Action: "ask"},
	})
	dec, ok := ic.Match("Bash", []byte(`{"command":"ls -la"}`))
	if !ok || dec.Action != "deny" || dec.RuleID != 11 || !strings.Contains(dec.Message, "does not compile") {
		t.Fatalf("broken ask rule must fail closed as deny: %+v %v", dec, ok)
	}
}

func TestStoreErrorFailsClosed(t *testing.T) {
	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	sqlDB, err := sql.Open("pgx", "postgres://u:p@127.0.0.1:1/unreachable")
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	ic := New(&db.DB{DB: sqlDB})
	if !ic.IsToolEnabled("Bash") || !ic.IsToolEnabled("Read") {
		t.Fatal("IsToolEnabled must fail closed (true) when store is unreadable")
	}
	dec, ok := ic.Match("Bash", []byte(`{"command":"ls"}`))
	if !ok || dec.Action != "deny" || !strings.Contains(dec.Message, "could not be loaded") {
		t.Fatalf("Match with unreadable store = %+v, %v; want deny", dec, ok)
	}
	if n := strings.Count(logged.String(), "rule store cannot be read"); n != 1 {
		t.Fatalf("expected error logged once, got %d:\n%s", n, logged.String())
	}
}
