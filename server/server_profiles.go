package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/feelmypain/sentry/agent"
	"github.com/feelmypain/sentry/db"
	"github.com/Autumn-27/norma/llm"
)

// ---------- llm profiles ----------

func (s *Server) pgListProfiles(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ps, err := pg.ListProfiles()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"profiles": llmProfileDTOs(ps)})
}

func decodeSaveProfileBody(r *http.Request) (db.LLMProfile, error) {
	// APIKey has json:"-" on db.LLMProfile so it is never leaked to the UI on
	// read; accept it here via a sibling field for create/update. Streaming is a
	// *bool shadowing the embedded json:"streaming": an absent field must default
	// to streaming (true), which a plain bool zero value (false = non-streaming)
	// would get wrong — legacy/partial clients that never send it stay streaming.
	var body struct {
		db.LLMProfile
		APIKey                 string   `json:"api_key"`
		Streaming              *bool    `json:"streaming"`
		InputCostPerMTok       *float64 `json:"input_cost_per_mtok"`
		OutputCostPerMTok      *float64 `json:"output_cost_per_mtok"`
		CachedInputCostPerMTok *float64 `json:"cached_input_cost_per_mtok"`
		ZeroCost               *bool    `json:"zero_cost"`
	}
	if err := decode(r, &body); err != nil {
		return db.LLMProfile{}, err
	}
	p := body.LLMProfile
	p.APIKey = body.APIKey
	p.Streaming = body.Streaming == nil || *body.Streaming
	if body.InputCostPerMTok != nil {
		p.InputCostPerMTok = max(*body.InputCostPerMTok, 0)
	}
	if body.OutputCostPerMTok != nil {
		p.OutputCostPerMTok = max(*body.OutputCostPerMTok, 0)
	}
	if body.CachedInputCostPerMTok != nil {
		p.CachedInputCostPerMTok = max(*body.CachedInputCostPerMTok, 0)
	}
	if body.ZeroCost != nil {
		p.ZeroCost = *body.ZeroCost
	}
	// Output limit: negative values are meaningless, so clamp to zero (= don't send the field). The field-name switch only
	// matters for Chat Completions — anthropic and openai-responses each hard-code their field name, so storing it would
	// only mislead later readers; clear it for any non-openai format. Unknown values are cleared too, so the DB CHECK error never reaches the user.
	if p.MaxTokens < 0 {
		p.MaxTokens = 0
	}
	if p.Format != "openai" || p.MaxTokensField != llm.MaxTokensFieldCompletion {
		p.MaxTokensField = ""
	}
	return p, nil
}

func (s *Server) pgSaveProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	p, err := decodeSaveProfileBody(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	id, err := pg.SaveProfile(&p)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Editing a profile rebuilds any task pinned to it on its next round. Reapply
	// the active profile too: the global fallback and explicit task chains must
	// repopulate the same provider-cache entry and therefore share one limiter.
	s.invalidateProfileAgents()
	// Hot-apply. Not just when the ACTIVE profile changed: with failover on, any
	// profile's key/model/priority/pool_exclude edit reshapes the chain, so the
	// engine's provider has to be rebuilt either way.
	s.reapplyActiveProfile()
	writeJSON(w, 200, map[string]any{"id": id})
}

// pgGetLLMRetryPolicy returns the global retry policy (attempt count + interval for each of the five layers). Never configured → all zeros,
// which the frontend shows as "default".
func (s *Server) pgGetLLMRetryPolicy(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	writeJSON(w, 200, pg.LLMRetryPolicy())
}

// pgSaveLLMRetryPolicy saves the global retry policy. The three "per-endpoint" layers (connect / empty response / same-provider
// safety window) are provider build or call parameters, so after a change the cached providers must be
// rebuilt; circuit-breaker parameters are pushed straight to the process-wide Registry.
func (s *Server) pgSaveLLMRetryPolicy(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var pol db.LLMRetryPolicy
	if err := decode(r, &pol); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetLLMRetryPolicy(pol); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.applyRetryPolicy()
	s.invalidateProfileAgents()
	s.reapplyActiveProfile()
	writeJSON(w, 200, pg.LLMRetryPolicy())
}

