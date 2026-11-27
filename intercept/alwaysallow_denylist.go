package intercept

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// alwaysAllowDenylist holds commands that an argv allow rule may never permit:
// with flags unconstrained, allowing any of them enables arbitrary code
// execution or unbounded destructive operations.
var alwaysAllowDenylist = func() map[string]bool {
	m := map[string]bool{}
	for _, group := range []string{
		// interpreters and shells
		"sh bash zsh dash ksh fish csh tcsh ash mksh rbash pwsh powershell cmd python pypy ipython perl ruby irb " +
			"node deno bun php lua luajit rscript tclsh wish expect awk gawk mawk nawk sed jshell osascript",
		// launchers / wrappers that execute arguments as commands
		"env command builtin exec eval source . nohup timeout nice ionice stdbuf setsid chroot unshare nsenter " +
			"systemd-run su sudo doas pkexec runuser setpriv sg watch busybox toybox xargs parallel make gmake " +
			"mapfile trap script find ssh scp sftp rsync socat ncat nc netcat flock strace ltrace gdb " +
			"taskset chrt unbuffer rlwrap firejail bwrap proot proxychains torsocks tar zip vim vi nvim emacs less more man",
		// package managers and build tools
		"npm npx pnpm yarn bunx corepack pip pipx uv uvx poetry conda composer gem bundle bundler rake cargo go " +
			"mvn gradle dotnet apt apt-get dpkg dnf yum rpm pacman apk brew snap flatpak",
		// version control and build generators
		"git cmake ctest cpack",
		// orchestration
		"docker docker-compose podman nerdctl kubectl helm ansible ansible-playbook terraform pulumi vagrant",
		// destructive system utilities
		"rm dd mkfs mkswap wipefs fdisk sfdisk parted shred truncate chmod chown kill pkill killall systemctl service " +
			"iptables ip6tables nft ufw mount umount swapoff shutdown reboot poweroff halt init telinit crontab " +
			"insmod rmmod modprobe",
	} {
		for _, name := range strings.Fields(group) {
			m[name] = true
		}
	}
	return m
}()

// argvProgramName normalizes a program token for denylist and arity lookups:
// basename (handling both POSIX and Windows separators), lowercase, stripped of
// executable extensions (.exe/.bat/.cmd) and trailing version numbers
// (python3.11 -> python, php8.2 -> php, mkfs.ext4 -> mkfs).
func argvProgramName(tok string) string {
	normalized := strings.ReplaceAll(tok, `\`, "/")
	name := strings.ToLower(path.Base(normalized))
	for _, ext := range []string{".exe", ".bat", ".cmd"} {
		if strings.HasSuffix(name, ext) && len(name) > len(ext) {
			name = strings.TrimSuffix(name, ext)
			break
		}
	}
	if strings.HasPrefix(name, "mkfs.") {
		return "mkfs"
	}
	end := len(name)
	for end > 0 && (name[end-1] == '.' || (name[end-1] >= '0' && name[end-1] <= '9')) {
		end--
	}
	if end > 0 && end < len(name) {
		return name[:end]
	}
	return name
}

// ArgvAllowDenied reports whether an argv allow rule whose first token is
// program is refused by the denylist.
func ArgvAllowDenied(program string) bool {
	return alwaysAllowDenylist[argvProgramName(program)]
}

// CheckArgvAllow returns an error if an argv allow rule names a denylisted
// program, or nil otherwise.
func CheckArgvAllow(tokens []string) error {
	if len(tokens) > 0 && ArgvAllowDenied(tokens[0]) {
		return fmt.Errorf("program %q cannot be always allowed: it can execute arbitrary code or cause unbounded damage", tokens[0])
	}
	return nil
}

// ExtractArgvPrefix parses a Bash command string and returns a safe prefix
// suitable for a 1-click argv allow rule, refusing compound commands,
// expansions, wrappers, and denylisted programs.
func ExtractArgvPrefix(cmd string) ([]string, error) {
	prefix, err := ArgvPrefix(cmd)
	if err != nil {
		return nil, fmt.Errorf("no prefix can be derived from this command: %w", err)
	}
	if len(prefix) == 0 {
		return nil, errors.New("no prefix can be derived from this command")
	}
	if err := CheckArgvAllow(prefix); err != nil {
		return nil, err
	}
	return prefix, nil
}

// AlwaysAllowPrefix derives the argv prefix for a pending Bash tool call,
// refusing non-Bash tools, compound commands, and denylisted programs.
func AlwaysAllowPrefix(toolName string, input []byte) ([]string, error) {
	if toolName != "Bash" {
		return nil, errors.New("always allow applies to Bash commands only")
	}
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, fmt.Errorf("the tool input is not a Bash call: %w", err)
	}
	return ExtractArgvPrefix(in.Command)
}

// ValidateArgvRule validates an argv allow-rule pattern (either a JSON string
// array such as `["curl"]` or a plain shell command prefix such as `gh pr list`)
// using mvdan.cc/sh/v3/syntax. It rejects pipes, chains, subshells, redirects,
// globs/expansions, flags, and arbitrary-code-execution interpreters/wrappers.
func ValidateArgvRule(pattern string) ([]string, error) {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return nil, errors.New("argv rule pattern cannot be empty")
	}
	var tokens []string
	if strings.HasPrefix(trimmed, "[") {
		var err error
		tokens, err = ParseArgvPattern(trimmed)
		if err != nil {
			return nil, err
		}
	} else {
		words, err := ParseSimpleCommand(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid argv rule pattern: %w", err)
		}
		if len(words) < 1 || len(words) > argvMaxTokens {
			return nil, fmt.Errorf("an argv pattern has 1 to %d tokens, got %d", argvMaxTokens, len(words))
		}
		tokens = make([]string, len(words))
		for i, w := range words {
			if !w.Literal {
				return nil, fmt.Errorf("token %q is not literal text (globs, tildes, and escapes are not allowed)", w.Value)
			}
			if err := checkArgvToken(w.Value); err != nil {
				return nil, err
			}
			tokens[i] = w.Value
		}
	}
	if err := CheckArgvAllow(tokens); err != nil {
		return nil, err
	}
	return tokens, nil
}
