// Package wire defines the pure JSON wire data transfer types shared between
// the notification service and desktop/IPC presenters.
package wire

import "time"

const (
	MaxVisible            = 3
	MaxWorkerInteractions = 32
	MaxWorkerSummaryBytes = 1024
	MaxWorkerCommandBytes = 32 << 10
)

type Completion struct {
	CommandID string    `json:"command_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Name      string    `json:"name,omitempty"`
	Result    string    `json:"result,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Started   time.Time `json:"started_at"`
	Ended     time.Time `json:"ended_at"`
	Elapsed   float64   `json:"elapsed_seconds"`
}

type Card struct {
	Completion
	ID       uint64 `json:"id"`
	Phase    string `json:"phase"`
	Count    uint64 `json:"count,omitempty"`
	Failed   uint64 `json:"failed,omitempty"`
	ErrorKey string `json:"error_key,omitempty"`
	Opening  bool   `json:"opening,omitempty"`
}

type WorkerOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type WorkerQuestion struct {
	ID       string         `json:"id"`
	Header   string         `json:"header,omitempty"`
	Question string         `json:"question"`
	Multi    bool           `json:"multi_select,omitempty"`
	IsOther  bool           `json:"is_other,omitempty"`
	IsSecret bool           `json:"is_secret,omitempty"`
	Required bool           `json:"required,omitempty"`
	Options  []WorkerOption `json:"options,omitempty"`
}

type WorkerInteraction struct {
	RequestID        string           `json:"request_id"`
	Kind             string           `json:"kind"` // approval | input
	WorkerID         string           `json:"worker_id"`
	WorkerAlias      string           `json:"worker_alias,omitempty"`
	WorkspaceRoot    string           `json:"workspace_root,omitempty"`
	HarnessID        string           `json:"harness_id"`
	TurnID           string           `json:"turn_id"`
	ToolName         string           `json:"tool_name,omitempty"`
	Summary          string           `json:"summary"`
	Command          string           `json:"command,omitempty"`
	Workdir          string           `json:"workdir,omitempty"`
	Paths            []string         `json:"paths,omitempty"`
	ReadPaths        []string         `json:"read_paths,omitempty"`
	WritePaths       []string         `json:"write_paths,omitempty"`
	NetworkRequested bool             `json:"network_requested,omitempty"`
	NetworkTarget    string           `json:"network_target,omitempty"`
	ScopeIncomplete  bool             `json:"scope_incomplete,omitempty"`
	DetailsTruncated bool             `json:"details_truncated,omitempty"`
	Reason           string           `json:"reason,omitempty"`
	RiskLevel        string           `json:"risk_level,omitempty"`
	HardRedline      bool             `json:"hard_redline,omitempty"`
	OutsideWorkspace bool             `json:"outside_workspace,omitempty"`
	AllowSessionOK   bool             `json:"allow_session_ok,omitempty"`
	EscalationNote   string           `json:"escalation_note,omitempty"`
	ExplicitRequired bool             `json:"explicit_required,omitempty"`
	Questions        []WorkerQuestion `json:"questions,omitempty"`
}

type WorkerActionEvent struct {
	RequestID string              `json:"request_id"`
	Decision  string              `json:"decision"`
	Text      string              `json:"text,omitempty"`
	Answers   map[string][]string `json:"answers,omitempty"`
}

type Snapshot struct {
	Revision     uint64              `json:"revision"`
	Cards        []Card              `json:"cards"`
	Interactions []WorkerInteraction `json:"interactions,omitempty"`
	Theme        string              `json:"theme"`
	Locale       string              `json:"locale"`
}

type Event struct {
	Kind         string             `json:"kind"`
	ID           uint64             `json:"id,omitempty"`
	Paused       bool               `json:"paused,omitempty"`
	Capacity     int                `json:"capacity,omitempty"`
	DurationMS   int64              `json:"duration_ms,omitempty"`
	WorkerAction *WorkerActionEvent `json:"worker_action,omitempty"`
}
