package notify

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Channel is an adapter for a notification channel. Implementations must be
// **stateless**: a single instance is reused concurrently across many channel
// configs, and credentials are always passed in via the cfg argument.
type Channel interface {
	// Kind returns the channel type identifier; it must match the registry key.
	Kind() string
	// Validate is called when saving a config to check required fields and
	// format. The returned error is shown directly to the configurer, so the
	// wording should say "which field is missing" rather than a vague
	// "invalid config".
	Validate(cfg map[string]any) error
	// Send delivers one message and returns the **number of items actually
	// delivered** along with an error.
	//
	// Why return a count: every platform caps message length, and a batch that
	// does not fit into a single aggregated message gets truncated. If the
	// caller unconditionally marks the whole batch as delivered, the truncated
	// items simply vanish — invisible in the message, shown as successful in the
	// delivery history, with no place left to notice that a finding was never
	// sent. By returning kept, the caller marks only the first kept items and
	// leaves the rest for the next batch.
	//
	// A returned error means delivery failed; a *PermanentError means it should
	// not be retried. On failure kept is meaningless and the caller should
	// ignore it.
	Send(ctx context.Context, cfg map[string]any, m Message) (int, error)
	// DefaultRatePerMin returns the platform's officially recommended per-minute
	// delivery cap, used as the default rate limit when creating a new channel
	// instance. Returns 0 when there is no known limit.
	DefaultRatePerMin() int
	// SecretKeys returns the config keys that hold credentials for this channel.
	// These values are masked when echoed by the API, and when an update sends
	// back a masked value the stored original is preserved. Only the
	// implementation knows which fields count as credentials (for WeCom the
	// entire webhook URL is the credential, while for DingTalk it is just the
	// secret within it), so this knowledge must come from the channel and cannot
	// be guessed by the layer above.
	SecretKeys() []string
	// DestinationKeys returns the config keys that decide "where the message is
	// sent" for this channel.
	//
	// Like SecretKeys, this is security-relevant: the destination address and
	// the credentials are two independent sets of fields. If we allowed
	// "change only the address, keep the credentials", anyone who can edit a
	// channel config could send the real stored credentials to a server they
	// control, rendering the config masking completely meaningless.
	// See PrepareConfigUpdate for details.
	DestinationKeys() []string
}

// registry is the channel registry. It deliberately uses an explicit literal
// instead of init() self-registration: this way "which channels exist" is
// visible in one place, and adding a channel surfaces omissions at compile time
// rather than relying on runtime side effects.
var registry = map[string]Channel{
	KindDingTalk: dingTalkChannel{},
	KindFeishu:   feishuChannel{},
	KindWeCom:    weComChannel{},
	KindWebhook:  webhookChannel{},
	KindTelegram: telegramChannel{},
	KindEmail:    emailChannel{},
}

// Get returns the channel implementation for the given type.
func Get(kind string) (Channel, bool) {
	c, ok := registry[kind]
	return c, ok
}

// ValidKind reports whether kind is a supported channel type.
func ValidKind(kind string) bool {
	_, ok := registry[kind]
	return ok
}

// Kinds returns all supported channel types in lexical order (for a stable UI dropdown).
func Kinds() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PermanentError marks a delivery failure that should not be retried: bad
// credentials, a target rejection, an invalid request body, etc.
// Retrying only makes sense for transient faults (network jitter, rate limits,
// peer 5xx); endlessly backing off and retrying a permanent failure will never
// succeed and only buries the real error in the retry log.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent marks err as a permanent failure. Returns nil when err is nil,
// which makes `return Permanent(someCheck())` convenient to write.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent reports whether the err chain carries the permanent-failure mark.
func IsPermanent(err error) bool {
	var pe *PermanentError
	return errors.As(err, &pe)
}

// ---- config-reading helpers ----
//
// Channel configs come from a JSONB column in the database; after decoding with
// encoding/json they are map[string]any, where numbers are always float64 and
// arrays are []any. These helpers unify that conversion and tolerate the type
// drift caused by users leaving fields blank in the UI (e.g. filling a port in
// as a string).

// cfgString reads a string config item, trimming surrounding whitespace — it is
// easy to pick up when copy-pasting from a web form.
func cfgString(cfg map[string]any, key string) string {
	v, ok := cfg[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// cfgInt reads an integer config item, accepting both float64 (the JSON default) and string sources.
func cfgInt(cfg map[string]any, key string) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// cfgBool reads a boolean config item, accepting the strings "true"/"1".
func cfgBool(cfg map[string]any, key string) bool {
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

// cfgStrings reads a string-array config item, trimming whitespace and dropping empty strings.
func cfgStrings(cfg map[string]any, key string) []string {
	raw, ok := cfg[key].([]any)
	if !ok {
		// Also accept a single string, convenient for form submission with only one value.
		if s := cfgString(cfg, key); s != "" {
			return []string{s}
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cfgMap reads a string-map config item (e.g. custom HTTP headers), trimming keys and values and dropping empty keys.
func cfgMap(cfg map[string]any, key string) map[string]string {
	raw, ok := cfg[key].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		out[k] = s
	}
	return out
}
