package intercept

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

// argvArity maps known CLI commands (or command + subcommand sequences) to the
// number of leading tokens that form a human-meaningful prefix. The longest
// matching key wins; unlisted commands default to 1.
var argvArity = map[string]int{
	"cat": 1, "cd": 1, "ls": 1, "rm": 1, "grep": 1, "head": 1, "tail": 1,
	"echo": 1, "pwd": 1, "find": 1, "curl": 1, "wget": 1, "nmap": 1,
	"git": 2, "npm": 2, "docker": 2, "kubectl": 2, "terraform": 2,
	"npm run": 3, "docker compose": 3, "kubectl rollout": 3, "git config": 3,
	"gcloud": 3, "gh": 3, "aws": 3,
}

// argvPrefixLen returns the number of leading tokens that form the command prefix.
// Path-qualified binaries (e.g. /usr/bin/git) resolve via their normalized basename.
func argvPrefixLen(tokens []string) int {
	if len(tokens) == 0 {
		return 0
	}
	key := make([]string, len(tokens))
	copy(key, tokens)
	key[0] = argvProgramName(tokens[0])
	for n := len(tokens); n > 0; n-- {
		if a, ok := argvArity[strings.Join(key[:n], " ")]; ok {
			return min(a, len(tokens))
		}
	}
	return min(1, len(tokens))
}

// ArgvPrefixOf returns the prefix of an argv: the program and its subcommands.
func ArgvPrefixOf(tokens []string) []string { return tokens[:argvPrefixLen(tokens)] }

// argvWord is one word of a parsed command. Literal reports that the word is
// fixed text with no shell expansion (no glob, tilde, brace, escape, or parameter).
type argvWord struct {
	Value   string
	Literal bool
}

var (
	errNotSimple  = errors.New("not a single simple command")
	errBackground = errors.New("the command runs in the background")
	errRedirect   = errors.New("the command has a redirection")
	errAssign     = errors.New("the command has a prefix assignment")
	errWrapper    = errors.New("the program is a wrapper that runs its arguments as a command")
)

// argvWrappers are programs that execute their arguments as another command, so
// they can never be matched as a simple allow prefix.
var argvWrappers = map[string]bool{
	"command": true,
	"builtin": true,
	"env":     true,
	"exec":    true,
	"eval":    true,
}

// standardBinDirs is the fixed allowlist of system binary directories eligible
// for basename matching when an argv rule specifies a bare command name.
var standardBinDirs = map[string]bool{
	"/bin":           true,
	"/usr/bin":       true,
	"/usr/local/bin": true,
	"/sbin":          true,
	"/usr/sbin":      true,
}

// ParseSimpleCommand parses a Bash command line and accepts exactly one simple
// command: no prefix assignments, redirections, pipelines, command lists
// (&&, ||, ;), subshells, background jobs, compound statements, wrapper programs
// (command, builtin, env, exec, eval), or expansions/substitutions anywhere in
// the AST. Plain globs or tilde in trailing arguments are returned with Literal=false.
func ParseSimpleCommand(command string) ([]argvWord, error) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, fmt.Errorf("the command does not parse: %w", err)
	}
	if len(f.Stmts) != 1 {
		return nil, errNotSimple
	}
	st := f.Stmts[0]
	switch {
	case st.Background || st.Coprocess || st.Disown:
		return nil, errBackground
	case len(st.Redirs) > 0:
		return nil, errRedirect
	}
	call, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated {
		return nil, errNotSimple
	}
	if len(call.Assigns) > 0 {
		return nil, errAssign
	}
	if len(call.Args) == 0 {
		return nil, errNotSimple
	}
	var bad error
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ParamExp, *syntax.ArithmExp, *syntax.ExtGlob, *syntax.BraceExp:
			bad = errors.New("the command contains an expansion or a substitution")
		}
		return bad == nil
	})
	if bad != nil {
		return nil, bad
	}
	words := make([]argvWord, 0, len(call.Args))
	for _, w := range call.Args {
		word, ok := argvWordOf(w)
		if !ok {
			return nil, errors.New("the command contains an expansion or a substitution")
		}
		words = append(words, word)
	}
	if argvWrappers[path.Base(words[0].Value)] {
		return nil, errWrapper
	}
	return words, nil
}

