package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// weComMarkdownLimit is the hard cap on a WeCom group robot's markdown content (bytes, not characters).
// This is the tightest limit of all six channels, and the main reason TruncateBytes exists.
const weComMarkdownLimit = 4096

// weComChannel implements WeCom group robots.
//
// Platform characteristics:
//   - It is authenticated solely by the key in the URL, with no signing support — so the webhook URL itself is the entire credential.
//   - markdown content is capped at 4096 **bytes**, and anything over is rejected
//     whole (not truncated). A Chinese character is 3 bytes, meaning only a
//     thousand-odd characters fit in the body, so client-side truncation is required.
//   - Rate-limited to 20 messages/minute, also backstopped by client-side rate limiting.
type weComChannel struct{}

func (weComChannel) Kind() string { return KindWeCom }

func (weComChannel) DefaultRatePerMin() int { return 20 }

// WeCom has only one credential, the Webhook (the key in the URL), and it does
// not support signing — the whole URL is the entire credential, with no other field to mask.
func (weComChannel) SecretKeys() []string { return []string{"webhook"} }

// WeCom has only the one Webhook field, which is both destination and credential, so there is no "credential left over after changing the address".
func (weComChannel) DestinationKeys() []string { return []string{"webhook"} }

func (weComChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("missing Webhook URL")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("invalid Webhook URL: %w", err)
	}
	return nil
}

func (c weComChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	// A digest batch can be very long (50 items × one line each + prefixes), easily exceeding 4096 bytes.
	// Truncation is done here rather than relying on a platform error: a rejection means the whole batch is lost, while truncation at least delivers the first several.
	content, kept := markdownBody(m, weComMarkdownLimit)
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]any{"content": content},
	}
	raw, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("failed to parse WeCom response: %w (%s)", err, snippet(raw))
	}
	if res.ErrCode != 0 {
		// 45009 is "API call exceeded the limit" — the platform's rate-limit
		// window rolls, so retrying after backoff is effective, hence explicitly
		// classified as retryable. Reaching here means the client rate_per_min is
		// set too aggressively; retrying is only a backstop, and the real fix is to lower this channel's rate limit.
		if res.ErrCode == 45009 {
			return 0, fmt.Errorf("WeCom rate limited %d: %s", res.ErrCode, res.ErrMsg)
		}
		// 93000 is an invalid webhook key — a permanent failure that a retry will not self-heal.
		return 0, Permanent(fmt.Errorf("WeCom returned error %d: %s", res.ErrCode, res.ErrMsg))
	}
	return kept, nil
}
