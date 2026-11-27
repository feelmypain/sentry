package agent

import (
	"log"
	"path/filepath"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noaadapter"
)

// noaWarn returns a diagnostics sink tagging non-fatal noa messages with the
// session, routed through the package logger (agents have no per-instance one).
func noaWarn(session string) func(string) {
	return func(msg string) { log.Printf("[noa] %s: %s", session, msg) }
}

// noa is the "model-driven context compaction" mechanism introduced in norma v0.4.0, exposed as a platform
// experimental feature toggled by the user in system settings. It is mutually exclusive with the built-in
// compaction: noaadapter.Enable is the sole entry point; one call hooks up the context takeover (Compactor),
// the Compress tool, and three resident prompts; not calling Enable means it is off (built-in compaction works as usual).
// The toggle is resolved by the noaEnabledFn injected per agent, read once per run, so switching only affects
// runs started afterward, with no need to rebuild the agent.

// enableNoa wires noa into opts when the resolver reports it enabled. archiveRoot is the persistence base
// directory for the compaction source text (taken from the global workDir; all agents land uniformly under
// <workDir>/noa, not scattered across task/intent directories), and sessionID names the archive subdirectory
// under it (globally unique, so there is no collision within the same base directory).
//
// noa is experimental: a wiring failure must not interrupt the real task. On error it is reported via onWarn and falls back to built-in compaction.
// On successful enable, clear opts.Compaction to avoid agentcore warning about "two context managers set at once".
func enableNoa(opts *agentcore.Options, enabled func() bool, archiveRoot, sessionID string, onWarn func(string)) {
	if enabled == nil || !enabled() {
		return
	}
	if opts.OnWarn == nil {
		opts.OnWarn = onWarn
	}
	if err := noaadapter.Enable(opts, noaadapter.Options{
		ArchiveBaseDir: filepath.Join(archiveRoot, "noa"),
		SessionID:      sessionID,
		OnWarn:         onWarn,
	}); err != nil {
		if onWarn != nil {
			onWarn("noa compaction failed to enable, falling back to built-in compaction: " + err.Error())
		}
		return
	}
	// Compactor overrides Compaction, but when both coexist agentcore warns every time; clear it explicitly.
	opts.Compaction = nil
}