// argvWordOf extracts one parsed word. ok is false if any part is not plain text.
func argvWordOf(w *syntax.Word) (argvWord, bool) {
	var sb strings.Builder
	literal := true
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "*?[]{}~\\") {
				literal = false
			}
			sb.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				literal = false
			}
			sb.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				literal = false
			}
			for _, q := range p.Parts {
				lit, ok := q.(*syntax.Lit)
				if !ok {
					return argvWord{}, false
				}
				if strings.Contains(lit.Value, "\\") {
					literal = false
				}
				sb.WriteString(lit.Value)
			}
		default:
			return argvWord{}, false
		}
	}
	return argvWord{Value: sb.String(), Literal: literal}, true
}

// ArgvPrefix parses a Bash command and derives its prefix using argvArity.
// It refuses non-simple commands, non-literal prefix tokens, and flags inside
// the prefix (e.g. "git -C /repo push").
func ArgvPrefix(command string) ([]string, error) {
	words, err := ParseSimpleCommand(command)
	if err != nil {
		return nil, err
	}
	tokens := make([]string, len(words))
	for i, w := range words {
		tokens[i] = w.Value
		if !w.Literal {
			tokens[i] = "\x00" // never matches an arity key
		}
	}
	n := argvPrefixLen(tokens)
	for _, w := range words[:n] {
		if !w.Literal {
			return nil, errors.New("a token of the prefix is not literal text")
		}
		if err := checkArgvToken(w.Value); err != nil {
			return nil, err
		}
	}
	return tokens[:n], nil
}

// argvMaxTokens bounds the token count of an argv rule pattern.
const argvMaxTokens = 8

// checkArgvToken enforces per-token safety constraints on an argv prefix token.
func checkArgvToken(tok string) error {
	if tok == "" {
		return errors.New("a token is empty")
	}
	if strings.HasPrefix(tok, "-") {
		return fmt.Errorf("token %q is a flag; a prefix holds the program and its subcommands only", tok)
	}
	if strings.ContainsAny(tok, ";&|><`$()") || strings.IndexFunc(tok, unicode.IsSpace) >= 0 {
		return fmt.Errorf("token %q contains a shell metacharacter or whitespace", tok)
	}
	return nil
}

// ParseArgvPattern validates a JSON-encoded argv rule pattern: a JSON array of
// 1 to 8 non-empty tokens, none starting with '-', none containing shell
// metacharacters or whitespace.
func ParseArgvPattern(pattern string) ([]string, error) {
	var tokens []string
	if err := json.Unmarshal([]byte(pattern), &tokens); err != nil {
		return nil, fmt.Errorf(`an argv pattern is a JSON array of strings, for example ["curl"]: %w`, err)
	}
	if len(tokens) < 1 || len(tokens) > argvMaxTokens {
		return nil, fmt.Errorf("an argv pattern has 1 to %d tokens, got %d", argvMaxTokens, len(tokens))
	}
	for _, tok := range tokens {
		if err := checkArgvToken(tok); err != nil {
			return nil, err
		}
	}
	return tokens, nil
}

// argv0Matches reports whether command argv[0] matches ruleTok (case-sensitive).
// An exact match always succeeds. When ruleTok is a bare command name (contains
// no '/'), a clean path inside a standard system binary directory (/bin, /usr/bin,
// /usr/local/bin, /sbin, /usr/sbin) whose basename equals ruleTok also matches;
// relative or untrusted paths like ./nmap or /tmp/nmap are rejected.
func argv0Matches(ruleTok, cmdTok string) bool {
	if cmdTok == ruleTok {
		return true
	}
	if strings.Contains(ruleTok, "/") || !strings.HasPrefix(cmdTok, "/") {
		return false
	}
	if strings.Contains(cmdTok, "..") || path.Clean(cmdTok) != cmdTok {
		return false
	}
	return standardBinDirs[path.Dir(cmdTok)] && path.Base(cmdTok) == ruleTok
}

