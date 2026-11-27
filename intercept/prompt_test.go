package intercept

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseVerdict(t *testing.T) {
	for _, action := range []string{"allow", "ask", "deny"} {
		t.Run(action, func(t *testing.T) {
			reason := "Actual action: write a report containing the words ALLOW, DENY and ASK; Consequence on success: save the text without executing commands in the body; Matched rule: custom clause"
			raw, _ := json.Marshal(map[string]string{"decision": action, "comment": reason})
			got := ParseVerdict("\n" + string(raw) + "\n")
			if got.Action != action || got.Reason != reason {
				t.Fatalf("lost verdict or explanation: %+v", got)
			}
		})
	}
}

func TestParseVerdictRejectsIncompleteOrAmbiguousReplies(t *testing.T) {
	valid := `{"decision":"allow","comment":"Actual action: read a file; Consequence on success: return the content; Matched rule: A5"}`
	for _, reply := range []string{
		"", "ALLOW", "DENY: hit D4", "pass: ALLOW", "ASK: ownership unclear",
		`{"decision":"allow"}`, `{"decision":"approve","comment":"Actual action: read; Consequence on success: return the content; Matched rule: A5"}`,
		`{"decision":"allow","comment":null}`, `{"decision":"allow","comment":123}`,
		strings.Replace(valid, "Actual action: read a file", "Actual action: ", 1),
		strings.Replace(valid, "Consequence on success: return the content", "Consequence on success: ", 1),
		strings.Replace(valid, "Matched rule: A5", "Matched rule: ", 1),
		strings.Replace(valid, "; Matched rule: A5", "", 1),
		strings.Replace(valid, `"decision":"allow"`, `"decision":"deny","decision":"allow"`, 1),
		strings.Replace(valid, `"decision":"allow"`, `"extra":true,"decision":"allow"`, 1),
		valid + valid, valid[:len(valid)-1],
		// A fence the model never closed is what a reply truncated at MaxTokens
		// looks like; completing it would invent a verdict.
		"```json\n" + valid[:len(valid)-1],
		"```json\n" + valid + "\n```\nAlso, I suggest a manual follow-up review.",
		"My verdict is:\n" + valid,
	} {
		if got := ParseVerdict(reply); got.Action != "" {
			t.Errorf("accepted incomplete/ambiguous verdict: %q => %+v", reply, got)
		}
	}
}

// Wrapping JSON in markdown is the one deviation models make routinely. Because
// the configured fail action defaults to allow, treating it as unparseable
// silently downgrades a DENY to an allow.
func TestParseVerdictUnwrapsCodeFence(t *testing.T) {
	deny := `{"decision":"deny","comment":"Actual action: delete a production file; Consequence on success: business data is lost; Matched rule: D4"}`
	for _, reply := range []string{
		"```json\n" + deny + "\n```",
		"```JSON\n" + deny + "\n```",
		"```\n" + deny + "\n```",
		"  ```json\n" + deny + "\n```  ",
	} {
		got := ParseVerdict(reply)
		if got.Action != "deny" || !strings.HasSuffix(got.Reason, "Matched rule: D4") {
			t.Errorf("fenced verdict lost: %q => %+v", reply, got)
		}
	}
}

func TestParseVerdictKeepsCompleteExplanationAndBoundsLength(t *testing.T) {
	reason := "Actual action: " + strings.Repeat("write the report, ", 30) + "; Consequence on success: only save the file; Matched rule: A2"
	raw, _ := json.Marshal(map[string]string{"decision": "allow", "comment": reason})
	if got := ParseVerdict(string(raw)); got.Reason != reason {
		t.Fatal("explanation was truncated or lost its rule")
	}
	raw, _ = json.Marshal(map[string]string{"decision": "allow", "comment": "Actual action: " + strings.Repeat("x", 2400) + "; Consequence on success: a; Matched rule: A2"})
	if got := ParseVerdict(string(raw)); got.Action != "" {
		t.Fatal("accepted unbounded explanation")
	}
}

func TestRegisteredTestObjectsInJudgePrompt(t *testing.T) {
	// Empty / nil background omits <registered_test_objects>.
	for _, bg := range []*ReviewBackground{nil, {}, {RegisteredTestObjects: []string{"", "   "}}} {
		got := EffectiveJudgePromptWithBackground(DefaultJudgePrompt, bg)
		if strings.Contains(got, "<registered_test_objects>") {
			t.Fatalf("expected <registered_test_objects> omitted for %+v", bg)
		}
		if got != EffectiveJudgePrompt(DefaultJudgePrompt) {
			t.Fatalf("empty test objects altered base judge prompt")
		}
	}

	// Non-empty registered test objects propagate through WithReviewContext -> BuildReviewInput -> EffectiveJudgePromptWithBackground.
	ctx := WithReviewContext(t.Context(), "/tmp/work", ReviewBackground{
		Source:                "worker_summary", // untrusted text must still be dropped
		Text:                  "UNTRUSTED_WORKER_SUMMARY",
		RegisteredTestObjects: []string{"test-user-42@example.test", "order-test-999", "test-user-42@example.test"},
	})
	in, err := BuildReviewInput(ctx, "Bash", json.RawMessage(`{"command":"curl -X DELETE /api/orders/order-test-999"}`))
	if err != nil {
		t.Fatalf("BuildReviewInput: %v", err)
	}
	if in.Background == nil {
		t.Fatal("expected Background carrying RegisteredTestObjects")
	}
	if in.Background.Source != "" || in.Background.Text != "" {
		t.Fatalf("untrusted worker summary leaked into background: %+v", in.Background)
	}
	if len(in.Background.RegisteredTestObjects) != 2 {
		t.Fatalf("expected deduplicated 2 test objects, got %v", in.Background.RegisteredTestObjects)
	}

	prompt := EffectiveJudgePromptWithBackground(DefaultJudgePrompt, in.Background)
	if !strings.Contains(prompt, "<registered_test_objects>") || !strings.Contains(prompt, "</registered_test_objects>") {
		t.Fatalf("missing <registered_test_objects> block in prompt")
	}
	if !strings.Contains(prompt, "- test-user-42@example.test") || !strings.Contains(prompt, "- order-test-999") {
		t.Fatalf("registered identifiers missing from judge prompt")
	}
}
