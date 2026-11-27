package server

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/skill"
)

const (
	agentCacheTTL    = 5 * time.Second
	agentMissTTL     = 1 * time.Second
	skillDirCacheTTL = 15 * time.Second
)

type agentCacheEntry struct {
	agent     *db.Agent
	expiresAt time.Time
}

type promptCacheEntry struct {
	prompt    string
	expiresAt time.Time
}

type dbAgentCache struct {
	gen     uint64
	agents  map[string]agentCacheEntry
	prompts map[int64]promptCacheEntry
}

type agentCacheStore struct {
	mu  sync.RWMutex
	dbs map[*db.DB]*dbAgentCache
	now func() time.Time
}

func newAgentCacheStore(now func() time.Time) *agentCacheStore {
	if now == nil {
		now = time.Now
	}
	return &agentCacheStore{
		dbs: map[*db.DB]*dbAgentCache{},
		now: now,
	}
}

func cloneAgent(a *db.Agent) *db.Agent {
	if a == nil {
		return nil
	}
	cp := *a
	if a.LLMProfileID != nil {
		v := *a.LLMProfileID
		cp.LLMProfileID = &v
	}
	return &cp
}

func (s *agentCacheStore) getAgent(pg *db.DB, key string, fetch func(string) (*db.Agent, error)) (*db.Agent, error) {
	if pg == nil {
		return nil, nil
	}
	now := s.now()
	s.mu.RLock()
	var gen uint64
	if c := s.dbs[pg]; c != nil {
		gen = c.gen
		if e, ok := c.agents[key]; ok && now.Before(e.expiresAt) {
			cp := cloneAgent(e.agent)
			s.mu.RUnlock()
			return cp, nil
		}
	}
	s.mu.RUnlock()

	a, err := fetch(key)
	if err != nil {
		// Never cache DB errors so transient failures recover immediately.
		return nil, err
	}
	ttl := agentCacheTTL
	if a == nil {
		ttl = agentMissTTL
	}
	stored := cloneAgent(a)
	exp := s.now().Add(ttl)

	s.mu.Lock()
	c := s.dbs[pg]
	if c == nil {
		c = &dbAgentCache{
			agents:  map[string]agentCacheEntry{},
			prompts: map[int64]promptCacheEntry{},
		}
		s.dbs[pg] = c
	}
	// Only populate if no invalidation occurred while the fetch was in flight.
	if c.gen == gen {
		c.agents[key] = agentCacheEntry{agent: stored, expiresAt: exp}
	}
	s.mu.Unlock()
	return cloneAgent(stored), nil
}

func (s *agentCacheStore) getPrompt(pg *db.DB, agentID int64, fetch func(int64) (string, error)) (string, error) {
	if pg == nil {
		return "", nil
	}
	now := s.now()
	s.mu.RLock()
	var gen uint64
	if c := s.dbs[pg]; c != nil {
		gen = c.gen
		if e, ok := c.prompts[agentID]; ok && now.Before(e.expiresAt) {
			p := e.prompt
			s.mu.RUnlock()
			return p, nil
		}
	}
	s.mu.RUnlock()

	prompt, err := fetch(agentID)
	if err != nil {
		return "", err
	}
	exp := s.now().Add(agentCacheTTL)

	s.mu.Lock()
	c := s.dbs[pg]
	if c == nil {
		c = &dbAgentCache{
			agents:  map[string]agentCacheEntry{},
			prompts: map[int64]promptCacheEntry{},
		}
		s.dbs[pg] = c
	}
	if c.gen == gen {
		c.prompts[agentID] = promptCacheEntry{prompt: prompt, expiresAt: exp}
	}
	s.mu.Unlock()
	return prompt, nil
}

func (s *agentCacheStore) invalidate(pg *db.DB, key string) {
	if pg == nil {
		return
	}
	s.mu.Lock()
	c := s.dbs[pg]
	if c == nil {
		c = &dbAgentCache{
			agents:  map[string]agentCacheEntry{},
			prompts: map[int64]promptCacheEntry{},
		}
		s.dbs[pg] = c
	}
	c.gen++
	if key == "" {
		clear(c.agents)
	} else {
		delete(c.agents, key)
	}
	clear(c.prompts)
	s.mu.Unlock()
}

