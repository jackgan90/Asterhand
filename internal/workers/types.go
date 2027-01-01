package workers

import (
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

var errTurnStateStale = errors.New("turn_state_stale")

const (
	WorkerIdle      = "idle"
	WorkerRunning   = "running"
	WorkerReconcile = "reconciliation_required"
	WorkerClosed    = "closed"
)

const (
	TurnPrepared         = "prepared"
	TurnRunning          = "running"
	TurnWaitingApproval  = "waiting_approval"
	TurnWaitingInput     = "waiting_input"
	TurnReconcile        = "reconciliation_required"
	TurnCompleted        = "completed"
	TurnInterrupted      = "interrupted"
	TurnCancelled        = "cancelled"
	TurnCancelledRevoked = "cancelled_authorization_revoked"
	TurnFailed           = "failed"
	TurnBlockedApproval  = "blocked_unsupported_approval"
	TurnBlockedUserInput = "blocked_unsupported_user_input"
)

const (
	ApprovalModeAuto           = "auto"
	ApprovalModeAskHuman       = "ask_human"
	ApprovalModeStrictDeny     = "strict_deny"
	ApprovalModeDenyEscalation = "deny_escalation"
)

const (
	MemoryModeDefault  = "default"
	MemoryModeDisabled = "disabled"
)

const (
	ServiceTierInherit  = harnesses.ServiceTierInherit
	ServiceTierStandard = harnesses.ServiceTierStandard
	ServiceTierFast     = harnesses.ServiceTierFast
)

func IsTurnTerminal(state string) bool {
	switch state {
	case TurnCompleted, TurnInterrupted, TurnCancelled, TurnCancelledRevoked,
		TurnFailed, TurnBlockedApproval, TurnBlockedUserInput:
		return true
	default:
		return false
	}
}

type Worker struct {
	ID                           string                `json:"worker_id"`
	WorkspaceID                  string                `json:"workspace_id"`
	WorkspaceRoot                string                `json:"workspace_root"`
	WorktreeKey                  string                `json:"worktree_key"`
	Alias                        string                `json:"alias,omitempty"`
	HarnessID                    string                `json:"harness_id"`
	AccessMode                   string                `json:"access_mode"`
	ApprovalMode                 string                `json:"approval_mode,omitempty"`
	EffectiveApprovalMode        string                `json:"effective_approval_mode,omitempty"`
	MemoryMode                   string                `json:"memory_mode,omitempty"`
	SessionAutoApprove           bool                  `json:"session_auto_approve,omitempty"`
	ProtectionLevel              string                `json:"protection_level"`
	RoleHint                     string                `json:"role_hint,omitempty"`
	Model                        string                `json:"model,omitempty"`
	ReasoningEffort              string                `json:"reasoning_effort,omitempty"`
	ServiceTier                  string                `json:"service_tier,omitempty"`
	State                        string                `json:"state"`
	SessionEpoch                 int                   `json:"session_epoch"`
	NativeSessionID              string                `json:"native_session_id,omitempty"`
	NativeDefaultsCaptured       bool                  `json:"native_defaults_captured,omitempty"`
	NativeDefaultModel           string                `json:"native_default_model,omitempty"`
	NativeDefaultReasoningEffort string                `json:"native_default_reasoning_effort,omitempty"`
	ActiveTurnID                 string                `json:"active_turn_id,omitempty"`
	LastTurnSeq                  int                   `json:"last_turn_seq,omitempty" description:"Highest turn sequence number assigned to this worker"`
	OperationID                  string                `json:"operation_id,omitempty"`
	OperationKey                 string                `json:"-"`
	ActorID                      string                `json:"actor_id,omitempty"`
	CreatedAt                    time.Time             `json:"created_at"`
	UpdatedAt                    time.Time             `json:"updated_at"`
	ClosedAt                     *time.Time            `json:"closed_at,omitempty"`
	Warnings                     []string              `json:"warnings,omitempty"`
	ContextSnapshot              *ContextSnapshotView  `json:"context_snapshot,omitempty"`
	CreateContextSummary         *CreateContextSummary `json:"-"`
	DetailsOmitted               []string              `json:"details_omitted,omitempty" description:"Field names omitted from this worker view (for example role_hint or warnings) to keep the response within budget; stored worker configuration is unchanged"`
}

// ServiceHooks allows the parent application to observe turn and retention
// lifecycles and inject OS-sandboxed read-only command execution without
// introducing circular or cross-layer package dependencies.
type ServiceHooks struct {
	// ActiveTurnsChanged signals a turn lifecycle change or a completed control
	// request. Progress, commentary and other streaming events do not trigger it.
	ActiveTurnsChanged func()

	// BeforePruneTerminalTurns runs before terminal turn summaries older than
	// SummaryRetention are deleted. It may reconcile pending non-terminal
	// receipts using expired turn records and return turn IDs whose summaries
	// must be retained if reconciliation persistence has not yet succeeded.
	BeforePruneTerminalTurns func(svc *Service, expired []Turn, now time.Time) (keepTurnIDs []string, err error)

	// ReadOnlyCommandRunner executes read-only shell commands inside a platform
	// OS write-restricted sandbox for harnesses without a native read-only shell
	// sandbox (Antigravity and Claude Code).
	ReadOnlyCommandRunner ReadOnlyCommandRunner
}

type VCSSnapshot struct {
	VCS                     string   `json:"vcs"`
	Branch                  string   `json:"branch,omitempty"`
	HeadCommit              string   `json:"head_commit,omitempty"`
	DirtyBaseline           bool     `json:"dirty_baseline"`
	ExternalChangesPossible bool     `json:"external_changes_possible"`
	StagedCount             int      `json:"staged_count"`
	UnstagedCount           int      `json:"unstaged_count"`
	UntrackedCount          int      `json:"untracked_count"`
	ChangedCount            int      `json:"changed_count,omitempty" description:"Count of changed porcelain entries in the worktree snapshot (changed_files lists at most 32 sample paths)"`
	ChangedCountLowerBound  bool     `json:"changed_count_lower_bound,omitempty" description:"True when changed_count is a lower bound because git status collapsed one or more untracked directories"`
	ChangedFiles            []string `json:"changed_files,omitempty"`
}

type Turn struct {
	// Only the original admission carries panel metadata, never stored turn bodies or replays.
	panel *panelAdmission
	// Populated on panel-linked terminal commits and PanelTurn reads only; never enters public Turn JSON.
	panelAnswerItemIDs  []string
	ID                  string           `json:"turn_id"`
	WorkerID            string           `json:"worker_id"`
	WorkspaceID         string           `json:"workspace_id"`
	HarnessID           string           `json:"harness_id"`
	TurnSeq             int              `json:"turn_seq,omitempty" description:"1-based sequence number of this turn within its worker, assigned at admission"`
	TurnSeqDerived      bool             `json:"turn_seq_derived,omitempty" description:"True when turn_seq was derived from start-time order because the turn predates stored sequence numbers"`
	PromptPreview       string           `json:"prompt_preview,omitempty" description:"Single-line preview (at most 240 bytes) of the caller's original prompt; read the full prompt with workers_result(part=\"prompt\")"`
	PromptBytes         int              `json:"prompt_bytes,omitempty" description:"Byte length of the caller's original prompt; 0 when the turn predates prompt recording"`
	SessionEpoch        int              `json:"session_epoch"`
	OperationID         string           `json:"operation_id"`
	OperationKey        string           `json:"-"`
	ActorID             string           `json:"actor_id,omitempty"`
	CallerID            string           `json:"caller_id,omitempty"`
	ClientCorrelationID string           `json:"client_correlation_id"`
	NativeSessionID     string           `json:"native_session_id,omitempty"`
	NativeTurnID        string           `json:"native_turn_id,omitempty"`
	AccessMode          string           `json:"access_mode"`
	Model               string           `json:"model,omitempty"`
	ReasoningEffort     string           `json:"reasoning_effort,omitempty"`
	ServiceTier         string           `json:"service_tier,omitempty"`
	State               string           `json:"state"`
	RevocationRequested bool             `json:"revocation_requested,omitempty"`
	RevocationReason    string           `json:"revocation_reason,omitempty"`
	AnswerSource        string           `json:"answer_source,omitempty"`
	AnswerAvailable     bool             `json:"answer_available"`
	PartialOutput       string           `json:"partial_output,omitempty"`
	ResultBytes         int              `json:"result_bytes"`
	ResultTruncated     bool             `json:"result_truncated,omitempty" description:"True when the worker's raw final answer exceeded the 2 MiB storage cap and was truncated before persistence"`
	Progress            string           `json:"progress,omitempty"`
	ErrorCode           string           `json:"error_code,omitempty"`
	ErrorMessage        string           `json:"error_message,omitempty"`
	GitRef              string           `json:"git_ref,omitempty"`
	DiffBase            string           `json:"diff_base,omitempty"`
	BaselineVCS         *VCSSnapshot     `json:"baseline_vcs,omitempty"`
	AfterVCS            *VCSSnapshot     `json:"after_vcs,omitempty"`
	StartedAt           time.Time        `json:"started_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
	FinishedAt          *time.Time       `json:"finished_at,omitempty"`
	ElapsedSeconds      int              `json:"elapsed_seconds,omitempty"`
	IdleSeconds         int              `json:"idle_seconds,omitempty"`
	StreamEvents        int64            `json:"stream_events,omitempty"`
	StreamBytes         int64            `json:"stream_bytes,omitempty"`
	LatestCommentarySeq int64            `json:"latest_commentary_seq,omitempty"`
	PendingInteraction  *InteractionView `json:"pending_interaction,omitempty"`
	WriteLockRetained   bool             `json:"write_lock_retained,omitempty"`
	WriteLockRoot       string           `json:"write_lock_root,omitempty"`
	WriteLockKey        string           `json:"write_lock_key,omitempty"`
	WriteLockReason     string           `json:"write_lock_reason,omitempty"`
	HasSecretInput      bool             `json:"has_secret_input,omitempty"`
	ContextNotice       string           `json:"context_notice,omitempty" description:"Explicit notice when a previous context snapshot delivery was unconfirmed and this turn continues in a fresh session without shared context"`
}

type LogEntry struct {
	Seq        int64     `json:"seq"`
	Timestamp  time.Time `json:"timestamp"`
	Kind       string    `json:"kind"`
	ItemID     string    `json:"item_id,omitempty"`
	Phase      string    `json:"phase,omitempty"`
	Summary    string    `json:"summary"`
	ToolStatus string    `json:"tool_status,omitempty"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Truncated  bool      `json:"truncated,omitempty" description:"True when this log entry summary was shortened to fit the single-response budget"`
}
