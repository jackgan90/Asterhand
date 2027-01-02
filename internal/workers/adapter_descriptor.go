package workers

import (
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const defaultStartTurnTimeout = 30 * time.Second

// AdapterDescriptor declares static per-harness adapter metadata and protocol
// behavior flags used across Service without scattered harness-ID branches.
type AdapterDescriptor struct {
	HarnessID string

	SupportsTurnHistoryInspect bool
	SupportsSteering           bool
	SupportsHiddenModels       bool
	SupportsPanelView          bool
	SupportsPanelApproval      bool
	CommentarySeparatedByTools bool

	AllowMemoryDisabledWithoutControl bool
	RequiresWorkspaceWriteDACCheck    bool
	DeferTurnSettingsToSession        bool
	PrependRoleHintToFirstPrompt      bool

	StartTurnTimeout        time.Duration
	ContextAckOnStartReturn bool

	BuildWireEstimateFrame func(in TurnWireEstimateInput) any
	CheckWorkspaceACL      func(workspaceRoot string) []string
	ClassifyStartError     func(err error) string
}

// DescribedAdapter is optionally implemented by adapters to expose their
// declarative AdapterDescriptor.
type DescribedAdapter interface {
	Descriptor() AdapterDescriptor
}

func staticAdapterDescriptor(harnessID string) AdapterDescriptor {
	switch harnessID {
	case harnesses.HarnessCodex:
		return codexAdapterDescriptor()
	case harnesses.HarnessClaudeCode:
		return claudeAdapterDescriptor()
	case harnesses.HarnessDeepSeek:
		return deepseekAdapterDescriptor()
	case harnesses.HarnessAntigravity:
		return antigravityAdapterDescriptor()
	default:
		return AdapterDescriptor{
			HarnessID:                  harnessID,
			SupportsTurnHistoryInspect: true,
			StartTurnTimeout:           defaultStartTurnTimeout,
		}
	}
}

func codexAdapterDescriptor() AdapterDescriptor {
	return AdapterDescriptor{
		HarnessID:                  harnesses.HarnessCodex,
		SupportsTurnHistoryInspect: true,
		SupportsSteering:           true,
		SupportsHiddenModels:       true,
		SupportsPanelView:          true,
		SupportsPanelApproval:      true,
		StartTurnTimeout:           defaultStartTurnTimeout,
		ContextAckOnStartReturn:    true,
		BuildWireEstimateFrame:     buildCodexWireEstimateFrame,
	}
}

func claudeAdapterDescriptor() AdapterDescriptor {
	return AdapterDescriptor{
		HarnessID:                  harnesses.HarnessClaudeCode,
		SupportsTurnHistoryInspect: false,
		SupportsSteering:           true,
		SupportsPanelView:          true,
		SupportsPanelApproval:      true,
		StartTurnTimeout:           defaultStartTurnTimeout,
		BuildWireEstimateFrame:     buildClaudeWireEstimateFrame,
	}
}

func deepseekAdapterDescriptor() AdapterDescriptor {
	return AdapterDescriptor{
		HarnessID:                         harnesses.HarnessDeepSeek,
		SupportsTurnHistoryInspect:        false,
		SupportsSteering:                  false,
		CommentarySeparatedByTools:        true,
		AllowMemoryDisabledWithoutControl: true,
		RequiresWorkspaceWriteDACCheck:    true,
		PrependRoleHintToFirstPrompt:      true,
		StartTurnTimeout:                  defaultStartTurnTimeout,
		BuildWireEstimateFrame:            buildACPWireEstimateFrame(true),
		CheckWorkspaceACL:                 checkDeepSeekWorkspaceACL,
	}
}

func antigravityAdapterDescriptor() AdapterDescriptor {
	return AdapterDescriptor{
		HarnessID:                  harnesses.HarnessAntigravity,
		SupportsTurnHistoryInspect: false,
		SupportsSteering:           true,
		SupportsPanelView:          true,
		SupportsPanelApproval:      true,
		CommentarySeparatedByTools: true,
		DeferTurnSettingsToSession: true,
		StartTurnTimeout:           90 * time.Second,
		BuildWireEstimateFrame:     buildACPWireEstimateFrame(false),
		ClassifyStartError:         classifyAntigravityStartError,
	}
}

func (s *Service) descriptorFor(harnessID string) AdapterDescriptor {
	adapter := s.adapters[harnessID]
	if da, ok := adapter.(DescribedAdapter); ok {
		desc := da.Descriptor()
		if desc.StartTurnTimeout <= 0 {
			desc.StartTurnTimeout = defaultStartTurnTimeout
		}
		return desc
	}
	desc := staticAdapterDescriptor(harnessID)
	if adapter != nil {
		_, desc.SupportsSteering = adapter.(SteerAdapter)
		if ins, ok := adapter.(TurnHistoryInspector); ok {
			desc.SupportsTurnHistoryInspect = ins.SupportsTurnHistoryInspect()
		} else {
			desc.SupportsTurnHistoryInspect = true
		}
	}
	return desc
}

func (d AdapterDescriptor) startTimeout() time.Duration {
	if d.StartTurnTimeout > 0 {
		return d.StartTurnTimeout
	}
	return defaultStartTurnTimeout
}

func classifyAdapterStartError(desc AdapterDescriptor, err error, includePromptTooLarge bool) string {
	if err == nil {
		return "adapter_start_failed"
	}
	if desc.ClassifyStartError != nil {
		if code := desc.ClassifyStartError(err); code != "" {
			return code
		}
	}
	if includePromptTooLarge && strings.Contains(err.Error(), "prompt_too_large") {
		return "prompt_too_large"
	}
	if strings.Contains(err.Error(), "native_session_unrecoverable") {
		return "native_session_unrecoverable"
	}
	return "adapter_start_failed"
}

func classifyAntigravityStartError(err error) string {
	if errors.Is(err, errAgyLoginRequired) {
		return "login_required"
	}
	return ""
}

func buildCodexWireEstimateFrame(in TurnWireEstimateInput) any {
	spec := TurnStartSpec{
		WorkspaceRoot:      in.WorkspaceRoot,
		AccessMode:         in.AccessMode,
		ApprovalMode:       in.ApprovalMode,
		SessionAutoApprove: in.SessionAutoApprove,
		Prompt:             in.Prompt,
		Model:              in.Model,
		ReasoningEffort:    in.ReasoningEffort,
		ServiceTier:        in.ServiceTier,
	}
	plan := codexTurnConfigPlan{
		wantModel:  strings.TrimSpace(in.Model),
		wantEffort: strings.ToLower(strings.TrimSpace(in.ReasoningEffort)),
		sendModel:  strings.TrimSpace(in.Model) != "",
		sendEffort: strings.TrimSpace(in.ReasoningEffort) != "",
	}
	return map[string]any{
		"id":     1,
		"method": "turn/start",
		"params": buildCodexTurnStartParams("", spec, plan),
	}
}

func buildClaudeWireEstimateFrame(in TurnWireEstimateInput) any {
	return map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": in.Prompt,
		},
	}
}

func buildACPWireEstimateFrame(prependRoleHint bool) func(TurnWireEstimateInput) any {
	return func(in TurnWireEstimateInput) any {
		promptText := in.Prompt
		if prependRoleHint {
			promptText = formatRoleHintPrefix(in.RoleHint, in.FirstTurn) + promptText
		}
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "session/prompt",
			"params": map[string]any{
				"sessionId": "",
				"prompt": []map[string]any{
					{"type": "text", "text": promptText},
				},
			},
		}
	}
}
