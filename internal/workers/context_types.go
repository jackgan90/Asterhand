package workers

import "time"

const (
	SnapshotPending           = "pending"
	SnapshotDispatched        = "dispatched"
	SnapshotDelivered         = "delivered"
	SnapshotDeliveryUncertain = "delivery_uncertain"
	SnapshotExpired           = "expired"
)

// ContextSnapshotView projects the live status and bounded metadata of a
// worker's frozen context snapshot (never exposing the raw snapshot body).
type ContextSnapshotView struct {
	SnapshotID         string     `json:"snapshot_id"`
	Status             string     `json:"status"`
	SourceHarness      string     `json:"source_harness"`
	SourceRef          string     `json:"source_ref,omitempty"`
	SourceWindows      int        `json:"source_windows,omitempty"`
	CompactionMode     string     `json:"compaction_mode,omitempty"`
	TurnsIncluded      int        `json:"turns_included,omitempty"`
	TurnsOmitted       int        `json:"turns_omitted,omitempty"`
	SourceTurnsExpired bool       `json:"source_turns_expired,omitempty"`
	ByteLen            int        `json:"byte_len"`
	BodyPurged         bool       `json:"body_purged,omitempty"`
	Truncated          bool       `json:"truncated,omitempty"`
	BudgetVersion      int        `json:"budget_version,omitempty"`
	Warnings           []string   `json:"warnings,omitempty"`
	AttemptTurnID      string     `json:"attempt_turn_id,omitempty"`
	DeliveredTurnID    string     `json:"delivered_turn_id,omitempty"`
	DeliveredAt        *time.Time `json:"delivered_at,omitempty"`
	FrozenAt           time.Time  `json:"frozen_at"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	Hint               string     `json:"hint,omitempty"`
}

// CreateContextSummary is the immutable snapshot metadata recorded in
// workers_create receipts and operation reconciliation lookups.
type CreateContextSummary struct {
	SnapshotID     string `json:"snapshot_id"`
	SourceMode     string `json:"source_mode"`
	SourceHarness  string `json:"source_harness"`
	FrozenBytes    int    `json:"frozen_bytes"`
	SourceWindows  int    `json:"source_windows,omitempty"`
	CompactionMode string `json:"compaction_mode,omitempty"`
	Truncated      bool   `json:"truncated,omitempty"`
}

// ContextSourceSpec carries validated context extraction parameters into Service.Create.
type ContextSourceSpec struct {
	Mode            string
	SourceHarness   string
	SourceSessionID string
	SourceWorkerID  string
	SourceTurnID    string
	SourceCallID    string
	MaxBytes        int
	UserHome        string
}
