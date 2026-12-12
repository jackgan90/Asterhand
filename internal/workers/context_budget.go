package workers

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	MaxCombinedPromptTextBytes   = 192 << 10 // 192 KiB combined text cap when prepending snapshot
	MaxWireFrameBytes            = 256 << 10 // Hard wire frame cap across all adapters
	CreateMinPromptHeadroomBytes = 16 << 10  // 16 KiB minimum prompt headroom asserted at create
	WireEnvelopeReserveBytes     = 4 << 10   // 4 KiB bounded runtime dynamic envelope reserve
)

// TurnWireEstimateInput holds all known turn fields measured through Go's
// standard json.Marshal encoder before create/send admission.
type TurnWireEstimateInput struct {
	HarnessID          string
	AccessMode         string
	ApprovalMode       string
	SessionAutoApprove bool
	WorkspaceRoot      string
	RoleHint           string
	FirstTurn          bool
	Model              string
	ReasoningEffort    string
	Prompt             string
}

func prependContextSnapshot(snapshotXML, userPrompt string) string {
	return strings.TrimSpace(snapshotXML) + "\n\n" + userPrompt
}

func acpRolePrefix(harnessID, roleHint string, firstTurn bool) string {
	// Antigravity injects role_hint natively via ACP _meta.antigravity.systemPrompt.append;
	// only DeepSeek Harness prepends role_hint to the first user prompt.
	if !firstTurn || harnessID != harnesses.HarnessDeepSeek {
		return ""
	}
	rh := strings.TrimSpace(roleHint)
	if rh == "" {
		return ""
	}
	return "[Role Instructions]\n" + rh + "\n\n"
}

// measureEncodedTurnPayloadBytes encodes all known turn fields using the exact
// same Go json.Marshal structures (including \u0026/\u003c/\u003e escaping) as
// the runtime adapters. Bounded dynamic runtime fields (threadId/sessionId,
// RPC id, clientUserMessageId) are covered separately by WireEnvelopeReserveBytes.
func measureEncodedTurnPayloadBytes(in TurnWireEstimateInput) (int, error) {
	var frame any
	switch in.HarnessID {
	case harnesses.HarnessCodex:
		spec := TurnStartSpec{
			WorkspaceRoot:      in.WorkspaceRoot,
			AccessMode:         in.AccessMode,
			ApprovalMode:       in.ApprovalMode,
			SessionAutoApprove: in.SessionAutoApprove,
			Prompt:             in.Prompt,
			Model:              in.Model,
			ReasoningEffort:    in.ReasoningEffort,
		}
		plan := codexTurnConfigPlan{
			wantModel:  strings.TrimSpace(in.Model),
			wantEffort: strings.ToLower(strings.TrimSpace(in.ReasoningEffort)),
			sendModel:  strings.TrimSpace(in.Model) != "",
			sendEffort: strings.TrimSpace(in.ReasoningEffort) != "",
		}
		frame = map[string]any{
			"id":     1,
			"method": "turn/start",
			"params": buildCodexTurnStartParams("", spec, plan),
		}
	case harnesses.HarnessClaudeCode:
		frame = map[string]any{
			"type": "user",
			"message": map[string]any{
				"role":    "user",
				"content": in.Prompt,
			},
		}
	case harnesses.HarnessDeepSeek, harnesses.HarnessAntigravity:
		promptText := acpRolePrefix(in.HarnessID, in.RoleHint, in.FirstTurn) + in.Prompt
		frame = map[string]any{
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
	default:
		frame = map[string]any{"prompt": in.Prompt}
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return 0, err
	}
	return len(b) + 1, nil
}

func validateCreateSnapshotBudget(harnessID, accessMode, approvalMode, workspaceRoot, roleHint, modelName, effort, snapshotXML string) error {
	prefix := acpRolePrefix(harnessID, roleHint, true)
	minTextLen := len(prefix) + len(strings.TrimSpace(snapshotXML)) + 2 + CreateMinPromptHeadroomBytes
	if minTextLen > MaxCombinedPromptTextBytes {
		return automation.Fail("prompt_too_large", fmt.Sprintf("Context snapshot plus target prefix leaves less than %d KiB prompt headroom within %d KiB limit", CreateMinPromptHeadroomBytes>>10, MaxCombinedPromptTextBytes>>10))
	}
	headroom := strings.Repeat("a", CreateMinPromptHeadroomBytes)
	wireBytes, err := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{
		HarnessID:       harnessID,
		AccessMode:      accessMode,
		ApprovalMode:    approvalMode,
		WorkspaceRoot:   workspaceRoot,
		RoleHint:        roleHint,
		FirstTurn:       true,
		Model:           modelName,
		ReasoningEffort: effort,
		Prompt:          prependContextSnapshot(snapshotXML, headroom),
	})
	if err != nil {
		return automation.Fail("prompt_too_large", "Unable to measure encoded turn payload size")
	}
	if wireBytes+WireEnvelopeReserveBytes > MaxWireFrameBytes {
		return automation.Fail("prompt_too_large", fmt.Sprintf("Encoded Turn 1 wire frame estimate (%d bytes + %d reserve) exceeds %d byte limit; reduce max_bytes or role_hint", wireBytes, WireEnvelopeReserveBytes, MaxWireFrameBytes))
	}
	return nil
}

func validateSendSnapshotBudget(w Worker, effectiveModel, turnEffort, snapshotXML, composedPrompt string) (string, error) {
	firstTurn := w.NativeSessionID == ""
	combined := prependContextSnapshot(snapshotXML, composedPrompt)
	prefix := acpRolePrefix(w.HarnessID, w.RoleHint, firstTurn)
	if len(prefix)+len(combined) > MaxCombinedPromptTextBytes {
		return "", automation.Fail("prompt_too_large", fmt.Sprintf("Combined context snapshot and prompt (%d bytes) exceeds %d KiB limit", len(prefix)+len(combined), MaxCombinedPromptTextBytes>>10))
	}
	wireBytes, err := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{
		HarnessID:          w.HarnessID,
		AccessMode:         w.AccessMode,
		ApprovalMode:       w.EffectiveApprovalMode,
		SessionAutoApprove: w.SessionAutoApprove,
		WorkspaceRoot:      w.WorkspaceRoot,
		RoleHint:           w.RoleHint,
		FirstTurn:          firstTurn,
		Model:              effectiveModel,
		ReasoningEffort:    turnEffort,
		Prompt:             combined,
	})
	if err != nil {
		return "", automation.Fail("prompt_too_large", "Unable to measure encoded turn payload size")
	}
	if wireBytes+WireEnvelopeReserveBytes > MaxWireFrameBytes {
		return "", automation.Fail("prompt_too_large", fmt.Sprintf("Encoded Turn 1 wire frame estimate (%d bytes + %d reserve) exceeds %d byte limit", wireBytes, WireEnvelopeReserveBytes, MaxWireFrameBytes))
	}
	return combined, nil
}
