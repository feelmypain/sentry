package mcphttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDecodeRPCCapsResponseSize(t *testing.T) {
	okBody := `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`
	got, err := decodeRPC(strings.NewReader(okBody))
	if err != nil || got == nil || got.ID != 1 {
		t.Fatalf("small body: got=%+v err=%v", got, err)
	}

	oversized := `{"jsonrpc":"2.0","id":1,"result":{"pad":"` + strings.Repeat("a", maxMCPResponseBytes) + `"}}`
	if _, err := decodeRPC(strings.NewReader(oversized)); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized JSON body: err=%v, want size limit error", err)
	}
}

func TestParseSSECapsPayload(t *testing.T) {
	valid := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{}}\n\n"
	got, err := parseSSE(strings.NewReader(valid), 7)
	if err != nil || got == nil || got.ID != 7 {
		t.Fatalf("valid SSE: got=%+v err=%v", got, err)
	}

	// Multi-line data: accumulation exceeding 8 MiB.
	chunk := strings.Repeat("a", 64*1024)
	var b strings.Builder
	for payloadLen := 0; payloadLen <= maxMCPResponseBytes; payloadLen += len(chunk) {
		b.WriteString("data: ")
		b.WriteString(chunk)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	if _, err := parseSSE(strings.NewReader(b.String()), 1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized multi-line SSE payload: err=%v, want size limit error", err)
	}

	// Single data: line exceeding 8 MiB.
	singleLine := "data: " + strings.Repeat("b", maxMCPResponseBytes+1024) + "\n\n"
	if _, err := parseSSE(strings.NewReader(singleLine), 1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized single-line SSE payload: err=%v, want size limit error", err)
	}
}

func TestStreamableHTTPOversizedResponsesRejected(t *testing.T) {
	for _, mode := range []string{"json", "sse"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req rpcRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				switch req.Method {
				case "initialize":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"t","version":"1"}}}`, req.ID)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/call":
					if mode == "json" {
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"`, req.ID)
						pad := strings.Repeat("x", 64*1024)
						for written := 0; written <= maxMCPResponseBytes; written += len(pad) {
							_, _ = w.Write([]byte(pad))
						}
						_, _ = w.Write([]byte(`"}]}}`))
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					pad := strings.Repeat("y", 64*1024)
					for written := 0; written <= maxMCPResponseBytes; written += len(pad) {
						fmt.Fprintf(w, "data: %s\n", pad)
					}
					_, _ = w.Write([]byte("\n"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			c, err := New(ctx, "test", srv.URL, nil, false)
			if err != nil {
				t.Fatalf("New(): %v", err)
			}
			defer c.Close()

			if _, err := c.Call(ctx, "huge", nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("%s oversized Call(): err=%v, want size limit error", mode, err)
			}
		})
	}
}
