// Package egress implements the Target Noise Governor for platform-owned HTTP
// requests and paced proxy connections. A noise profile (SENTRY_NOISE_PROFILE
// or SetProfile at runtime) controls per-host rate limiting, jitter, per-host
// and global concurrency caps, 429/503 backoff with bounded Retry-After,
// optional SENTRY_TARGET_USER_AGENT injection, and short GET deduplication
// caching. The default profile, ProfileOff, is a strict zero-overhead
// passthrough.
package egress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Profile identifies a Target Noise Governor pacing preset.
type Profile string

const (
	ProfileOff        Profile = "off"
	ProfileQuiet      Profile = "quiet"
	ProfileBalanced   Profile = "balanced"
	ProfileAggressive Profile = "aggressive"
)

// ProfileLimits describes the effective limits for a noise profile.
type ProfileLimits struct {
	Name              Profile `json:"profile"`
	RPSPerHost        float64 `json:"rps_per_host"`
	BurstPerHost      int     `json:"burst_per_host"`
	MaxInFlightHost   int     `json:"max_in_flight_per_host"`
	MaxInFlightGlobal int     `json:"max_in_flight_global"`
	JitterMinMs       int     `json:"jitter_min_ms"`
	JitterMaxMs       int     `json:"jitter_max_ms"`
}

// HostStats reports runtime noise counters for one target host.
type HostStats struct {
	Host         string `json:"host"`
	Requests     int64  `json:"requests"`
	Paced        int64  `json:"paced"`
	CacheHits    int64  `json:"cache_hits"`
	Backoffs     int64  `json:"backoffs"`
	InFlight     int64  `json:"in_flight"`
	BackoffUntil string `json:"backoff_until,omitempty"`
}

// Snapshot is a point-in-time view of the active noise governor.
type Snapshot struct {
	Profile   Profile       `json:"profile"`
	Limits    ProfileLimits `json:"limits"`
	UserAgent string        `json:"user_agent,omitempty"`
	Hosts     []HostStats   `json:"hosts"`
}

const (
	defaultCacheTTL        = 15 * time.Second
	defaultMaxCacheBytes   = 512 << 10 // 512 KiB
	defaultMaxCacheEntries = 256
)

// ValidProfile validates and normalizes a profile name (case-insensitive, trimmed).
func ValidProfile(s string) (Profile, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(ProfileOff):
		return ProfileOff, true
	case string(ProfileQuiet):
		return ProfileQuiet, true
	case string(ProfileBalanced):
		return ProfileBalanced, true
	case string(ProfileAggressive):
		return ProfileAggressive, true
	default:
		return "", false
	}
}

// LimitsFor returns the configured pacing limits for profile p.
// ProfileOff (and unknown values) yield zero limits representing unlimited passthrough.
func LimitsFor(p Profile) ProfileLimits {
	switch p {
	case ProfileQuiet:
		return ProfileLimits{
			Name:              ProfileQuiet,
			RPSPerHost:        0.5,
			BurstPerHost:      2,
			MaxInFlightHost:   1,
			MaxInFlightGlobal: 4,
			JitterMinMs:       400,
			JitterMaxMs:       1200,
		}
	case ProfileBalanced:
		return ProfileLimits{
			Name:              ProfileBalanced,
			RPSPerHost:        3,
			BurstPerHost:      6,
			MaxInFlightHost:   3,
			MaxInFlightGlobal: 12,
			JitterMinMs:       80,
			JitterMaxMs:       250,
		}
	case ProfileAggressive:
		return ProfileLimits{
			Name:              ProfileAggressive,
			RPSPerHost:        15,
			BurstPerHost:      20,
			MaxInFlightHost:   8,
			MaxInFlightGlobal: 32,
			JitterMinMs:       10,
			JitterMaxMs:       40,
		}
	default:
		return ProfileLimits{Name: ProfileOff}
	}
}

type retryPolicy struct {
	maxRetries  int
	baseBackoff time.Duration
	maxBackoff  time.Duration
}

