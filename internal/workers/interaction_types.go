package workers

import (
	"context"
	"time"
)

const (
	InteractionApproval = "approval"
	InteractionInput    = "input"
)

const (
	DecisionAllowOnce    = "allow_once"
	DecisionAllowSession = "allow_session"
	DecisionDeny         = "deny"
	DecisionCancelTurn   = "cancel_turn"
	DecisionAnswer       = "answer"
)

type InteractionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type InteractionQuestion struct {
	ID       string              `json:"id"`
	Header   string              `json:"header,omitempty"`
	Question string              `json:"question"`
	Multi    bool                `json:"multi_select,omitempty"`
	IsOther  bool                `json:"is_other,omitempty"`
	IsSecret bool                `json:"is_secret,omitempty"`
	Required bool                `json:"required,omitempty"`
	Options  []InteractionOption `json:"options,omitempty"`
}

type InteractionView struct {
	RequestID        string                `json:"request_id"`
	Kind             string                `json:"kind"` // approval | input
	WorkerID         string                `json:"worker_id"`
	WorkerAlias      string                `json:"worker_alias,omitempty"`
	WorkspaceID      string                `json:"workspace_id"`
	WorkspaceRoot    string                `json:"workspace_root,omitempty"`
	HarnessID        string                `json:"harness_id"`
	TurnID           string                `json:"turn_id"`
	ToolName         string                `json:"tool_name,omitempty"`
	Summary          string                `json:"summary"`
	Command          string                `json:"command,omitempty"`
	Paths            []string              `json:"paths,omitempty"`
	Reason           string                `json:"reason,omitempty"`
	RiskLevel        string                `json:"risk_level,omitempty"` // low | medium | high | critical
	HardRedline      bool                  `json:"hard_redline,omitempty"`
	OutsideWorkspace bool                  `json:"outside_workspace,omitempty"`
	AllowSessionOK   bool                  `json:"allow_session_ok,omitempty"`
	ExplicitRequired bool                  `json:"explicit_required,omitempty"`
	Questions        []InteractionQuestion `json:"questions,omitempty"`
	VisibleToHuman   bool                  `json:"visible_to_human"`
	ClaimedByCaller  bool                  `json:"claimed_by_caller,omitempty"`
	EscalateAt       *time.Time            `json:"escalate_at,omitempty"`
	EscalationNote   string                `json:"escalation_note,omitempty"`
	DeferCount       int                   `json:"defer_count,omitempty"`
	CreatedAt        time.Time             `json:"created_at"`
	DetailsTruncated bool                  `json:"details_truncated,omitempty" description:"True when heavy interaction details (command, paths, or questions) were omitted or shortened to fit batch response budget"`
	InspectHint      string                `json:"inspect_hint,omitempty" description:"Guidance for fetching full interaction details for this turn when details_truncated is true"`
}

type InteractionRequest struct {
	Kind             string
	ToolName         string
	Summary          string
	Command          string
	Workdir          string
	Paths            []string
	ReadPaths        []string
	WritePaths       []string
	NetworkRequested bool
	NetworkTarget    string
	BroadScope       bool
	ScopeIncomplete  bool
	Reason           string
	NativeOptions    []string
	ExplicitRequired bool
	Questions        []InteractionQuestion
}

// InteractionDetails carries full human-inspection fields for Web and desktop
// panel views without changing the public CLI/MCP InteractionView schema.
type InteractionDetails struct {
	InteractionView
	Workdir          string
	ReadPaths        []string
	WritePaths       []string
	NetworkRequested bool
	NetworkTarget    string
	ScopeIncomplete  bool
}

type InteractionDecision struct {
	Decision string              `json:"decision"` // allow_once | allow_session | deny | cancel_turn | answer
	Message  string              `json:"message,omitempty"`
	Answers  map[string][]string `json:"answers,omitempty"`
	Text     string              `json:"text,omitempty"`
	Actor    string              `json:"actor,omitempty"` // human | caller | policy | timeout
}

type InteractionHandler func(ctx context.Context, req InteractionRequest) (InteractionDecision, error)
