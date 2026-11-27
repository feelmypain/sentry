package llmrec

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestLookupModelPricingKnownAndUnknown(t *testing.T) {
	cases := []struct {
		model     string
		wantInput float64
		wantOut   float64
		wantFound bool
	}{
		{"claude-opus-4-20250514", 15.0, 75.0, true},
		{"anthropic/claude-sonnet-4-20250514", 3.0, 15.0, true},
		{"claude-haiku-4-5", 1.0, 5.0, true},
		{"claude-3-7-sonnet-20250219", 3.0, 15.0, true},
		{"claude-3.5-sonnet", 3.0, 15.0, true},
		{"claude-3-5-haiku-20241022", 0.80, 4.0, true},
		{"claude-3-opus-20240229", 15.0, 75.0, true},

		{"gpt-5", 1.25, 10.0, true},
		{"openai/gpt-4.1-nano-2025-04-14", 0.10, 0.40, true},
		{"gpt-4.1-mini", 0.40, 1.60, true},
		{"gpt-4.1", 2.0, 8.0, true},
		{"gpt-4o-mini", 0.15, 0.60, true},
		{"gpt-4o-2024-08-06", 2.50, 10.0, true},
		{"o4-mini", 1.10, 4.40, true},
		{"o3-mini-high", 1.10, 4.40, true},
		{"o3-2025-04-16", 2.0, 8.0, true},
		{"openai/o1", 15.0, 60.0, true},

		{"google/gemini-2.5-pro", 1.25, 10.0, true},
		{"gemini-2.5-flash-preview", 0.30, 2.50, true},
		{"gemini-2.0-flash", 0.10, 0.40, true},
		{"gemini-3-pro", 2.0, 12.0, true},

		{"deepseek-reasoner", 0.55, 2.19, true},
		{"deepseek/deepseek-r1", 0.55, 2.19, true},
		{"deepseek-chat", 0.27, 1.10, true},
		{"deepseek-v3", 0.27, 1.10, true},
		{"deepseek-v4", 0.27, 1.10, true},

		{"qwen3-coder-480b", 0.40, 1.20, true},
		{"kimi-k2-0711", 0.60, 2.50, true},
		{"glm-4.5", 0.50, 2.00, true},

		// Unknown models and short-pattern non-matches (must not false-match o1/o3).
		{"", 0, 0, false},
		{"unknown-local-llm", 0, 0, false},
		{"mistral-nemo1", 0, 0, false},
		{"my-foo3-custom", 0, 0, false},
	}

	for _, tc := range cases {
		got, ok := LookupModelPricing(tc.model)
		if ok != tc.wantFound {
			t.Errorf("LookupModelPricing(%q) ok=%v, want %v (got=%+v)", tc.model, ok, tc.wantFound, got)
			continue
		}
		if ok && (!almostEqual(got.InputPerMTok, tc.wantInput) || !almostEqual(got.OutputPerMTok, tc.wantOut)) {
			t.Errorf("LookupModelPricing(%q) = %+v, want input=%v output=%v", tc.model, got, tc.wantInput, tc.wantOut)
		}
	}
}