func retryPolicyFor(p Profile) retryPolicy {
	switch p {
	case ProfileQuiet:
		return retryPolicy{maxRetries: 2, baseBackoff: 2 * time.Second, maxBackoff: 60 * time.Second}
	case ProfileBalanced:
		return retryPolicy{maxRetries: 2, baseBackoff: time.Second, maxBackoff: 30 * time.Second}
	case ProfileAggressive:
		return retryPolicy{maxRetries: 1, baseBackoff: 500 * time.Millisecond, maxBackoff: 10 * time.Second}
	default:
		return retryPolicy{}
	}
}

func readEnvProfile() Profile {
	raw := strings.TrimSpace(os.Getenv("SENTRY_NOISE_PROFILE"))
	if raw == "" {
		return ProfileOff
	}
	if p, ok := ValidProfile(raw); ok {
		return p
	}
	log.Printf("[egress] SENTRY_NOISE_PROFILE=%q is invalid (want off, quiet, balanced, or aggressive); using off", raw)
	return ProfileOff
}

func readEnvUserAgent() string {
	ua := strings.TrimSpace(os.Getenv("SENTRY_TARGET_USER_AGENT"))
	if ua == "" {
		return ""
	}
	if strings.ContainsFunc(ua, unicode.IsControl) {
		log.Printf("[egress] SENTRY_TARGET_USER_AGENT contains control characters; ignoring")
		return ""
	}
	return ua
}

type govState struct {
	profile         Profile
	limits          ProfileLimits
	userAgent       string
	cacheTTL        time.Duration
	maxCacheBytes   int
	maxCacheEntries int
	retry           retryPolicy
	globalSem       chan struct{}

	mu    sync.Mutex
	hosts map[string]*hostState
	cache map[string]*cacheEntry
}

type hostState struct {
	sem          chan struct{}
	tokens       float64
	lastRefill   time.Time
	backoffUntil time.Time
	requests     int64
	paced        int64
	cacheHits    int64
	backoffs     int64
	inFlight     int64
}

type cacheEntry struct {
	status     string
	statusCode int
	proto      string
	protoMajor int
	protoMinor int
	header     http.Header
	body       []byte
	expiresAt  time.Time
}

func (e *cacheEntry) responseFor(req *http.Request) *http.Response {
	return &http.Response{
		Status:        e.status,
		StatusCode:    e.statusCode,
		Proto:         e.proto,
		ProtoMajor:    e.protoMajor,
		ProtoMinor:    e.protoMinor,
		Header:        e.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(e.body)),
		ContentLength: int64(len(e.body)),
		Request:       req,
	}
}

func newGovState(p Profile, limits ProfileLimits, userAgent string, rp retryPolicy, cacheTTL time.Duration, maxCacheBytes int) *govState {
	if p == ProfileOff {
		return &govState{
			profile: ProfileOff,
			limits:  LimitsFor(ProfileOff),
		}
	}
	if cacheTTL <= 0 {
		cacheTTL = defaultCacheTTL
	}
	if maxCacheBytes <= 0 {
		maxCacheBytes = defaultMaxCacheBytes
	}
	globalCap := limits.MaxInFlightGlobal
	if globalCap < 1 {
		globalCap = 1
	}
	return &govState{
		profile:         p,
		limits:          limits,
		userAgent:       userAgent,
		cacheTTL:        cacheTTL,
		maxCacheBytes:   maxCacheBytes,
		maxCacheEntries: defaultMaxCacheEntries,
		retry:           rp,
		globalSem:       make(chan struct{}, globalCap),
		hosts:           make(map[string]*hostState),
		cache:           make(map[string]*cacheEntry),
	}
}

func (s *govState) hostLocked(host string, now time.Time) *hostState {
	h := s.hosts[host]
	if h == nil {
		hostCap := s.limits.MaxInFlightHost
		if hostCap < 1 {
			hostCap = 1
		}
		burst := s.limits.BurstPerHost
		if burst < 1 {
			burst = 1
		}
		h = &hostState{
			sem:        make(chan struct{}, hostCap),
			tokens:     float64(burst),
			lastRefill: now,
		}
		s.hosts[host] = h
	}
	return h
}

