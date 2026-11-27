package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestNormalizeOllamaBaseURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"", DefaultOllamaBaseURL},
		{"   ", DefaultOllamaBaseURL},
		{"http://127.0.0.1:11434", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434///", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1/", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1/v1", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1/v1/", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1/chat/completions", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/v1/chat/completions/", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/api", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/api/", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/api/chat", "http://127.0.0.1:11434/v1"},
		{"http://127.0.0.1:11434/api/generate", "http://127.0.0.1:11434/v1"},
		{"http://ollama.lan:11434", "http://ollama.lan:11434/v1"},
		{"https://gw.example/ollama/v1", "https://gw.example/ollama/v1"},
	}
	for _, tc := range cases {
		if got := NormalizeOllamaBaseURL(tc.raw); got != tc.want {
			t.Errorf("NormalizeOllamaBaseURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestConfigNeedsAPIKey(t *testing.T) {
	t.Parallel()
	if (Config{Format: FormatOllama}).NeedsAPIKey() {
		t.Fatal("ollama config should not need an API key")
	}
	for _, f := range []llm.Format{llm.FormatAnthropic, llm.FormatOpenAI, llm.FormatOpenAIResponses, ""} {
		if !(Config{Format: f}).NeedsAPIKey() {
			t.Fatalf("format %q should require an API key", f)
		}
	}
}

func TestFromEnvProviderCaseInsensitiveAndOllamaKeyless(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("OPENAI_API_KEY", "sk-oai-secret")
	t.Setenv("SENTRY_LLM_BASE_URL", "")
	t.Setenv("SENTRY_LLM_MODEL", "")

	for _, tc := range []struct {
		env      string
		want     llm.Format
		wantKey  string
		wantBase string
	}{
		{"Ollama", FormatOllama, "", DefaultOllamaBaseURL},
		{" OLLAMA ", FormatOllama, "", DefaultOllamaBaseURL},
		{"OpenAI", llm.FormatOpenAI, "sk-oai-secret", ""},
		{"OpenAI-Responses", llm.FormatOpenAIResponses, "sk-oai-secret", ""},
		{"Anthropic", llm.FormatAnthropic, "sk-ant-secret", ""},
	} {
		t.Setenv("SENTRY_LLM_PROVIDER", tc.env)
		c, ok := FromEnv()
		if !ok {
			t.Fatalf("%q: FromEnv returned ok=false", tc.env)
		}
		if c.Format != tc.want || c.APIKey != tc.wantKey || c.BaseURL != tc.wantBase {
			t.Fatalf("%q: got format=%v key=%q base=%q, want format=%v key=%q base=%q",
				tc.env, c.Format, c.APIKey, c.BaseURL, tc.want, tc.wantKey, tc.wantBase)
		}
	}

	// Keyless Ollama succeeds even when no API keys exist in env, and normalizes base URL.
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("SENTRY_LLM_PROVIDER", "ollama")
	t.Setenv("SENTRY_LLM_BASE_URL", "http://127.0.0.1:11434/api")
	t.Setenv("SENTRY_LLM_MODEL", "qwen2.5:14b")
	c, ok := FromEnv()
	if !ok {
		t.Fatal("keyless ollama FromEnv returned ok=false")
	}
	if c.Provider() != FormatOllama || c.NeedsAPIKey() || c.APIKey != "" || c.BaseURL != DefaultOllamaBaseURL || c.Model != "qwen2.5:14b" {
		t.Fatalf("unexpected ollama config: %+v", c)
	}
}

func TestConfigFromAndNewProviderOllama(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-must-not-leak")

	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer srv.Close()

	cfg := ConfigFrom("Ollama", "qwen2.5", srv.URL+"/api/", "", "")
	if cfg.Format != FormatOllama || cfg.Provider() != FormatOllama || cfg.NeedsAPIKey() {
		t.Fatalf("unexpected ollama config metadata: %+v", cfg)
	}
	if cfg.APIKey != "" {
		t.Fatalf("ConfigFrom should preserve keyless APIKey, got %q", cfg.APIKey)
	}
	if cfg.BaseURL != srv.URL+"/v1" {
		t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, srv.URL+"/v1")
	}

	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	msg, stop, _, err := prov.Complete(context.Background(), llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("ping")},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if msg.Text() != "OK" || stop != "end_turn" {
		t.Fatalf("Complete got text=%q stop=%q, want text=\"OK\" stop=\"end_turn\"", msg.Text(), stop)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer ollama" {
		t.Fatalf("Authorization = %q, want Bearer ollama (must not leak OPENAI_API_KEY)", gotAuth)
	}
}
