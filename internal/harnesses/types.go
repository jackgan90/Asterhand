package harnesses

import (
	"runtime"
	"time"
)

const (
	HarnessAntigravity = "antigravity"
	HarnessCodex       = "codex"
	HarnessClaudeCode  = "claude-code"
	HarnessDeepSeek    = "deepseek-harness"
)

const (
	AccessReadOnly       = "read_only"
	AccessWorkspaceWrite = "workspace_write"
)

const (
	ServiceTierInherit  = "inherit"
	ServiceTierStandard = "standard"
	ServiceTierFast     = "fast"
)

const (
	ProtectionOSSandbox       = "os_sandbox_enforced"
	ProtectionHarnessRestrict = "harness_tool_restricted"
	ProtectionUnsupported     = "unsupported"
)

type Capabilities struct {
	SupportsCaller             bool     `json:"supports_caller"`
	SupportsWorker             bool     `json:"supports_worker"`
	CallerManaged              bool     `json:"caller_managed"`
	WorkerManaged              bool     `json:"worker_managed"`
	ReadOnlyLevel              string   `json:"read_only_level"`
	WorkspaceWriteLevel        string   `json:"workspace_write_level"`
	HasNativeFileTools         bool     `json:"has_native_file_tools,omitempty"`
	SupportsAutoApproval       bool     `json:"supports_auto_approval"`
	SupportsSteer              bool     `json:"supports_steer"`
	SupportsMemoryControl      bool     `json:"supports_memory_control" description:"Whether this harness has native cross-session memory that can be disabled per worker via memory_mode"`
	SupportsModelCatalog       bool     `json:"supports_model_catalog" description:"Whether this harness supports read-only native model catalog discovery via harnesses_models"`
	SupportsContextSource      bool     `json:"supports_context_source" description:"Whether this harness supports safe read-only point-in-time context extraction on the current platform"`
	SupportsContextReceive     bool     `json:"supports_context_receive" description:"Whether this harness supports receiving a frozen point-in-time context snapshot on Turn 1"`
	SupportsDesktopPanel       bool     `json:"-"`
	SupportsDesktopPanelReview bool     `json:"-"`
	ReasoningEfforts           []string `json:"reasoning_efforts,omitempty"`
	ServiceTiers               []string `json:"service_tiers,omitempty" description:"Supported explicit worker service_tier values for this harness (omit or inherit always keeps native/worker defaults)"`
	WorkerNoticeKey            string   `json:"worker_notice_key,omitempty"`
}

func StaticCapabilities(harnessID string) (Capabilities, bool) {
	isWin := runtime.GOOS == "windows"
	switch harnessID {
	case HarnessAntigravity:
		readOnly := ProtectionHarnessRestrict
		if isWin {
			readOnly = ProtectionOSSandbox
		}
		return Capabilities{
			SupportsCaller:             true,
			SupportsWorker:             true,
			CallerManaged:              true,
			WorkerManaged:              true,
			ReadOnlyLevel:              readOnly,
			WorkspaceWriteLevel:        ProtectionHarnessRestrict,
			HasNativeFileTools:         true,
			SupportsAutoApproval:       true,
			SupportsSteer:              true,
			SupportsMemoryControl:      false,
			SupportsModelCatalog:       true,
			SupportsContextSource:      isWin,
			SupportsContextReceive:     true,
			SupportsDesktopPanel:       true,
			SupportsDesktopPanelReview: false,
			ReasoningEfforts:           []string{"low", "medium", "high", "xhigh", "max"},
		}, true
	case HarnessCodex:
		return Capabilities{
			SupportsCaller:             true,
			SupportsWorker:             true,
			CallerManaged:              true,
			WorkerManaged:              true,
			ReadOnlyLevel:              ProtectionOSSandbox,
			WorkspaceWriteLevel:        ProtectionOSSandbox,
			HasNativeFileTools:         true,
			SupportsAutoApproval:       true,
			SupportsSteer:              true,
			SupportsMemoryControl:      true,
			SupportsModelCatalog:       true,
			SupportsContextSource:      isWin,
			SupportsContextReceive:     true,
			SupportsDesktopPanel:       true,
			SupportsDesktopPanelReview: true,
			ReasoningEfforts:           []string{"low", "medium", "high", "xhigh"},
			ServiceTiers:               []string{ServiceTierStandard, ServiceTierFast},
		}, true
	case HarnessClaudeCode:
		readOnly := ProtectionHarnessRestrict
		if isWin {
			readOnly = ProtectionOSSandbox
		}
		return Capabilities{
			SupportsCaller:         true,
			SupportsWorker:         true,
			CallerManaged:          true,
			WorkerManaged:          true,
			ReadOnlyLevel:          readOnly,
			WorkspaceWriteLevel:    ProtectionHarnessRestrict,
			HasNativeFileTools:     true,
			SupportsAutoApproval:   true,
			SupportsSteer:          true,
			SupportsMemoryControl:  true,
			SupportsModelCatalog:   true,
			SupportsContextSource:  isWin,
			SupportsContextReceive: true,
			ReasoningEfforts:       []string{"low", "medium", "high", "xhigh", "max"},
		}, true
	case HarnessDeepSeek:
		return Capabilities{
			SupportsCaller:         true,
			SupportsWorker:         true,
			CallerManaged:          false,
			WorkerManaged:          true,
			ReadOnlyLevel:          ProtectionHarnessRestrict,
			WorkspaceWriteLevel:    ProtectionHarnessRestrict,
			HasNativeFileTools:     true,
			SupportsAutoApproval:   false,
			SupportsSteer:          false,
			SupportsMemoryControl:  false,
			SupportsModelCatalog:   false,
			SupportsContextSource:  false,
			SupportsContextReceive: true,
			ReasoningEfforts:       []string{"off", "low", "high", "max"},
		}, true
	default:
		return Capabilities{}, false
	}
}