func (s *Server) pgDeleteProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	if err := pg.DeleteProfileContext(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, db.ErrActiveLLMProfileDelete):
			writeErr(w, 409, "the active LLM config cannot be deleted; activate another config first")
		case errors.Is(err, db.ErrLLMProfileReferencesChanged):
			writeErr(w, 409, "LLM config is being modified by a task or session; please retry")
		case errors.Is(err, context.DeadlineExceeded):
			writeErr(w, 409, "timed out waiting for LLM config references to be released; please retry")
		case errors.Is(err, db.ErrLLMProfileNotFound):
			writeErr(w, 404, err.Error())
		default:
			writeErr(w, 500, err.Error())
		}
		return
	}
	invalidateAgentCache(pg, "") // FK ON DELETE SET NULL may clear agents.llm_profile_id
	s.invalidateProfileAgents()  // drop cached agents for the removed profile
	s.llmHealth.Reset(id)        // its breaker state is meaningless now (row is FK-cascaded away)
	s.restoreTasksAfterProfileDelete(pg)
	// Cache invalidation also removed the active profile's shared provider entry.
	// Reapply after task-state sync so the wake-up observes the post-delete chain.
	s.reapplyActiveProfile()
	writeJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) restoreTasksAfterProfileDelete(pg *db.DB) {
	for _, task := range s.m.List() {
		if taskID, err := strconv.ParseInt(task.ID, 10, 64); err == nil {
			if pt, err := pg.GetTask(taskID); err == nil && pt != nil {
				s.syncTaskLLMState(pt)
				// Deleting the active entry may advance the task to a ready successor,
				// or clear the explicit chain and restore its Agent/global fallback.
				// Resume only intents that were blocked by the exhausted chain; a
				// paused task remains paused and terminal tasks remain immutable.
				if !isTerminalStatus(task.lifecycleSnapshot().Status) && s.taskRuntimeAvailable(task, "planner", "worker") {
					if _, reopenErr := task.Store.ReopenIntentsByBlockedReason(db.IntentBlockedLLMQuota); reopenErr != nil {
						log.Printf("[llm-profile] task %s reopen quota-blocked intents after profile delete: %v", task.ID, reopenErr)
					}
				}
				task.Notify()
			}
		}
	}
}