// Governor enforces target noise profiles across governed HTTP clients and paced
// proxy connections. Replacing the active profile swaps internal state atomically
// so requests already in flight always release slots on the state they acquired.
type Governor struct {
	state atomic.Pointer[govState]
	nowFn func() time.Time
}

func newGovernor(p Profile, limits ProfileLimits, userAgent string, rp retryPolicy, cacheTTL time.Duration, maxCacheBytes int) *Governor {
	g := &Governor{nowFn: time.Now}
	g.state.Store(newGovState(p, limits, userAgent, rp, cacheTTL, maxCacheBytes))
	return g
}

func (g *Governor) now() time.Time {
	if g.nowFn != nil {
		return g.nowFn()
	}
	return time.Now()
}

func (g *Governor) loadState() *govState {
	if st := g.state.Load(); st != nil {
		return st
	}
	return newGovState(ProfileOff, LimitsFor(ProfileOff), "", retryPolicy{}, 0, 0)
}

var (
	defaultGov  *Governor
	defaultOnce sync.Once
)

// Default returns the process-wide Target Noise Governor, initialized lazily
// from SENTRY_NOISE_PROFILE (default "off") and SENTRY_TARGET_USER_AGENT.
func Default() *Governor {
	defaultOnce.Do(func() {
		p := readEnvProfile()
		ua := ""
		if p != ProfileOff {
			ua = readEnvUserAgent()
		}
		defaultGov = newGovernor(p, LimitsFor(p), ua, retryPolicyFor(p), defaultCacheTTL, defaultMaxCacheBytes)
	})
	return defaultGov
}

// CurrentProfile returns the active profile of the default governor.
func CurrentProfile() Profile { return Default().Profile() }

// SetProfile updates the active profile of the default governor.
func SetProfile(p Profile) error { return Default().SetProfile(p) }

// CurrentSnapshot returns a point-in-time snapshot of the default governor.
func CurrentSnapshot() Snapshot { return Default().Snapshot() }

// ResetStats clears all per-host counters and cached responses on the default governor.
func ResetStats() { Default().ResetStats() }

// Do executes req through client under the default governor's active profile.
func Do(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	return Default().Do(ctx, client, req)
}

// Profile returns the governor's active profile.
func (g *Governor) Profile() Profile {
	return g.loadState().profile
}

// SetProfile validates and activates profile p, resetting pacing buckets and cache.
func (g *Governor) SetProfile(p Profile) error {
	norm, ok := ValidProfile(string(p))
	if !ok {
		return fmt.Errorf("egress: invalid noise profile %q (want off, quiet, balanced, or aggressive)", p)
	}
	ua := ""
	if norm != ProfileOff {
		ua = readEnvUserAgent()
	}
	g.state.Store(newGovState(norm, LimitsFor(norm), ua, retryPolicyFor(norm), defaultCacheTTL, defaultMaxCacheBytes))
	return nil
}

// ResetStats clears per-host statistics, backoff state, and cached GET responses
// while keeping the current profile and limits active.
func (g *Governor) ResetStats() {
	cur := g.loadState()
	g.state.Store(newGovState(cur.profile, cur.limits, cur.userAgent, cur.retry, cur.cacheTTL, cur.maxCacheBytes))
}

