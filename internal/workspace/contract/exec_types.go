package contract

// ExecStartRequest starts a sandboxed script session owned by an active exec_command call.
type ExecStartRequest struct {
	CallID           string            `json:"id"`
	Command          string            `json:"command"`
	Workdir          string            `json:"workdir,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	YieldMs          *int              `json:"yield_ms,omitempty"`
	TimeoutSec       int               `json:"timeout_sec,omitempty"`
	Escalated        bool              `json:"escalated,omitempty"`
	EscalationReason string            `json:"escalation_reason,omitempty"`
	ExternalPaths    []string          `json:"external_paths,omitempty"`
}

// ExecApprovalWaitRequest long-polls for a pending user escalation decision.
type ExecApprovalWaitRequest struct {
	CallID     string `json:"id"`
	ApprovalID string `json:"approval_id"`
	WaitMs     *int   `json:"wait_ms,omitempty"`
}

// ExecPollRequest polls output/status for a background or finished script session.
type ExecPollRequest struct {
	CallID    string `json:"id"`
	SessionID string `json:"session_id"`
	Offset    *int64 `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	WaitMs    *int   `json:"wait_ms,omitempty"`
}

// ExecControlRequest queries status, logs, or lists sessions for process_control.
type ExecControlRequest struct {
	CallID    string `json:"id"`
	Action    string `json:"subaction"`
	SessionID string `json:"session_id,omitempty"`
	Offset    int64  `json:"offset"`
	Limit     int    `json:"limit,omitempty"`
}

// ExecKillRequest terminates either a session by session_id or the foreground session for call id.
type ExecKillRequest struct {
	CallID    string `json:"id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Reason    string `json:"detail,omitempty"`
}

// ExecSessionSummary describes public status of one script execution session.
type ExecSessionSummary struct {
	SessionID    string `json:"session_id"`
	Status       string `json:"status"`
	ExitCode     int    `json:"exit_code,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	TotalBytes   int64  `json:"total_bytes"`
	Truncated    bool   `json:"truncated,omitempty"`
	Escalated    bool   `json:"escalated,omitempty"`
	ApprovalMode string `json:"approval_mode,omitempty"`
	TLSHint      string `json:"tls_hint,omitempty"`
	Warning      string `json:"warning,omitempty"`
}

// ExecResult is returned to the OpenClaw workspace plugin for exec_command and process_control.
type ExecResult struct {
	Status              string               `json:"status"`
	SessionID           string               `json:"session_id,omitempty"`
	ApprovalID          string               `json:"approval_id,omitempty"`
	Output              string               `json:"output,omitempty"`
	NextOffset          int64                `json:"next_offset,omitempty"`
	TotalBytes          int64                `json:"total_bytes,omitempty"`
	Truncated           bool                 `json:"truncated,omitempty"`
	ExitCode            int                  `json:"exit_code,omitempty"`
	DurationMs          int64                `json:"duration_ms,omitempty"`
	Reason              string               `json:"reason,omitempty"`
	TLSHint             string               `json:"tls_hint,omitempty"`
	Warning             string               `json:"warning,omitempty"`
	RulePersistError    string               `json:"rule_persist_error,omitempty"`
	Escalated           bool                 `json:"escalated,omitempty"`
	ApprovalMode        string               `json:"approval_mode,omitempty"`
	UserApproved        bool                 `json:"user_approved,omitempty"`
	ApprovalDecision    string               `json:"approval_decision,omitempty"`
	ApprovalWaitMs      int64                `json:"approval_wait_ms,omitempty"`
	EscalationAvailable bool                 `json:"escalation_available,omitempty"`
	EscalationDenied    bool                 `json:"escalation_denied,omitempty"`
	Sessions            []ExecSessionSummary `json:"sessions,omitempty"`
}
