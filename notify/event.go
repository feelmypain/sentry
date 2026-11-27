package notify

// Snapshot is the contract for the notification_events.snapshot JSONB column.
// The writer is the finding-persistence transaction in the db layer; the
// readers are the delivery engine and filter matching in the server layer. The
// definition lives in this package because it is a "notification domain"
// payload: db only serializes it and does not understand the field meanings.
//
// Why findings fields are stored redundantly rather than looked up at render
// time: a finding can later be renamed, reclassified, or have its status
// changed, while the pushed content should reflect the conclusion **at the time
// of the event** — a look-up would yield the dangerously misleading "later
// downgraded to low". It also means fan-out and rendering need not JOIN the
// findings/tasks/assets tables.
type Snapshot struct {
	// Event type: finding_created / finding_status_changed
	Kind      string  `json:"kind"`
	FindingID int64   `json:"finding_id"`
	TaskID    int64   `json:"task_id"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	AssetIDs  []int64 `json:"asset_ids"`
	// Non-empty only when kind=finding_status_changed.
	FromStatus string `json:"from_status,omitempty"`
	ToStatus   string `json:"to_status,omitempty"`
}

// Item is a single finding pending push, for channel rendering.
type Item struct {
	FindingID int64
	Name      string
	VulnClass string
	Severity  string
	Summary   string
	// Assets is the resolved asset display names (e.g. domain/IP). Populated by
	// the server layer — this package does not touch the database and cannot get
	// the names.
	Assets []string
	// DetailURL is the back-link to the finding detail; empty means public_base_url is unset, and it is omitted at render time.
	DetailURL string
	// For status-change events only; when both are non-empty it renders as "Pending → Fixed".
	FromStatus string
	ToStatus   string
}

// IsStatusChange reports whether the item is a status-change event.
func (i Item) IsStatusChange() bool { return i.FromStatus != "" || i.ToStatus != "" }

// Title returns the item's display title: the manually assigned name first,
// falling back to the vulnclass, and a placeholder when both are empty — it
// never outputs an empty title.
func (i Item) Title() string {
	if i.Name != "" {
		return i.Name
	}
	if i.VulnClass != "" {
		return i.VulnClass
	}
	return "(unnamed finding)"
}

// Message is the complete content of one channel send.
type Message struct {
	// Length 1 for a single push; a whole batch for a digest push.
	// An empty slice is invalid; the caller must guarantee at least one item.
	Items []Item
	// When Batch=true, render as a digest message (different title, with the time window and item count).
	Batch bool
	// WindowMinutes is the digest period (minutes), used only when Batch=true for the "in the last N minutes" wording.
	// Deliberately passed in explicitly from config rather than computing time.Since at render time: keeping rendering deterministic makes it testable.
	WindowMinutes int
	// HomeURL is the platform dashboard address (the global public_base_url); empty means no dashboard entry is included.
	HomeURL string
}
