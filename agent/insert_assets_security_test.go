package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestStripURLUserinfo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"https://admin:s3cr3t@app.example.com/login?next=1", "https://app.example.com/login?next=1"},
		{"http://user@app.example.com:8080/api", "http://app.example.com:8080/api"},
		{"https://app.example.com/path@1?email=a@b.com", "https://app.example.com/path@1?email=a@b.com"},
		{"http://user:pass@app.example.com/%zz", "http://app.example.com/%zz"},
		{"https://app.example.com/ok", "https://app.example.com/ok"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stripURLUserinfo(tc.raw); got != tc.want {
			t.Errorf("stripURLUserinfo(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestInsertAssetsRuleLoadFailureFailClosedAndRedacted(t *testing.T) {
	t.Parallel()
	if res, refused := insertAssetsRuleLoadFailure(nil); refused || res.IsError {
		t.Fatalf("nil error must not refuse: refused=%v res=%+v", refused, res)
	}
	rawDBErr := errors.New(`pq: relation "asset_intercept_rules" does not exist (host=10.0.0.5)`)
	res, refused := insertAssetsRuleLoadFailure(rawDBErr)
	if !refused || !res.IsError {
		t.Fatalf("DB error must fail closed: refused=%v isError=%v", refused, res.IsError)
	}
	msg := res.Flatten()
	if strings.Contains(msg, "pq:") || strings.Contains(msg, "10.0.0.5") || strings.Contains(msg, "asset_intercept_rules") {
		t.Fatalf("raw DB error leaked to model: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "refused") {
		t.Fatalf("expected refusal message, got %q", msg)
	}
}