func TestEstimateCostUSD(t *testing.T) {
	// 1. Known model with total inputTok including cacheRead + cacheWrite (norma convention):
	// claude-sonnet-4: Input=3.0, Output=15.0, Cached=0.30, CacheWrite=3.0*1.25=3.75
	// nonCached = 1_000_000 - 600_000 - 100_000 = 300_000
	// cost = 0.3*3.0 + 0.6*0.30 + 0.1*3.75 + 0.2*15.0 = 0.9 + 0.18 + 0.375 + 3.0 = 4.455
	got := EstimateCostUSD("claude-sonnet-4-20250514", 1_000_000, 200_000, 600_000, 100_000, nil)
	if !almostEqual(got, 4.455) {
		t.Fatalf("claude-sonnet-4 cost = %.9f, want 4.455", got)
	}

	// 2. Custom pricing overrides built-in table; unset CachedInputPerMTok defaults to 0.1*InputPerMTok.
	custom := &ProfilePricing{InputPerMTok: 10.0, OutputPerMTok: 20.0}
	// nonCached = 500_000, cacheRead = 500_000 @ 1.0, output = 100_000 @ 20.0 => 5.0 + 0.5 + 2.0 = 7.5
	gotCustom := EstimateCostUSD("claude-sonnet-4", 1_000_000, 100_000, 500_000, 0, custom)
	if !almostEqual(gotCustom, 7.5) {
		t.Fatalf("custom override cost = %.9f, want 7.5", gotCustom)
	}

	// 3. ZeroCost forces 0 even for known models or non-zero custom rates.
	zero := &ProfilePricing{InputPerMTok: 10.0, OutputPerMTok: 20.0, ZeroCost: true}
	if c := EstimateCostUSD("gpt-4o", 1_000_000, 500_000, 0, 0, zero); c != 0 {
		t.Fatalf("ZeroCost returned %v, want 0", c)
	}

	// 4. Empty non-ZeroCost custom struct falls back to LookupModelPricing.
	fallback := EstimateCostUSD("gpt-4o-mini", 1_000_000, 1_000_000, 0, 0, &ProfilePricing{})
	if !almostEqual(fallback, 0.75) {
		t.Fatalf("empty custom fallback cost = %.9f, want 0.75", fallback)
	}

	// 5. Unknown model returns 0 without custom pricing.
	if c := EstimateCostUSD("totally-unknown-model", 1_000_000, 1_000_000, 0, 0, nil); c != 0 {
		t.Fatalf("unknown model cost = %v, want 0", c)
	}

	// 6. Defensive clamp when cacheReadTok + cacheWriteTok > inputTok (nonCached clamps to 0).
	clamped := EstimateCostUSD("gpt-4.1", 100_000, 0, 200_000, 0, nil)
	if !almostEqual(clamped, 0.10) { // 0.2M * 0.50
		t.Fatalf("clamped cost = %.9f, want 0.10", clamped)
	}
}

func TestCacheHitRate(t *testing.T) {
	cases := []struct {
		in, read int64
		want     float64
	}{
		{0, 0, 0},
		{1000, 0, 0},
		{-10, 5, 0},
		{1000, -5, 0},
		{1000, 250, 25.0},
		{1000, 1000, 100.0},
		{1000, 1500, 100.0}, // capped at 100%
	}
	for _, tc := range cases {
		got := CacheHitRate(tc.in, tc.read)
		if !almostEqual(got, tc.want) {
			t.Errorf("CacheHitRate(%d, %d) = %v, want %v", tc.in, tc.read, got, tc.want)
		}
	}
}

func TestDetectCacheMiss(t *testing.T) {
	cases := []struct {
		name       string
		prev, cur  int64
		curCached  int64
		wantMissed bool
		wantTok    int64
	}{
		{"below threshold", 2047, 3000, 0, false, 0},
		{"shrinking context", 4096, 4095, 0, false, 0},
		{"healthy cache hit exact half", 4096, 5000, 2048, false, 0},
		{"healthy high cache hit", 10000, 12000, 9500, false, 0},
		{"exact threshold full miss", 2048, 2048, 0, true, 2048},
		{"just under half cached", 4096, 5000, 2047, true, 2049},
		{"large miss partial cache", 10000, 12000, 1000, true, 9000},
	}
	for _, tc := range cases {
		tok, missed := DetectCacheMiss(tc.prev, tc.cur, tc.curCached)
		if missed != tc.wantMissed || tok != tc.wantTok {
			t.Errorf("%s: DetectCacheMiss(%d, %d, %d) = (%d, %v), want (%d, %v)",
				tc.name, tc.prev, tc.cur, tc.curCached, tok, missed, tc.wantTok, tc.wantMissed)
		}
	}
}