// Snapshot returns the current profile, limits, optional User-Agent, and sorted
// per-host statistics.
func (g *Governor) Snapshot() Snapshot {
	st := g.loadState()
	snap := Snapshot{
		Profile:   st.profile,
		Limits:    st.limits,
		UserAgent: st.userAgent,
		Hosts:     []HostStats{},
	}
	if st.profile == ProfileOff {
		return snap
	}
	now := g.now()
	st.mu.Lock()
	hosts := make([]HostStats, 0, len(st.hosts))
	for host, h := range st.hosts {
		if h.requests == 0 && h.paced == 0 && h.cacheHits == 0 && h.backoffs == 0 && h.inFlight == 0 {
			continue
		}
		hs := HostStats{
			Host:      host,
			Requests:  h.requests,
			Paced:     h.paced,
			CacheHits: h.cacheHits,
			Backoffs:  h.backoffs,
			InFlight:  h.inFlight,
		}
		if h.backoffUntil.After(now) {
			hs.BackoffUntil = h.backoffUntil.UTC().Format(time.RFC3339)
		}
		hosts = append(hosts, hs)
	}
	st.mu.Unlock()
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	snap.Hosts = hosts
	return snap
}

// Do executes req using client under g's active noise profile.
// When ProfileOff is active, it performs a strict zero-overhead passthrough
// without mutating User-Agent, caching, or tracking stats.
func (g *Governor) Do(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("egress: nil request")
	}
	if client == nil {
		client = http.DefaultClient
	}
	st := g.loadState()
	if st.profile == ProfileOff {
		if ctx != nil && ctx != req.Context() {
			req = req.WithContext(ctx)
		}
		return client.Do(req)
	}
	if ctx == nil {
		ctx = req.Context()
	}

	outReq := req
	if st.userAgent != "" && req.Header.Get("User-Agent") == "" {
		outReq = req.Clone(ctx)
		outReq.Header.Set("User-Agent", st.userAgent)
	} else if ctx != req.Context() {
		outReq = req.WithContext(ctx)
	}

	host := hostFromRequest(outReq)
	cacheable := isCacheableRequest(outReq)
	var cKey string
	if cacheable {
		cKey = cacheKey(outReq)
		if resp := g.lookupCache(st, host, cKey, outReq); resp != nil {
			return resp, nil
		}
	}

	idempotent := outReq.Method == http.MethodGet || outReq.Method == http.MethodHead || outReq.Method == http.MethodOptions
	bodiless := outReq.Body == nil || outReq.Body == http.NoBody

	for attempt := 0; ; attempt++ {
		releaseSlot, err := g.acquireSlot(ctx, st, host)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(outReq)
		if err != nil {
			releaseSlot()
			return nil, err
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			retryable := g.recordBackoff(st, host, resp.StatusCode, resp.Header.Get("Retry-After"), attempt)
			if retryable && idempotent && bodiless && attempt < st.retry.maxRetries {
				if resp.Body != nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
					_ = resp.Body.Close()
				}
				releaseSlot()
				continue
			}
			return wrapReleaseBody(resp, releaseSlot), nil
		}

		if cacheable && resp.StatusCode == http.StatusOK && resp.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(st.maxCacheBytes)+1))
			if readErr == nil && len(body) <= st.maxCacheBytes {
				_ = resp.Body.Close()
				releaseSlot()
				entry := &cacheEntry{
					status:     resp.Status,
					statusCode: resp.StatusCode,
					proto:      resp.Proto,
					protoMajor: resp.ProtoMajor,
					protoMinor: resp.ProtoMinor,
					header:     resp.Header.Clone(),
					body:       body,
					expiresAt:  g.now().Add(st.cacheTTL),
				}
				g.storeCache(st, cKey, entry)
				return entry.responseFor(outReq), nil
			}
			// Response exceeded cache cap or hit a read error; stream full body to caller.
			orig := resp.Body
			resp.Body = &releaseBody{
				ReadCloser: combinedReadCloser{
					Reader: io.MultiReader(bytes.NewReader(body), orig),
					Closer: orig,
				},
				release: releaseSlot,
			}
			return resp, nil
		}

		return wrapReleaseBody(resp, releaseSlot), nil
	}
}

func isCacheableRequest(req *http.Request) bool {
	if req.Method != http.MethodGet {
		return false
	}
	if req.Body != nil && req.Body != http.NoBody {
		return false
	}
	if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		return false
	}
	return true
}

