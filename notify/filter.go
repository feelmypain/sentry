package notify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Filter is the contract for the notification_channels.filter JSONB column: the filter conditions of a channel instance.
// All fields are optional, and absence means "no filtering" — which is exactly the fallback semantics for malformed config, see ParseFilter.
type Filter struct {
	// MinSeverity is the minimum severity threshold (low/medium/high/critical); empty = no threshold.
	MinSeverity string `json:"min_severity"`
	// TaskIDs / AssetIDs being an empty array means unlimited; non-empty requires the event to intersect it.
	TaskIDs  []int64 `json:"task_ids"`
	AssetIDs []int64 `json:"asset_ids"`
	// VulnClassInclude being empty means accept all; non-empty requires vulnclass to hit any of its keywords.
	// VulnClassExclude excludes on hitting any keyword (exclude takes precedence over include).
	// Matching is a case-insensitive substring — safer than regex: a user's bad regex will not silently disable the channel.
	VulnClassInclude []string `json:"vulnclass_include"`
	VulnClassExclude []string `json:"vulnclass_exclude"`
	// OnStatusChange decides whether this channel receives finding status-change events (meaningful only in realtime mode).
	OnStatusChange bool `json:"on_status_change"`
}

// ParseFilter parses a channel's filter config.
//
// **Never returns an error.** This is a deliberate design choice: malformed
// filter config always degrades to a zero-value Filter (= no filtering = match
// all), because for a vulnerability notification system, **pushing one extra is
// far better than silently dropping a critical one**. Making a parse failure
// mean "do not push" would hand the user a channel that looks configured but
// pushes nothing — the worst failure mode.
func ParseFilter(raw []byte) Filter {
	var f Filter
	if len(raw) == 0 {
		return f
	}
	// On parse failure f stays at its zero value, i.e. no filtering.
	_ = json.Unmarshal(raw, &f)
	return f
}

// ValidMinSeverity reports whether s is a valid severity threshold (an empty string means no threshold).
func ValidMinSeverity(s string) bool {
	if s == "" {
		return true
	}
	_, ok := severityRank[s]
	return ok
}

// Validate checks the fields of the filter config whose **values are restricted**, for use when saving a channel.
//
// Why it must be caught at write time: Match's verdict for an unknown threshold
// is `rank >= 0`, which is always true — meaning a single typo in min_severity
// ("hgih") **silently disables** the filter and turns it into "push all". This
// aligns with the package's "better over-push than under-push" trade-off (it
// does not drop), but the consequence is a user who thinks they are doing tiered
// pushing while actually flooding the group with every finding, with no sign
// that they misconfigured it. This kind of "silent degradation" is exactly what
// should be caught at the entry point.
//
// Note that Validate is used only on the **write** path. The read path still
// uses ParseFilter's lenient semantics, so a bad value already present in
// historical data does not make the whole channel unreadable.
func (f Filter) Validate() error {
	if !ValidMinSeverity(f.MinSeverity) {
		return fmt.Errorf("minimum severity %q is invalid; options: low / medium / high / critical, or leave empty for no limit", f.MinSeverity)
	}
	return nil
}

// Match decides whether an event should be delivered to a channel with the given filter conditions.
//
// **Never returns an error**, for the same reason as ParseFilter: any internal
// anomaly is treated as "match".
// Decision order: event type → severity threshold → task/asset scope → vulnclass keywords.
func Match(f Filter, s Snapshot) bool {
	// Status-change events are received only by channels that explicitly enable
	// them. Off by default, because the vast majority of users expect "push" to
	// mean "a new finding was discovered", not a running log tracking every status transition.
	if s.Kind == EventFindingStatusChanged && !f.OnStatusChange {
		return false
	}
	if !AtLeast(s.Severity, f.MinSeverity) {
		return false
	}
	if len(f.TaskIDs) > 0 && !slices.Contains(f.TaskIDs, s.TaskID) {
		return false
	}
	if len(f.AssetIDs) > 0 && !intersectsInt(f.AssetIDs, s.AssetIDs) {
		return false
	}
	// Exclude takes precedence: hitting any exclude keyword drops it, even if the include list also matches.
	if len(f.VulnClassExclude) > 0 && containsAnyFold(s.VulnClass, f.VulnClassExclude) {
		return false
	}
	if len(f.VulnClassInclude) > 0 && !containsAnyFold(s.VulnClass, f.VulnClassInclude) {
		return false
	}
	return true
}

func intersectsInt(a, b []int64) bool {
	// A linear scan over small sets suffices; both sides are on the order of
	// "a few dozen hand-picked entries", and building a map costs more than it saves.
	for _, v := range b {
		if slices.Contains(a, v) {
			return true
		}
	}
	return false
}

// containsAnyFold reports whether s contains any of the keywords (case-insensitive).
func containsAnyFold(s string, keywords []string) bool {
	lower := strings.ToLower(s)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
