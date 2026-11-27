package intercept

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	reviewTextLimit         = 4000
	maxRegisteredTestObjs   = 50
	maxRegisteredTestObjLen = 200
)

const BackgroundUserMessage = "user_message"

// ReviewBackground is explicitly bound from the current human message and/or
// platform-verified test-object identifiers for this engagement. Generated
// Worker summaries are not accepted. Background cannot override review policy.
type ReviewBackground struct {
	Source                string   `json:"source,omitempty"`
	Text                  string   `json:"text,omitempty"`
	Truncated             bool     `json:"truncated,omitempty"`
	RegisteredTestObjects []string `json:"registered_test_objects,omitempty"`
}

func sanitizeRegisteredTestObjects(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		s := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == '\t' {
				return ' '
			}
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, raw)
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(s) > maxRegisteredTestObjLen {
			s, _ = bounded(s, maxRegisteredTestObjLen)
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
		if len(out) >= maxRegisteredTestObjs {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReviewInput contains only the current call and explicitly selected background.
// Execution history and call correlation belong to the separate audit record.
type ReviewInput struct {
	Version    int               `json:"version"`
	WorkingDir string            `json:"working_directory,omitempty"`
	Background *ReviewBackground `json:"background,omitempty"`
	Tool       string            `json:"tool_name"`
	Arguments  json.RawMessage   `json:"arguments"`
}

type reviewContextKey struct{}
type reviewEnvironment struct {
	workingDir string
	background ReviewBackground
}

// WithReviewContext explicitly binds the permitted background for one run. Never
// fall back to the raw turn transcript: it may contain the full scheduler prompt.
// This is application wiring, not a model-callable tool.
func WithReviewContext(ctx context.Context, workingDir string, background ReviewBackground) context.Context {
	background.RegisteredTestObjects = sanitizeRegisteredTestObjects(background.RegisteredTestObjects)
	return context.WithValue(ctx, reviewContextKey{}, reviewEnvironment{workingDir, background})
}

// WithRegisteredTestObjects attaches platform-registered test-owned object
// identifiers to the review context while preserving working directory and
// any explicitly selected user message background.
func WithRegisteredTestObjects(ctx context.Context, ids []string) context.Context {
	env, _ := ctx.Value(reviewContextKey{}).(reviewEnvironment)
	env.background.RegisteredTestObjects = sanitizeRegisteredTestObjects(ids)
	return context.WithValue(ctx, reviewContextKey{}, env)
}

// WithReviewWorkingDirectory preserves only explicitly selected background.
// Chat runs can be human-initiated or scheduled, so the Agent must not infer
// message provenance from the text it receives.
func WithReviewWorkingDirectory(ctx context.Context, workingDir string) context.Context {
	env, _ := ctx.Value(reviewContextKey{}).(reviewEnvironment)
	env.workingDir = workingDir
	return context.WithValue(ctx, reviewContextKey{}, env)
}

func BuildReviewInput(ctx context.Context, tool string, arguments json.RawMessage) (ReviewInput, error) {
	if !json.Valid(arguments) {
		return ReviewInput{}, fmt.Errorf("tool arguments are not valid JSON")
	}
	in := ReviewInput{Version: 4, Tool: tool, Arguments: append(json.RawMessage(nil), arguments...)}
	if env, ok := ctx.Value(reviewContextKey{}).(reviewEnvironment); ok {
		in.WorkingDir = env.workingDir
		background := env.background
		testObjs := sanitizeRegisteredTestObjects(background.RegisteredTestObjects)
		if background.Source == BackgroundUserMessage && strings.TrimSpace(background.Text) != "" {
			var cut bool
			background.Text, cut = bounded(background.Text, reviewTextLimit)
			background.Truncated = background.Truncated || cut
			background.RegisteredTestObjects = testObjs
			in.Background = &background
		} else if len(testObjs) > 0 {
			in.Background = &ReviewBackground{RegisteredTestObjects: testObjs}
		}
	}
	return in, nil
}