func (s *Server) pgActivateProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		ID int64 `json:"id"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetActiveProfile(body.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.invalidateProfileAgents() // active change may affect pinned-task fallbacks
	s.reapplyActiveProfile()    // switch the running engine to the newly activated profile
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgLLMPoolStatus reports the failover switches, the resolved chain order
// and every profile's circuit-breaker state — what the LLM page renders as the
// "failover order" strip and the per-card health badges.
func (s *Server) pgLLMPoolStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	writeJSON(w, 200, s.llmPoolStatus())
}

// pgLLMPoolReset clears a tripped profile's circuit breaker so the next call
// tries it again immediately ("Recover now"). id=0 clears every profile.
func (s *Server) pgLLMPoolReset(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		ID int64 `json:"id"` // 0 / omitted = all
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if body.ID > 0 {
		s.llmHealth.Reset(body.ID)
	} else {
		for id := range s.llmHealth.Snapshot() {
			s.llmHealth.Reset(id)
		}
	}
	writeJSON(w, 200, s.llmPoolStatus())
}

// pgListModels fetches available models from the provider's API endpoint.
// Supports OpenAI-format (GET /models), Anthropic-format (GET /v1/models), and
// Ollama (keyless OpenAI-compatible GET /v1/models on the local server); for
// Anthropic-compatible third parties (e.g. DeepSeek) whose model list lives only on
// the OpenAI path, it falls back to the OpenAI endpoint at the stripped root.
func (s *Server) pgListModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider  string `json:"provider"` // "openai" | "openai-responses" | "anthropic" | "ollama"
		BaseURL   string `json:"base_url"`
		APIKey    string `json:"api_key"`
		Proxy     string `json:"proxy"`
		ProfileID *int64 `json:"profile_id"` // fallback: use stored key from this profile
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Resolve API key: form input > profile stored key (only when provider & base_url match).
	apiKey := strings.TrimSpace(req.APIKey)
	withheld := false
	if apiKey == "" && req.ProfileID != nil && s.m != nil && s.m.pg != nil {
		if p, err := s.m.pg.ProfileByID(*req.ProfileID); err == nil && p != nil {
			if sameLLMEndpoint(req.Provider, req.BaseURL, p.Format, p.BaseURL) {
				apiKey = p.APIKey
			} else if p.APIKey != "" {
				withheld = true
			}
		}
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if apiKey == "" && provider != agent.FormatOllama {
		msg := "no API key provided"
		if withheld {
			msg = "no API key provided: the saved key is only sent to the endpoint it was saved for; enter the key to list models from a different base URL or provider"
		}
		writeJSON(w, 200, map[string]any{"ok": false, "error": msg})
		return
	}

	rawBaseURL := strings.TrimSpace(req.BaseURL)
	baseURL := strings.TrimRight(rawBaseURL, "/")
	defaultOllama := provider == agent.FormatOllama && (rawBaseURL == "" || agent.NormalizeOllamaBaseURL(rawBaseURL) == agent.DefaultOllamaBaseURL)

	type candidate struct {
		url string
		hdr http.Header
	}
	bearerHdr := func() http.Header {
		h := http.Header{}
		h.Set("Authorization", "Bearer "+apiKey)
		return h
	}
	anthropicHdr := func() http.Header {
		h := http.Header{}
		h.Set("x-api-key", apiKey)
		h.Set("anthropic-version", "2023-06-01")
		return h
	}

	var candidates []candidate
	switch provider {
	case "openai", "openai-responses":
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		b := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(baseURL, "/chat/completions"), "/responses"), "/")
		candidates = append(candidates, candidate{b + "/models", bearerHdr()})
	case agent.FormatOllama:
		b := agent.NormalizeOllamaBaseURL(rawBaseURL)
		hdr := http.Header{}
		if apiKey != "" {
			hdr.Set("Authorization", "Bearer "+apiKey)
		}
		candidates = append(candidates, candidate{strings.TrimRight(b, "/") + "/models", hdr})
	default: // anthropic
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		b := strings.TrimRight(strings.TrimSuffix(baseURL, "/v1/messages"), "/")
		candidates = append(candidates, candidate{b + "/v1/models", anthropicHdr()})
		if root := strings.TrimRight(strings.TrimSuffix(b, "/anthropic"), "/"); root != b {
			candidates = append(candidates,
				candidate{root + "/models", bearerHdr()},
				candidate{root + "/v1/models", bearerHdr()},
			)
		}
	}

	// SSRF guard: validate proxy and every candidate URL pre-request and at dial time.
	guard := newModelURLGuard(s)
	var proxyURL *url.URL
	if p := strings.TrimSpace(req.Proxy); p != "" {
		var err error
		proxyURL, err = guard.validateURL(r.Context(), p, "proxy")
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if defaultOllama {
		if du, err := url.Parse(agent.DefaultOllamaBaseURL); err == nil {
			if addr, err := netip.ParseAddr(du.Hostname()); err == nil {
				if port, ok := urlEffectivePort(du); ok {
					guard.allowDialAddr(addr, port)
				}
			}
		}
	} else {
		for _, c := range candidates {
			if _, err := guard.validateURL(r.Context(), c.url, "endpoint"); err != nil {
				writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
	}

	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = nil
	if proxyURL != nil {
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	if s.modelRootCAs != nil {
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.RootCAs = s.modelRootCAs
	}
	dialCtx := (&net.Dialer{Timeout: 10 * time.Second, Control: guard.blockDial}).DialContext
	if s.modelDialContext != nil {
		dialCtx = s.modelDialContext
	}
	transport.DialContext = dialCtx
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxModelRedirects {
				return &modelURLRefusalError{msg: "too many redirects"}
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				prevScheme := strings.ToLower(prev.Scheme)
				nextScheme := strings.ToLower(req.URL.Scheme)
				if nextScheme != prevScheme {
					if !(prevScheme == "http" && nextScheme == "https" && sameRedirectHost(prev, req.URL)) {
						return &modelURLRefusalError{msg: "redirect scheme change is not allowed"}
					}
				}
			}
			if _, err := guard.validateURL(req.Context(), req.URL.String(), "redirect"); err != nil {
				return err
			}
			return nil
		},
	}

	var lastErr string
	emptyOK := false
	for i, c := range candidates {
		if i > 0 && !defaultOllama {
			if _, err := guard.validateURL(r.Context(), c.url, "endpoint"); err != nil {
				writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
		httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.url, nil)
		if err != nil {
			lastErr = "failed to build request: " + err.Error()
			continue
		}
		httpReq.Header = c.hdr
		resp, err := client.Do(httpReq)
		if err != nil {
			var refusal *modelURLRefusalError
			if errors.As(err, &refusal) {
				writeJSON(w, 200, map[string]any{"ok": false, "error": refusal.Error()})
				return
			}
			lastErr = "request failed: " + err.Error()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			// Status only: never echo raw upstream response bodies back to the caller.
			lastErr = fmt.Sprintf("API returned %d %s (response body omitted)", resp.StatusCode, http.StatusText(resp.StatusCode))
			continue
		}
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			lastErr = "failed to parse response: " + err.Error()
			continue
		}
		models := make([]string, 0, len(parsed.Data))
		for _, m := range parsed.Data {
			if m.ID != "" {
				models = append(models, m.ID)
			}
		}
		if len(models) > 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "models": models})
			return
		}
		emptyOK = true
	}
	if emptyOK {
		writeJSON(w, 200, map[string]any{"ok": true, "models": []string{}})
		return
	}
	if lastErr == "" {
		lastErr = "no model list retrieved"
	}
	writeJSON(w, 200, map[string]any{"ok": false, "error": lastErr})
}
