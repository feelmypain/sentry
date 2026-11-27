package llmrec

import "strings"

// ProfilePricing holds per-million-token USD pricing rates for an LLM profile or model.
type ProfilePricing struct {
	InputPerMTok       float64 `json:"input_per_mtok"`
	OutputPerMTok      float64 `json:"output_per_mtok"`
	CachedInputPerMTok float64 `json:"cached_input_per_mtok"`
	ZeroCost           bool    `json:"zero_cost"`
}

type modelPricingEntry struct {
	pattern        string
	requireEndBnd  bool // prevents short keys like "o1"/"o3" matching substrings like "apollo1" or "foo3"
	pricing        ProfilePricing
}

// defaultModelPricing lists built-in USD/1M-token rates ordered from most specific
// to least specific so prefixes like "gpt-4.1-nano" and "o3-mini" match before
// broader entries like "gpt-4.1" and "o3".
var defaultModelPricing = []modelPricingEntry{
	// Anthropic
	{pattern: "claude-opus-4", pricing: ProfilePricing{InputPerMTok: 15.0, OutputPerMTok: 75.0, CachedInputPerMTok: 1.50}},
	{pattern: "claude-4-opus", pricing: ProfilePricing{InputPerMTok: 15.0, OutputPerMTok: 75.0, CachedInputPerMTok: 1.50}},
	{pattern: "claude-sonnet-4", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-4-sonnet", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-haiku-4", pricing: ProfilePricing{InputPerMTok: 1.0, OutputPerMTok: 5.0, CachedInputPerMTok: 0.10}},
	{pattern: "claude-4-haiku", pricing: ProfilePricing{InputPerMTok: 1.0, OutputPerMTok: 5.0, CachedInputPerMTok: 0.10}},
	{pattern: "claude-3-7-sonnet", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-3.7-sonnet", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-3-5-sonnet", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-3.5-sonnet", pricing: ProfilePricing{InputPerMTok: 3.0, OutputPerMTok: 15.0, CachedInputPerMTok: 0.30}},
	{pattern: "claude-3-5-haiku", pricing: ProfilePricing{InputPerMTok: 0.80, OutputPerMTok: 4.0, CachedInputPerMTok: 0.08}},
	{pattern: "claude-3.5-haiku", pricing: ProfilePricing{InputPerMTok: 0.80, OutputPerMTok: 4.0, CachedInputPerMTok: 0.08}},
	{pattern: "claude-3-opus", pricing: ProfilePricing{InputPerMTok: 15.0, OutputPerMTok: 75.0, CachedInputPerMTok: 1.50}},

	// OpenAI
	{pattern: "gpt-5-nano", pricing: ProfilePricing{InputPerMTok: 0.05, OutputPerMTok: 0.40, CachedInputPerMTok: 0.005}},
	{pattern: "gpt-5-mini", pricing: ProfilePricing{InputPerMTok: 0.25, OutputPerMTok: 2.0, CachedInputPerMTok: 0.025}},
	{pattern: "gpt-5", pricing: ProfilePricing{InputPerMTok: 1.25, OutputPerMTok: 10.0, CachedInputPerMTok: 0.125}},
	{pattern: "gpt-4.1-nano", pricing: ProfilePricing{InputPerMTok: 0.10, OutputPerMTok: 0.40, CachedInputPerMTok: 0.025}},
	{pattern: "gpt-4.1-mini", pricing: ProfilePricing{InputPerMTok: 0.40, OutputPerMTok: 1.60, CachedInputPerMTok: 0.10}},
	{pattern: "gpt-4.1", pricing: ProfilePricing{InputPerMTok: 2.0, OutputPerMTok: 8.0, CachedInputPerMTok: 0.50}},
	{pattern: "gpt-4o-mini", pricing: ProfilePricing{InputPerMTok: 0.15, OutputPerMTok: 0.60, CachedInputPerMTok: 0.075}},
	{pattern: "gpt-4o", pricing: ProfilePricing{InputPerMTok: 2.50, OutputPerMTok: 10.0, CachedInputPerMTok: 1.25}},
	{pattern: "o4-mini", pricing: ProfilePricing{InputPerMTok: 1.10, OutputPerMTok: 4.40, CachedInputPerMTok: 0.275}},
	{pattern: "o3-mini", pricing: ProfilePricing{InputPerMTok: 1.10, OutputPerMTok: 4.40, CachedInputPerMTok: 0.55}},
	{pattern: "o3", requireEndBnd: true, pricing: ProfilePricing{InputPerMTok: 2.0, OutputPerMTok: 8.0, CachedInputPerMTok: 0.50}},
	{pattern: "o1", requireEndBnd: true, pricing: ProfilePricing{InputPerMTok: 15.0, OutputPerMTok: 60.0, CachedInputPerMTok: 7.50}},

	// Google
	{pattern: "gemini-2.5-pro", pricing: ProfilePricing{InputPerMTok: 1.25, OutputPerMTok: 10.0, CachedInputPerMTok: 0.3125}},
	{pattern: "gemini-2.5-flash", pricing: ProfilePricing{InputPerMTok: 0.30, OutputPerMTok: 2.50, CachedInputPerMTok: 0.075}},
	{pattern: "gemini-2.0-flash", pricing: ProfilePricing{InputPerMTok: 0.10, OutputPerMTok: 0.40, CachedInputPerMTok: 0.025}},
	{pattern: "gemini-3-flash", pricing: ProfilePricing{InputPerMTok: 0.50, OutputPerMTok: 3.0, CachedInputPerMTok: 0.05}},
	{pattern: "gemini-3", pricing: ProfilePricing{InputPerMTok: 2.0, OutputPerMTok: 12.0, CachedInputPerMTok: 0.20}},

	// DeepSeek
	{pattern: "deepseek-reasoner", pricing: ProfilePricing{InputPerMTok: 0.55, OutputPerMTok: 2.19, CachedInputPerMTok: 0.14}},
	{pattern: "deepseek-r1", pricing: ProfilePricing{InputPerMTok: 0.55, OutputPerMTok: 2.19, CachedInputPerMTok: 0.14}},
	{pattern: "deepseek-v4", pricing: ProfilePricing{InputPerMTok: 0.27, OutputPerMTok: 1.10, CachedInputPerMTok: 0.07}},
	{pattern: "deepseek-v3", pricing: ProfilePricing{InputPerMTok: 0.27, OutputPerMTok: 1.10, CachedInputPerMTok: 0.07}},
	{pattern: "deepseek-chat", pricing: ProfilePricing{InputPerMTok: 0.27, OutputPerMTok: 1.10, CachedInputPerMTok: 0.07}},

	// Qwen / Kimi / GLM
	{pattern: "qwen", pricing: ProfilePricing{InputPerMTok: 0.40, OutputPerMTok: 1.20, CachedInputPerMTok: 0.10}},
	{pattern: "kimi", pricing: ProfilePricing{InputPerMTok: 0.60, OutputPerMTok: 2.50, CachedInputPerMTok: 0.15}},
	{pattern: "glm", pricing: ProfilePricing{InputPerMTok: 0.50, OutputPerMTok: 2.00, CachedInputPerMTok: 0.10}},
}

// LookupModelPricing resolves default USD/1M-token rates for a model identifier.
// Provider prefixes (e.g. "anthropic/", "openai/") are stripped and matching is
// case-insensitive. Returns (zero, false) when the model is unrecognized.
func LookupModelPricing(model string) (ProfilePricing, bool) {
	norm := strings.ToLower(strings.TrimSpace(model))
	if norm == "" {
		return ProfilePricing{}, false
	}
	if i := strings.LastIndexByte(norm, '/'); i >= 0 {
		norm = norm[i+1:]
	}
	if norm == "" {
		return ProfilePricing{}, false
	}
	for _, entry := range defaultModelPricing {
		if matchModelPattern(norm, entry.pattern, entry.requireEndBnd) {
			return entry.pricing, true
		}
	}
	return ProfilePricing{}, false
}

func matchModelPattern(model, pattern string, requireEndBoundary bool) bool {
	offset := 0
	for offset <= len(model)-len(pattern) {
		idx := strings.Index(model[offset:], pattern)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(pattern)
		startOK := start == 0 || !isAlphaNum(model[start-1])
		endOK := !requireEndBoundary || end == len(model) || !isAlphaNum(model[end])
		if startOK && endOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func isAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// EstimateCostUSD estimates the USD cost of an LLM call using norma's canonical
// token accounting, where inputTok is the TOTAL input token count including
// cacheReadTok and cacheWriteTok (both subsets of inputTok).
//
// Custom pricing rules:
//   - If custom != nil && custom.ZeroCost, returns 0.
//   - If custom != nil && (custom.InputPerMTok > 0 || custom.OutputPerMTok > 0),
//     uses custom rates; CachedInputPerMTok defaults to 0.1 * InputPerMTok when unset.
//   - Otherwise falls back to LookupModelPricing(model); unknown models return 0.
//
// Cache write tokens are billed at 1.25 * InputPerMTok when cacheWriteTok > 0.
func EstimateCostUSD(model string, inputTok, outputTok, cacheReadTok, cacheWriteTok int64, custom *ProfilePricing) float64 {
	if custom != nil && custom.ZeroCost {
		return 0
	}

	var pricing ProfilePricing
	if custom != nil && (custom.InputPerMTok > 0 || custom.OutputPerMTok > 0) {
		pricing = *custom
	} else {
		var ok bool
		pricing, ok = LookupModelPricing(model)
		if !ok {
			return 0
		}
	}

	if inputTok < 0 {
		inputTok = 0
	}
	if outputTok < 0 {
		outputTok = 0
	}
	if cacheReadTok < 0 {
		cacheReadTok = 0
	}
	if cacheWriteTok < 0 {
		cacheWriteTok = 0
	}

	// norma normalizes both Anthropic and OpenAI usage so InputTokens is total
	// input (including cached read and cache write subsets).
	nonCachedInput := inputTok - cacheReadTok - cacheWriteTok
	if nonCachedInput < 0 {
		nonCachedInput = 0
	}

	cachedRate := pricing.CachedInputPerMTok
	if cachedRate <= 0 {
		cachedRate = pricing.InputPerMTok * 0.1
	}
	cacheWriteRate := pricing.InputPerMTok * 1.25

	cost := (float64(nonCachedInput)*pricing.InputPerMTok +
		float64(cacheReadTok)*cachedRate +
		float64(cacheWriteTok)*cacheWriteRate +
		float64(outputTok)*pricing.OutputPerMTok) / 1_000_000.0
	if cost < 0 {
		return 0
	}
	return cost
}

// CacheHitRate returns the prompt cache hit percentage in [0, 100] given total
// input tokens and cache-read tokens.
func CacheHitRate(inputTok, cacheReadTok int64) float64 {
	if inputTok <= 0 || cacheReadTok <= 0 {
		return 0
	}
	if cacheReadTok >= inputTok {
		return 100
	}
	return (float64(cacheReadTok) / float64(inputTok)) * 100.0
}

// DetectCacheMiss flags a significant prompt cache miss on consecutive turns of
// a growing conversation: when the prior turn had at least 2048 input tokens,
// the current turn's total input is at least as large, and fewer than half of
// the prior turn's tokens were served from cache.
func DetectCacheMiss(prevInputTok, curInputTok, curCacheReadTok int64) (missedTokens int64, missed bool) {
	if prevInputTok < 2048 || curInputTok < prevInputTok {
		return 0, false
	}
	if curCacheReadTok < 0 {
		curCacheReadTok = 0
	}
	if curCacheReadTok >= prevInputTok/2 {
		return 0, false
	}
	return prevInputTok - curCacheReadTok, true
}
