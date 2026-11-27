// Package selfupdate implements Sentry's one-click, in-page update: it pulls a new
// binary from a GitHub Release, verifies it, stages it, and atomically swaps it in on
// the next startup.
//
// Division of labor (see start.sh / start.bat):
//
//	the startup script = a dumb supervisor loop whose only job is "after the process
//	                     exits, decide from the exit code whether to relaunch it"
//	this package        = all the error-prone logic (download / SHA256 verification /
//	                     smoke test / swap / rollback on failure)
//
// The swap lives in Go rather than the script because the sha256 verification and
// smoke test would have to be written twice, for sh and for bat (sha256sum / shasum /
// certutil), and this is precisely the one step that must not go wrong — install a
// binary that won't run and the supervisor faithfully relaunches it over and over,
// leaving the user to rescue it by hand on the machine.
//
// A full upgrade spans three process startups:
//
//	① the old server receives /api/update/apply → download & verify → stage sentry.new → exit 75
//	② the script relaunches the old version → Bootstrap finds sentry.new → verify+smoke → swap → exit 75
//	③ the script relaunches, now running the new version → Bootstrap records one attempt → clears the marker once startup succeeds
//
// A failure at any step reverts to the old version: at ② a failed verification
// deletes the staged file and keeps running the old version; at ③ three consecutive
// failures to survive long enough to clear the marker (crash on startup) automatically
// swap sentry.old back in.
package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ExitRestart is the "please relaunch me, supervisor" exit code (EX_TEMPFAIL). The
// startup script relaunches immediately on seeing it, without counting it toward
// crash backoff. 0 means the user stopped it normally (the script exits the loop);
// everything else is treated as a crash.
const ExitRestart = 75

// maxAttempts is the number of startup attempts allowed after a swap. Each startup of
// the new version bumps the count by 1; surviving settleDelay clears the marker;
// crashing maxAttempts times in a row means the new version simply won't start, so it
// is rolled back automatically.
const maxAttempts = 3

// Paths are all the files involved in one upgrade, all kept under the **directory of
// the executable**. CWD is deliberately not used: when run as a service the working
// directory may be / or any path, and using CWD would land the staged file elsewhere,
// breaking the swap logic entirely.
type Paths struct {
	Dir     string // directory of the executable
	Current string // the currently running binary       sentry      / sentry.exe
	New     string // the staged new version             sentry.new  / sentry.new.exe
	Sum     string // the new version's sha256 (hex)     sentry.new.sha256 / sentry.new.exe.sha256
	Old     string // the old version backed up before swapping   sentry.old  / sentry.old.exe
	Marker  string // the upgrade status marker           sentry.upgrade.json
}

// ResolvePaths derives all upgrade paths from the current executable.
//
// On Windows, .new/.old must also carry the .exe suffix, or both the smoke test and
// post-swap execution fail; so the suffix is stripped and re-appended, keeping the
// naming symmetric across both platforms.
func ResolvePaths() (Paths, error) {
	exe, err := os.Executable()
	if err != nil {
		return Paths{}, fmt.Errorf("locate the executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	name := filepath.Base(exe)
	ext := filepath.Ext(name) // ".exe" on Windows, usually empty on Unix
	stem := strings.TrimSuffix(name, ext)

	join := func(suffix string) string { return filepath.Join(dir, stem+suffix+ext) }
	return Paths{
		Dir:     dir,
		Current: exe,
		New:     join(".new"),
		Sum:     join(".new") + ".sha256",
		Old:     join(".old"),
		Marker:  filepath.Join(dir, stem+".upgrade.json"),
	}, nil
}

// marker records the progress of one swap, used to trigger an automatic rollback when
// the new version won't start.
type marker struct {
	From     string `json:"from"`     // the version before the upgrade
	To       string `json:"to"`       // the target version
	Attempts int    `json:"attempts"` // startup attempts since the swap
	StagedAt int64  `json:"staged_at"`
}

func readMarker(path string) (marker, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return marker{}, false
	}
	var m marker
	if json.Unmarshal(b, &m) != nil {
		return marker{}, false
	}
	return m, true
}

func writeMarker(path string, m marker) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// cleanStaged removes the staged files. A successful swap, a failed verification and
// a user cancellation all go through it, to avoid a leftover sentry.new being retried
// on the next startup.
func cleanStaged(p Paths) {
	_ = os.Remove(p.New)
	_ = os.Remove(p.Sum)
}

// CompareVersions compares two version numbers, returning -1/0/1 (a<b / a==b / a>b).
// ok=false means at least one side is not a comparable version number (for example a
// local dev build's "dev" or a git-describe output like "0.3.7-2-gabc1234-dirty"); in
// that case the caller should disable one-click updates, otherwise an in-development
// build would be "upgraded" to a stable release and overwrite uncommitted changes.
func CompareVersions(a, b string) (int, bool) {
	av, aok := parseVersion(a)
	bv, bok := parseVersion(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range 3 {
		if av[i] != bv[i] {
			if av[i] < bv[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// parseVersion parses a version number of the form "v0.3.7" / "0.3.7" into a [3]int.
//
// Only a clean three-part form is accepted: on non-tag builds build.sh uses git
// describe to produce versions like "0.3.7-2-gabc1234" that carry a suffix, and these
// must be judged non-comparable rather than treated as 0.3.7 — otherwise a dev build
// would be mistaken for "already up to date" or overwritten by a stable release.
func parseVersion(s string) ([3]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return [3]int{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// InDocker reports whether the process is running inside a container. Under Docker the
// swap writes to the container's writable layer, and `docker compose up -d` recreating
// the container reverts to the version baked into the image — that's expected behavior
// (the user is pulling a new image anyway), but the frontend needs to be able to say
// so clearly.
func InDocker() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(b)
	return strings.Contains(s, "docker") || strings.Contains(s, "containerd")
}