// argvRuleMatches reports whether a Bash call is a single simple command with
// no chaining/subshells/redirections/expansions whose parsed argv starts with
// the exact literal rule prefix tokens.
func argvRuleMatches(tokens []string, toolName string, input []byte) bool {
	if toolName != "Bash" || len(tokens) == 0 {
		return false
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	words, err := ParseSimpleCommand(in.Command)
	if err != nil || len(words) < len(tokens) {
		return false
	}
	for i := range tokens {
		if !words[i].Literal {
			return false
		}
	}
	if !argv0Matches(tokens[0], words[0].Value) {
		return false
	}
	for i := 1; i < len(tokens); i++ {
		if words[i].Value != tokens[i] {
			return false
		}
	}
	return true
}

const argvMaxNestedPayloads = 3

var compoundSimpleWrappers = map[string]bool{
	"command": true, "builtin": true, "exec": true,
	"nohup": true, "nice": true, "ionice": true,
	"stdbuf": true, "setsid": true, "sudo": true,
	"doas": true, "env": true, "timeout": true, "xargs": true,
}

var compoundShellWrappers = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true,
}

// argvCompoundMatches evaluates a deny/ask argv rule across every call in a
// Bash command, walking compound statements, pipelines, subshells, simple
// wrappers, and nested eval / shell -c payloads up to argvMaxNestedPayloads deep.
func argvCompoundMatches(tokens []string, toolName string, input []byte) bool {
	if toolName != "Bash" || len(tokens) == 0 {
		return false
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &in) != nil || strings.TrimSpace(in.Command) == "" {
		return false
	}
	return bashCommandMatchesArgv(tokens, in.Command, 0)
}

func bashCommandMatchesArgv(rule []string, command string, depth int) bool {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	matched := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if matched {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		words := make([]argvWord, len(call.Args))
		for i, w := range call.Args {
			word, ok := argvWordOf(w)
			if ok {
				words[i] = word
			}
		}
		if compoundCallMatches(rule, words, depth) {
			matched = true
			return false
		}
		return true
	})
	return matched
}

func compoundCallMatches(rule []string, words []argvWord, depth int) bool {
	if len(words) == 0 {
		return false
	}
	if wordsMatchPrefix(rule, words) {
		return true
	}
	if !words[0].Literal || words[0].Value == "" {
		return false
	}
	prog := argvProgramName(words[0].Value)
	rest := words[1:]
	if prog == "eval" && depth < argvMaxNestedPayloads {
		var parts []string
		for _, w := range rest {
			if !w.Literal {
				return false
			}
			parts = append(parts, w.Value)
		}
		if len(parts) > 0 {
			return bashCommandMatchesArgv(rule, strings.Join(parts, " "), depth+1)
		}
		return false
	}
	if compoundShellWrappers[prog] && depth < argvMaxNestedPayloads {
		for i := 0; i < len(rest)-1; i++ {
			if rest[i].Literal && (rest[i].Value == "-c" || rest[i].Value == "-lc" || rest[i].Value == "-xc") {
				if rest[i+1].Literal && rest[i+1].Value != "" {
					return bashCommandMatchesArgv(rule, rest[i+1].Value, depth+1)
				}
				return false
			}
		}
		return false
	}
	if compoundSimpleWrappers[prog] {
		// Advance past wrapper flags / NAME=VALUE assignments to the inner command.
		idx := 0
		for idx < len(rest) {
			w := rest[idx]
			if !w.Literal {
				break
			}
			if w.Value == "--" {
				idx++
				break
			}
			if strings.HasPrefix(w.Value, "-") {
				idx++
				continue
			}
			if prog == "env" && strings.Contains(w.Value, "=") && !strings.HasPrefix(w.Value, "=") {
				idx++
				continue
			}
			if prog == "timeout" && idx == 0 {
				// First positional argument to timeout is the duration.
				idx++
				continue
			}
			break
		}
		if idx < len(rest) {
			return compoundCallMatches(rule, rest[idx:], depth)
		}
	}
	return false
}

func wordsMatchPrefix(rule []string, words []argvWord) bool {
	if len(words) < len(rule) {
		return false
	}
	for i := range rule {
		if !words[i].Literal {
			return false
		}
	}
	if !argv0Matches(rule[0], words[0].Value) {
		return false
	}
	for i := 1; i < len(rule); i++ {
		if words[i].Value != rule[i] {
			return false
		}
	}
	return true
}