func cacheKey(req *http.Request) string {
	var b strings.Builder
	b.WriteString(req.URL.String())
	if len(req.Header) > 0 {
		keys := make([]string, 0, len(req.Header))
		for k := range req.Header {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteByte('\x00')
			b.WriteString(k)
			b.WriteByte('=')
			for i, v := range req.Header[k] {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(v)
			}
		}
	}
	return b.String()
}

func (g *Governor) lookupCache(st *govState, host, key string, req *http.Request) *http.Response {
	now := g.now()
	st.mu.Lock()
	defer st.mu.Unlock()
	entry := st.cache[key]
	if entry == nil {
		return nil
	}
	if !now.Before(entry.expiresAt) {
		delete(st.cache, key)
		return nil
	}
	h := st.hostLocked(host, now)
	h.requests++
	h.cacheHits++
	return entry.responseFor(req)
}

func (g *Governor) storeCache(st *govState, key string, entry *cacheEntry) {
	now := g.now()
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, e := range st.cache {
		if !now.Before(e.expiresAt) {
			delete(st.cache, k)
		}
	}
	if len(st.cache) >= st.maxCacheEntries {
		var oldestKey string
		var oldestExp time.Time
		for k, e := range st.cache {
			if oldestKey == "" || e.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = e.expiresAt
			}
		}
		if oldestKey != "" {
			delete(st.cache, oldestKey)
		}
	}
	st.cache[key] = entry
}

// parseRetryAfter parses an HTTP Retry-After value (delta-seconds or HTTP-date)
// without risking int64/time.Duration overflow on huge second counts.
// ok is true when Retry-After parsed within maxDelay; overCap is true when a
// valid Retry-After exceeded maxDelay (marking the request non-retryable).
func parseRetryAfter(raw string, now time.Time, maxDelay time.Duration) (delay time.Duration, ok bool, overCap bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, false, false
	}
	if maxDelay < 0 {
		maxDelay = 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0, false, false
		}
		maxSec := int64(maxDelay / time.Second)
		if n > maxSec {
			return maxDelay, false, true
		}
		d := time.Duration(n) * time.Second
		if d > maxDelay {
			return maxDelay, false, true
		}
		return d, true, false
	} else if errors.Is(err, strconv.ErrRange) {
		if !strings.HasPrefix(v, "-") {
			return maxDelay, false, true
		}
		return 0, false, false
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d <= 0 {
			return 0, true, false
		}
		if d > maxDelay {
			return maxDelay, false, true
		}
		return d, true, false
	}
	return 0, false, false
}

func (g *Governor) recordBackoff(st *govState, host string, statusCode int, retryAfter string, attempt int) (retryable bool) {
	if statusCode != http.StatusTooManyRequests && statusCode != http.StatusServiceUnavailable {
		return false
	}
	now := g.now()
	delay, ok, overCap := parseRetryAfter(retryAfter, now, st.retry.maxBackoff)
	switch {
	case overCap:
		retryable = false
	case ok:
		retryable = true
	default:
		shift := attempt
		if shift < 0 {
			shift = 0
		} else if shift > 10 {
			shift = 10
		}
		delay = st.retry.baseBackoff << shift
		if delay <= 0 || delay > st.retry.maxBackoff {
			delay = st.retry.maxBackoff
		}
		retryable = true
	}

	st.mu.Lock()
	h := st.hostLocked(host, now)
	h.backoffs++
	if delay > 0 {
		if until := now.Add(delay); until.After(h.backoffUntil) {
			h.backoffUntil = until
		}
	}
	st.mu.Unlock()
	return retryable
}

func wrapReleaseBody(resp *http.Response, release func()) *http.Response {
	if resp == nil || resp.Body == nil {
		release()
		return resp
	}
	resp.Body = &releaseBody{ReadCloser: resp.Body, release: release}
	return resp
}

type combinedReadCloser struct {
	io.Reader
	io.Closer
}

type releaseBody struct {
	io.ReadCloser
	release func()
}

func (b *releaseBody) Close() error {
	err := b.ReadCloser.Close()
	b.release()
	return err
}
