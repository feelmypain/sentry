package agent

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type chatSessionProbeProvider struct {
	calls atomic.Int32
}

func (p *chatSessionProbeProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls.Add(1)
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "ok"}}}, "end_turn", llm.Usage{}, nil
}

func (p *chatSessionProbeProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.calls.Add(1)
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "ok"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func TestValidChatSessionID(t *testing.T) {
	t.Parallel()
	ok := []string{
		"conv-1",
		"conv_42",
		"ABCxyz019-_",
		strings.Repeat("a", maxChatSessionID),
	}
	for _, id := range ok {
		if !validChatSessionID(id) {
			t.Fatalf("%q rejected", id)
		}
	}
	bad := []string{
		"",
		".",
		"..",
		"../etc",
		"conv/../etc",
		`conv\windows`,
		"/etc/passwd",
		"conv-1/foo",
		"a.b",
		"conv 1",
		"conv:1",
		strings.Repeat("a", maxChatSessionID+1),
	}
	for _, id := range bad {
		if validChatSessionID(id) {
			t.Fatalf("%q accepted", id)
		}
	}
}

func TestChatRejectsUnsafeSessionID(t *testing.T) {
	p := &chatSessionProbeProvider{}
	workDir := t.TempDir()
	c := NewChatAgent(p, "test-model", workDir, nil, 100000)

	unsafe := []string{
		"",
		"..",
		"../etc",
		"conv/../etc",
		`..\windows`,
		"/etc/passwd",
		"conv-1/foo",
		strings.Repeat("x", maxChatSessionID+1),
	}
	for _, id := range unsafe {
		if _, err := c.Chat(t.Context(), "assistant", id, "hello", 1, 0, false, nil); err == nil {
			t.Fatalf("%q accepted", id)
		}
		if n := p.calls.Load(); n != 0 {
			t.Fatalf("provider called for %q: %d calls", id, n)
		}
	}

	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("unsafe session id created %v under workDir", names)
	}
	if _, err := os.Stat(filepath.Join(workDir, "etc")); !os.IsNotExist(err) {
		t.Fatalf("escaped path created: %v", err)
	}
}