func KnownHarnessIDs() []string {
	return []string{HarnessAntigravity, HarnessCodex, HarnessClaudeCode, HarnessDeepSeek}
}

type DelegatedWorkspace struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	RootPath      string    `json:"root_path"`
	MaxAccessMode string    `json:"max_access_mode"`
	CreatedAt     time.Time `json:"created_at"`
}

type ManagedMCPRecord struct {
	ConfigPath string    `json:"config_path,omitempty"`
	Command    string    `json:"command,omitempty"`
	Args       []string  `json:"args,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
}

type HarnessPolicy struct {
	ID                  string            `json:"id"`
	ManualPath          string            `json:"manual_path,omitempty"`
	GeneralToolsEnabled bool              `json:"general_tools_enabled"`
	CollabCallerEnabled bool              `json:"collab_caller_enabled"`
	DesktopPanelEnabled bool              `json:"desktop_panel_enabled,omitempty"`
	CollabWorkerEnabled bool              `json:"collab_worker_enabled"`
	AllowWorkspaceWrite bool              `json:"allow_workspace_write"`
	CredentialHash      string            `json:"credential_hash,omitempty"`
	CredentialIssuedAt  time.Time         `json:"credential_issued_at,omitempty"`
	ManagedMCP          *ManagedMCPRecord `json:"managed_mcp,omitempty"`
	LastObservedMCP     string            `json:"last_observed_mcp,omitempty"`
	LastReconcileError  string            `json:"last_reconcile_error,omitempty"`
	LastReconcileAt     time.Time         `json:"last_reconcile_at,omitempty"`
}

type State struct {
	Schema    int                      `json:"schema"`
	Revision  string                   `json:"revision"`
	Harnesses map[string]HarnessPolicy `json:"harnesses"`
}

type HarnessView struct {
	ID                     string       `json:"id"`
	Capabilities           Capabilities `json:"capabilities"`
	Detected               bool         `json:"detected"`
	Version                string       `json:"version,omitempty"`
	ExecutablePath         string       `json:"executable_path,omitempty"`
	ManualPath             string       `json:"manual_path,omitempty"`
	GeneralToolsEnabled    bool         `json:"general_tools_enabled"`
	CollabCallerEnabled    bool         `json:"collab_caller_enabled"`
	DesktopPanelEnabled    bool         `json:"-"` // Display preference, exposed only in Web settings.
	CollabWorkerEnabled    bool         `json:"collab_worker_enabled"`
	AllowWorkspaceWrite    bool         `json:"allow_workspace_write"`
	CallerCredentialActive bool         `json:"caller_credential_active" description:"Whether Asterhand has issued a local MCP caller token for this harness to call Asterhand (true only when general_tools_enabled or collab_caller_enabled is enabled; unrelated to the harness's own LLM credentials)"`
	MCPDesired             bool         `json:"mcp_desired"`
	MCPObserved            string       `json:"mcp_observed"`
	MCPConfigPath          string       `json:"mcp_config_path,omitempty"`
	LastReconcileError     string       `json:"last_reconcile_error,omitempty"`
}

type StatusView struct {
	Revision  string        `json:"revision"`
	Harnesses []HarnessView `json:"harnesses"`
}

type WorkerPolicySnapshot struct {
	Enabled             bool
	AllowWorkspaceWrite bool
	ManualPath          string
	Epoch               uint64
}

type CollabPolicySnapshot struct {
	CallerEnabled       bool
	CallerCredActive    bool
	CollabCallerEpoch   uint64
	WorkerEnabled       bool
	AllowWorkspaceWrite bool
	WorkerManualPath    string
	WorkerEpoch         uint64
	WorkerDisableEpoch  uint64
	WorkerWriteEpoch    uint64
}

func AccessModeRank(mode string) int {
	switch mode {
	case AccessReadOnly:
		return 1
	case AccessWorkspaceWrite:
		return 2
	default:
		return 0
	}
}
