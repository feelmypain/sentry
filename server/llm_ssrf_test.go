package server

import (
	"context"
	"net/netip"
	"testing"
)

func TestModelURLGuardSSRFBlocksNonPublicRanges(t *testing.T) {
	t.Setenv(LLMPrivateEndpointsEnv, "")
	s := &Server{}
	g := newModelURLGuard(s)

	blocked := []string{
		"http://127.0.0.1:8080/v1",
		"http://[::1]:11434/v1",
		"http://169.254.169.254/latest/meta-data",
		"http://100.64.0.1/v1",
		"http://100.100.100.200/latest/meta-data",
		"http://198.18.0.1/v1",
		"http://192.0.0.1/v1",
		"http://240.0.0.1/v1",
		"http://[64:ff9b::169.254.169.254]/v1",
		"http://[2002:0a00:0001::1]/v1",
		"http://[::ffff:127.0.0.1]:8080/v1",
		"http://10.0.0.1:8000/v1",
		"http://localhost:11434/v1",
		"file:///etc/passwd",
	}
	for _, raw := range blocked {
		if _, err := g.validateURL(context.Background(), raw, "endpoint"); err == nil {
			t.Fatalf("expected %q to be blocked by modelURLGuard", raw)
		}
	}

	// Public IP literal is permitted.
	if _, err := g.validateURL(context.Background(), "https://1.1.1.1/v1", "endpoint"); err != nil {
		t.Fatalf("expected public IP to be allowed, got: %v", err)
	}
}

func TestModelURLGuardPrivateEndpointAllowlist(t *testing.T) {
	t.Setenv(LLMPrivateEndpointsEnv, "127.0.0.1:11434,10.0.0.5:8000,100.64.0.9:8000,169.254.169.254:80")
	s := &Server{
		modelLookupIP: func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		},
	}
	g := newModelURLGuard(s)

	// Explicitly allow-listed loopback, private, and CGNAT endpoints pass.
	for _, raw := range []string{
		"http://127.0.0.1:11434/v1/models",
		"http://10.0.0.5:8000/v1/models",
		"http://100.64.0.9:8000/v1/models",
	} {
		if _, err := g.validateURL(context.Background(), raw, "endpoint"); err != nil {
			t.Fatalf("expected allow-listed %q to pass, got: %v", raw, err)
		}
	}

	// Wrong port is still blocked.
	if _, err := g.validateURL(context.Background(), "http://127.0.0.1:8080/v1/models", "endpoint"); err == nil {
		t.Fatal("expected non-allowlisted port on loopback to be blocked")
	}

	// Metadata address can NEVER be allow-listed.
	if _, err := g.validateURL(context.Background(), "http://169.254.169.254:80/latest/meta-data", "endpoint"); err == nil {
		t.Fatal("expected metadata address to stay blocked even if listed in SENTRY_LLM_PRIVATE_ENDPOINTS")
	}
}

func TestSameLLMEndpoint(t *testing.T) {
	if !sameLLMEndpoint("openai", "https://api.example.com/v1/", "openai", "https://api.example.com/v1") {
		t.Fatal("expected trailing slash difference to match")
	}
	if sameLLMEndpoint("openai", "https://evil.example/v1", "openai", "https://api.example.com/v1") {
		t.Fatal("expected different base URL to fail match")
	}
	if sameLLMEndpoint("anthropic", "https://api.example.com", "openai", "https://api.example.com") {
		t.Fatal("expected different provider format to fail match")
	}
}
