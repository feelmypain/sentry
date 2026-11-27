package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/feelmypain/sentry/selfupdate"
)

// HTTP surface for the in-page one-click update. All real download/verify/swap logic lives in
// the selfupdate package; this file only handles the auth boundary, concurrency exclusion,
// progress broadcasting, and telling main "it's time to exit".
//
// The restart is not performed by this process: after staging the new version, the process
// exits with selfupdate.ExitRestart and the supervisor script (start.sh / start.bat, or the
// ENTRYPOINT under Docker) brings it back up.

// restartCh is closed once an upgrade is ready or a rollback completes; main then exits with ExitRestart.
var (
	restartOnce sync.Once
	restartCh   = make(chan struct{})
)

// RestartRequested returns a channel that is closed when "please exit and let the supervisor relaunch me".
func RestartRequested() <-chan struct{} { return restartCh }

func requestRestart() { restartOnce.Do(func() { close(restartCh) }) }

// bootState is selfupdate.Bootstrap's verdict for this boot (upgrade succeeded / just rolled
// back / staged file discarded), injected by main so /api/update/check can truthfully tell the
// frontend how the last upgrade turned out.
var (
	bootStateMu sync.Mutex
	bootState   selfupdate.State
)

// SetBootUpdateState is called once by main at startup.
func SetBootUpdateState(st selfupdate.State) {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	bootState = st
}

func bootUpdateState() selfupdate.State {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	return bootState
}

const settingUpdateRepo = "update_repo"

// updateRepo returns the configured GitHub "owner/repo" release source,
// falling back to selfupdate.Repo ("feelmypain/sentry") when unset or invalid.
func (s *Server) updateRepo() string {
	if s.m == nil || s.m.pg == nil {
		return selfupdate.Repo
	}
	raw, ok, err := s.m.pg.GetSetting(settingUpdateRepo)
	if err != nil || !ok {
		return selfupdate.Repo
	}
	norm, err := selfupdate.NormalizeRepo(raw)
	if err != nil {
		return selfupdate.Repo
	}
	return norm
}

// releaseCache caches the latest-release lookup from GitHub.
//
// The top bar's "new version available" hint checks once per full page load, while the
// unauthenticated GitHub API allows 60 requests per IP per hour — without caching, opening a
// few tabs or refreshing a few times would burn the quota, and then a real update check would
// fail. When the user explicitly clicks "Check for updates", force bypasses the cache.
type releaseCache struct {
	mu   sync.Mutex
	repo string
	rel  *selfupdate.Release
	err  error
	at   time.Time
	// fetch / fetchRepo are injection points for tests only; nil means the real GitHub query.
	fetch     func(context.Context, *http.Client) (*selfupdate.Release, error)
	fetchRepo func(context.Context, *http.Client, string) (*selfupdate.Release, error)
}

const (
	releaseTTL = 30 * time.Minute
	// Failures are cached briefly too, otherwise every page load would sit through a timeout
	// while GitHub is unreachable; but the TTL is short so it self-heals soon after the network recovers.
	releaseErrTTL = 2 * time.Minute
	// Timeout for the lookup. NewClient's 30-minute timeout is meant for downloading the full package; a version check can't wait that long.
	releaseTimeout = 20 * time.Second
)

var relCache = &releaseCache{}

func (c *releaseCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.repo = ""
	c.rel = nil
	c.err = nil
	c.at = time.Time{}
}

// get returns the latest Release for the default repository, without touching the network on a cache hit.
func (c *releaseCache) get(ctx context.Context, client *http.Client, force bool) (*selfupdate.Release, error) {
	return c.getForRepo(ctx, client, selfupdate.Repo, force)
}