var defaultAgentCache = newAgentCacheStore(nil)

// cachedAgentByKey returns a defensive shallow copy of the agent row for key,
// backed by a per-*db.DB 5s TTL cache with explicit write invalidation.
func cachedAgentByKey(pg *db.DB, key string) (*db.Agent, error) {
	if pg == nil {
		return nil, nil
	}
	return defaultAgentCache.getAgent(pg, key, pg.GetAgentByKey)
}

// cachedCurrentPrompt returns the agent's current prompt template, backed by
// the per-*db.DB 5s TTL cache with explicit write invalidation.
func cachedCurrentPrompt(pg *db.DB, agentID int64) (string, error) {
	if pg == nil {
		return "", nil
	}
	return defaultAgentCache.getPrompt(pg, agentID, pg.CurrentPrompt)
}

// invalidateAgentCache evicts key (or all agent keys for pg when key == "")
// and clears cached prompt entries for pg.
func invalidateAgentCache(pg *db.DB, key string) {
	if pg == nil {
		return
	}
	defaultAgentCache.invalidate(pg, key)
}

// ---------- skill directory cache ----------

type skillDirCacheEntry struct {
	skills    []skill.Skill
	expiresAt time.Time
}

type skillDirCacheStore struct {
	mu        sync.RWMutex
	dirs      map[string]skillDirCacheEntry
	gen       map[string]uint64
	globalGen uint64
	now       func() time.Time
}

func newSkillDirCacheStore(now func() time.Time) *skillDirCacheStore {
	if now == nil {
		now = time.Now
	}
	return &skillDirCacheStore{
		dirs: map[string]skillDirCacheEntry{},
		gen:  map[string]uint64{},
		now:  now,
	}
}

func cloneSkills(in []skill.Skill) []skill.Skill {
	if len(in) == 0 {
		return nil
	}
	out := make([]skill.Skill, len(in))
	for i, s := range in {
		if len(s.MCPs) > 0 {
			s.MCPs = append([]string(nil), s.MCPs...)
		}
		out[i] = s
	}
	return out
}

func normalizeSkillDir(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func (s *skillDirCacheStore) load(skillDir string, loader func(string) (*skill.Registry, error)) ([]skill.Skill, error) {
	key := normalizeSkillDir(skillDir)
	now := s.now()

	s.mu.RLock()
	dirGen := s.gen[key]
	globGen := s.globalGen
	if e, ok := s.dirs[key]; ok && now.Before(e.expiresAt) {
		out := cloneSkills(e.skills)
		s.mu.RUnlock()
		return out, nil
	}
	s.mu.RUnlock()

	reg, err := loader(skillDir)
	if err != nil {
		return nil, err
	}
	var list []skill.Skill
	if reg != nil {
		list = cloneSkills(reg.List())
	}
	exp := s.now().Add(skillDirCacheTTL)

	s.mu.Lock()
	if s.globalGen == globGen && s.gen[key] == dirGen {
		s.dirs[key] = skillDirCacheEntry{skills: list, expiresAt: exp}
	}
	s.mu.Unlock()
	return cloneSkills(list), nil
}

func (s *skillDirCacheStore) invalidate(skillDir string) {
	s.mu.Lock()
	if skillDir == "" {
		clear(s.dirs)
		s.globalGen++
	} else {
		key := normalizeSkillDir(skillDir)
		delete(s.dirs, key)
		s.gen[key]++
	}
	s.mu.Unlock()
}

var defaultSkillDirCache = newSkillDirCacheStore(nil)

// cachedLoadSkillDir loads skills from skillDir with a 15s TTL snapshot cache.
// Returns a fresh slice copy so callers can build isolated skill.Registry instances
// with per-run OnInvoke closures.
func cachedLoadSkillDir(skillDir string) ([]skill.Skill, error) {
	return defaultSkillDirCache.load(skillDir, loadSkillsConfined)
}

// invalidateSkillDirCache clears the cached skill snapshot for skillDir
// (or all directories when skillDir == "").
func invalidateSkillDirCache(skillDir string) {
	defaultSkillDirCache.invalidate(skillDir)
}
