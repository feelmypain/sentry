package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var (
	spillToolNameRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	spillSeq        atomic.Uint64
)

func sanitizeSpillToolName(toolName string) string {
	s := strings.Trim(spillToolNameRe.ReplaceAllString(strings.TrimSpace(toolName), "_"), "_-")
	if s == "" {
		return "tool"
	}
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

func trimUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func trimUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// BoundAndSpillOutput bounds tool output by maxLines and maxBytes. If text
// exceeds either positive limit, the full text is persisted to
// <workDir>/.tool-output/<sanitized-tool>-<timestamp>.txt and a clean head+tail
// preview with total counts and the exact spill file path is returned.
func BoundAndSpillOutput(workDir, toolName, text string, maxLines, maxBytes int) string {
	lines := strings.Split(text, "\n")
	totalLines := len(lines)
	totalBytes := len(text)

	overLines := maxLines > 0 && totalLines > maxLines
	overBytes := maxBytes > 0 && totalBytes > maxBytes
	if !overLines && !overBytes {
		return text
	}

	// Spill full output to <workDir>/.tool-output/<sanitized-tool>-<timestamp>.txt.
	baseDir := strings.TrimSpace(workDir)
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	spillDir := filepath.Join(baseDir, ".tool-output")
	var spillPath string
	if err := os.MkdirAll(spillDir, 0o755); err == nil {
		seq := spillSeq.Add(1)
		fname := fmt.Sprintf("%s-%s-%d.txt",
			sanitizeSpillToolName(toolName),
			time.Now().UTC().Format("20060102-150405"),
			seq,
		)
		candidate := filepath.Join(spillDir, fname)
		if err := os.WriteFile(candidate, []byte(text), 0o644); err == nil {
			spillPath = candidate
		}
	}

	// Build head + tail slice bounded by both line and byte caps.
	var headStr, tailStr string
	var omittedDesc string

	if overLines {
		keep := maxLines
		if keep < 2 {
			keep = 2
		}
		headCount := (keep * 6) / 10
		if headCount < 1 {
			headCount = 1
		}
		tailCount := keep - headCount
		if tailCount < 1 {
			tailCount = 1
		}
		if headCount+tailCount >= totalLines {
			headCount = totalLines / 2
			tailCount = totalLines - headCount - 1
		}
		headStr = strings.Join(lines[:headCount], "\n")
		if tailCount > 0 {
			tailStr = strings.Join(lines[totalLines-tailCount:], "\n")
		}
		omittedLines := totalLines - headCount - tailCount
		if omittedLines < 0 {
			omittedLines = 0
		}
		omittedDesc = fmt.Sprintf("%d of %d lines omitted", omittedLines, totalLines)
	} else {
		headBudget := (maxBytes * 6) / 10
		tailBudget := maxBytes - headBudget
		if headBudget < 1 {
			headBudget = 1
		}
		headStr = trimUTF8Prefix(text, headBudget)
		if tailBudget > 0 {
			tailStr = trimUTF8Suffix(text, tailBudget)
		}
		omittedDesc = fmt.Sprintf("%d total bytes (%d lines)", totalBytes, totalLines)
	}

	// Enforce maxBytes on combined head+tail as well when maxBytes > 0.
	if maxBytes > 0 && len(headStr)+len(tailStr) > maxBytes {
		headBudget := (maxBytes * 6) / 10
		tailBudget := maxBytes - headBudget
		if headBudget < 1 {
			headBudget = 1
		}
		headStr = trimUTF8Prefix(headStr, headBudget)
		if tailBudget > 0 {
			tailStr = trimUTF8Suffix(tailStr, tailBudget)
		} else {
			tailStr = ""
		}
	}

	var notice string
	if spillPath != "" {
		notice = fmt.Sprintf(
			"\n... [output truncated: %s; total %d lines, %d bytes. Full output saved to %s — inspect with Read or Bash] ...\n",
			omittedDesc, totalLines, totalBytes, spillPath,
		)
	} else {
		notice = fmt.Sprintf(
			"\n... [output truncated: %s; total %d lines, %d bytes] ...\n",
			omittedDesc, totalLines, totalBytes,
		)
	}

	return headStr + notice + tailStr
}