// getForRepo returns the latest Release for repo, without touching the network on a cache hit.
//
// The lock is held for the whole fetch: concurrent requests queue for the result of the same
// lookup instead of each hitting GitHub (multiple tabs checking right after page load is
// exactly when rate limiting is most likely).
func (c *releaseCache) getForRepo(ctx context.Context, client *http.Client, repo string, force bool) (*selfupdate.Release, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !force && c.repo == repo {
		ttl := releaseTTL
		if c.err != nil {
			ttl = releaseErrTTL
		}
		if !c.at.IsZero() && time.Since(c.at) < ttl {
			return c.rel, c.err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	var (
		rel *selfupdate.Release
		err error
	)
	switch {
	case c.fetchRepo != nil:
		rel, err = c.fetchRepo(ctx, client, repo)
	case c.fetch != nil:
		rel, err = c.fetch(ctx, client)
	default:
		rel, err = selfupdate.FetchLatestForRepo(ctx, client, repo)
	}
	// A cancelled request (user closed the tab) doesn't mean GitHub is broken; don't cache it,
	// or the next visitor would get a baffling "cancelled" error.
	if err != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return c.rel, err
	}
	c.repo, c.rel, c.err, c.at = repo, rel, err, time.Now()
	return rel, err
}

// updateProgress is one progress update pushed to the frontend.
type updateProgress struct {
	Phase   selfupdate.Phase `json:"phase"`
	Percent int              `json:"percent"` // only meaningful during download; -1 otherwise
	Message string           `json:"message"`
	Version string           `json:"version,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// updateHub holds the progress of an upgrade and broadcasts it to SSE subscribers.
//
// running doubles as a mutex: another POST /api/update/apply during an upgrade gets a 409,
// preventing two goroutines from writing the same sentry.new concurrently.
type updateHub struct {
	mu      sync.Mutex
	running bool
	cur     updateProgress
	subs    map[chan updateProgress]struct{}
}

var updHub = &updateHub{
	cur:  updateProgress{Phase: selfupdate.PhaseIdle, Percent: -1},
	subs: map[chan updateProgress]struct{}{},
}

// begin claims the upgrade slot; returns false if one is already in progress.
func (h *updateHub) begin(version string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		return false
	}
	h.running = true
	h.cur = updateProgress{Phase: selfupdate.PhaseDownload, Percent: 0, Message: "Preparing…", Version: version}
	h.fanout(h.cur)
	return true
}

// finish ends an upgrade. A nil err means staging succeeded and a restart is pending.
func (h *updateHub) finish(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running = false
	if err != nil {
		h.cur = updateProgress{Phase: selfupdate.PhaseFailed, Percent: -1, Message: "Update failed", Error: err.Error(), Version: h.cur.Version}
	} else {
		h.cur = updateProgress{Phase: selfupdate.PhaseStaged, Percent: 100, Message: "New version ready, restarting…", Version: h.cur.Version}
	}
	h.fanout(h.cur)
}

func (h *updateHub) publish(ph selfupdate.Phase, pct int, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cur = updateProgress{Phase: ph, Percent: pct, Message: msg, Version: h.cur.Version}
	h.fanout(h.cur)
}

// fanout must be called with h.mu held. Subscriber channels are buffered and dropped when full —
// progress is disposable transient info, and a stuck SSE connection must never block the upgrade itself.
func (h *updateHub) fanout(p updateProgress) {
	for ch := range h.subs {
		select {
		case ch <- p:
		default:
		}
	}
}

func (h *updateHub) snapshot() (updateProgress, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cur, h.running
}

func (h *updateHub) subscribe() (<-chan updateProgress, func()) {
	ch := make(chan updateProgress, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
			close(ch)
		})
	}
}

// updateCheck looks up the latest stable release on GitHub and compares it with the current version.
//
// The frontend also hits api.github.com directly (GitHub's CORS is *), but **this endpoint is
// authoritative**: the download is done by the backend, so an update is only possible if the
// backend can reach GitHub. It's common for the browser to connect while the server can't (the
// server is on an internal network, or the proxy is only configured in the browser); clicking
// update would then certainly fail, so it's better to report the error honestly at the check step.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion
	mode := "binary"
	if selfupdate.InDocker() {
		mode = "docker"
	}
	boot := bootUpdateState()
	repo := s.updateRepo()
	out := map[string]any{
		"current":      current,
		"mode":         mode,
		"os":           runtime.GOOS,
		"arch":         runtime.GOARCH,
		"has_backup":   selfupdate.HasBackup(),
		"repo":         repo,
		"default_repo": selfupdate.Repo,
		"boot_notice":  boot.Detail,
		"rolled_back":  boot.RolledBack,
	}

	// The top-bar hint uses the cache (default); clicking "Check for updates" sends force=1 to bypass it.
	force := r.URL.Query().Get("force") != ""
	client := selfupdate.NewClient(s.m.GlobalProxy())
	rel, err := relCache.getForRepo(r.Context(), client, repo, force)
	if err != nil {
		out["error"] = err.Error()
		writeJSON(w, 200, out)
		return
	}

	latest := rel.TagName
	out["latest"] = latest
	out["notes"] = rel.Body
	out["html_url"] = rel.HTMLURL
	if !rel.PublishedAt.IsZero() {
		out["published_at"] = rel.PublishedAt.Format(time.RFC3339)
	}

	asset := selfupdate.AssetName(latest, runtime.GOOS, runtime.GOARCH)
	out["asset"] = asset
	if a, ok := rel.FindAsset(asset); ok {
		out["asset_available"] = true
		out["size"] = a.Size
	} else {
		out["asset_available"] = false
	}

	cmp, comparable := selfupdate.CompareVersions(current, latest)
	out["comparable"] = comparable
	out["has_update"] = comparable && cmp < 0
	if !comparable {
		// Dev builds (dev / git describe with a suffix) have no comparable version. Allowing it
		// would only overwrite the locally debugged binary with a release, so updates are refused.
		out["reason"] = fmt.Sprintf("current version %q is not an official release; one-click update is disabled", current)
	}
	writeJSON(w, 200, out)
}

// updateApply downloads and stages the new version, then has the process exit so the supervisor script restarts it.
//
// Returns 202 immediately and does the real work on a background goroutine: the full download
// can take minutes and would be cut off by a reverse-proxy timeout if tied to the request.
// Progress is reported via /api/update/stream.
func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion

	// Use the cache: ensures we install exactly the version the user saw and confirmed in the UI.
	client := selfupdate.NewClient(s.m.GlobalProxy())
	rel, err := relCache.getForRepo(r.Context(), client, s.updateRepo(), false)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	cmp, comparable := selfupdate.CompareVersions(current, rel.TagName)
	if !comparable {
		writeErr(w, 400, fmt.Sprintf("current version %q is not an official release; one-click update is disabled", current))
		return
	}
	if cmp >= 0 {
		writeErr(w, 400, fmt.Sprintf("already on the latest version %s", current))
		return
	}
	if !updHub.begin(rel.TagName) {
		writeErr(w, 409, "an update is already in progress")
		return
	}

	go func() {
		// Deliberately use s.ctx rather than the request ctx: the request ends as soon as the
		// HTTP response returns, so a download tied to it would be cancelled immediately.
		err := selfupdate.Stage(s.ctx, client, rel, current, func(ph selfupdate.Phase, pct int, msg string) {
			updHub.publish(ph, pct, msg)
		})
		updHub.finish(err)
		if err != nil {
			log.Printf("[update] update failed: %v", err)
			return
		}
		log.Printf("[update] %s → %s staged; exiting shortly to complete the swap", current, rel.TagName)
		// Leave a moment to push the final progress update to the frontend before triggering exit.
		time.Sleep(1500 * time.Millisecond)
		requestRestart()
	}()

	writeJSON(w, 202, map[string]any{"ok": true, "target": rel.TagName})
}

// updateRollback actively reverts to the previous version (sentry.old, backed up before the swap).
func (s *Server) updateRollback(w http.ResponseWriter, r *http.Request) {
	if _, running := updHub.snapshot(); running {
		writeErr(w, 409, "an update is in progress; cannot roll back")
		return
	}
	if err := selfupdate.Rollback(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	log.Printf("[update] manually rolled back to the previous version; exiting shortly to complete the switch")
	writeJSON(w, 202, map[string]any{"ok": true})
	go func() {
		time.Sleep(500 * time.Millisecond)
		requestRestart()
	}()
}

// updateStream pushes update progress over SSE.
func (s *Server) updateStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := updHub.subscribe()
	defer unsub()

	send := func(p updateProgress) {
		b, _ := json.Marshal(p)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	// Send the current state first so a refreshed page immediately sees an in-progress upgrade.
	cur, _ := updHub.snapshot()
	send(cur)

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-ch:
			if !ok {
				return
			}
			send(p)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
