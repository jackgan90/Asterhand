package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type antigravitySessionState struct {
	models             map[string]string // legacy variant IDs advertised by the current session
	modes              map[string]bool   // available ACP mode IDs advertised by the current session
	modelDefaultEffort map[string]string // first-observed default thought_level per base model
	systemPromptAppend bool
	effectiveApproval  string
	approvalEmitted    bool
}

func (s *acpSession) agyStateLocked() *antigravitySessionState {
	if st, ok := s.dialectState.(*antigravitySessionState); ok && st != nil {
		return st
	}
	st := &antigravitySessionState{}
	s.dialectState = st
	return st
}

func (s *acpSession) agySessionMeta() map[string]any {
	s.mu.Lock()
	rh := strings.TrimSpace(s.roleHint)
	s.mu.Unlock()
	if rh == "" {
		return nil
	}
	return map[string]any{
		"antigravity": map[string]any{
			"systemPrompt": map[string]any{
				"append": rh,
			},
		},
	}
}

func (s *acpSession) configureAgySession(ctx context.Context, raw json.RawMessage) error {
	var info struct {
		SessionID string `json:"sessionId"`
		Models    struct {
			Available []struct {
				ID string `json:"modelId"`
			} `json:"availableModels"`
		} `json:"models"`
		Modes struct {
			CurrentModeID string `json:"currentModeId"`
			Available     []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		} `json:"modes"`
		Config []acpConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return err
	}
	if info.SessionID != "" && info.SessionID != s.sessionID {
		return errors.New("native_session_unrecoverable: Antigravity returned a different session")
	}

	models := make(map[string]string, len(info.Models.Available))
	for _, m := range info.Models.Available {
		if m.ID != "" {
			models[strings.ToLower(m.ID)] = m.ID
		}
	}
	modes := make(map[string]bool, len(info.Modes.Available))
	for _, m := range info.Modes.Available {
		if m.ID != "" {
			modes[strings.ToLower(m.ID)] = true
		}
	}
	currentMode := strings.TrimSpace(info.Modes.CurrentModeID)
	hasEffort := false
	for _, opt := range info.Config {
		switch opt.ID {
		case "mode":
			if opt.CurrentValue != "" {
				currentMode = opt.CurrentValue
			}
			for _, o := range opt.Options {
				if o.Value != "" {
					modes[strings.ToLower(o.Value)] = true
				}
			}
		case "thought_level":
			hasEffort = true
		}
	}

	targetMode, effectiveApproval := resolveAgyTargetMode(s.openSpec.AccessMode, s.openSpec.ApprovalMode, modes)

	s.mu.Lock()
	st := s.agyStateLocked()
	st.models = models
	st.modes = modes
	st.effectiveApproval = effectiveApproval
	st.approvalEmitted = false
	if st.modelDefaultEffort == nil {
		st.modelDefaultEffort = map[string]string{}
	}
	if !hasEffort {
		s.currentEffort = ""
		s.effortOptions = nil
	} else if s.currentModel != "" && s.currentEffort != "" {
		k := strings.ToLower(s.currentModel)
		if _, exists := st.modelDefaultEffort[k]; !exists {
			st.modelDefaultEffort[k] = s.currentEffort
		}
	}
	s.mu.Unlock()

	if targetMode != "" && currentMode != "" && !strings.EqualFold(currentMode, targetMode) {
		return s.setAgyOption(ctx, "mode", targetMode)
	}
	return nil
}

func resolveAgyTargetMode(accessMode, approvalMode string, modes map[string]bool) (acpMode, effectiveApproval string) {
	if accessMode != harnesses.AccessWorkspaceWrite {
		return "default", ApprovalModeDenyEscalation
	}
	switch strings.TrimSpace(approvalMode) {
	case "", ApprovalModeAuto:
		if modes["auto"] {
			return "auto", ApprovalModeAuto
		}
		if modes["accept-edits"] {
			return "accept-edits", ApprovalModeAskHuman
		}
		return "default", ApprovalModeAskHuman
	case ApprovalModeAskHuman:
		if modes["accept-edits"] {
			return "accept-edits", ApprovalModeAskHuman
		}
		return "default", ApprovalModeAskHuman
	case ApprovalModeStrictDeny:
		return "default", ApprovalModeStrictDeny
	default:
		return "default", ApprovalModeAskHuman
	}
}

func (s *acpSession) setAgyOption(ctx context.Context, id, value string) error {
	s.mu.Lock()
	sid := s.sessionID
	s.mu.Unlock()
	raw, err := s.request(ctx, "session/set_config_option", map[string]string{
		"sessionId": sid, "configId": id, "value": value,
	})
	if err != nil {
		return fmt.Errorf("Antigravity set %s failed: %w", id, err)
	}
	var res struct {
		Config []acpConfigOption `json:"configOptions"`
	}
	if json.Unmarshal(raw, &res) == nil && len(res.Config) != 0 {
		if id == "model" {
			// Clear stale thought_level options when changing models; models without
			// selectable thinking levels must not inherit the prior model's options.
			s.mu.Lock()
			s.effortOptions = nil
			s.currentEffort = ""
			s.mu.Unlock()
		}
		s.indexConfigOptions(res.Config, false)
		if id == "model" {
			s.mu.Lock()
			st := s.agyStateLocked()
			if st.modelDefaultEffort == nil {
				st.modelDefaultEffort = map[string]string{}
			}
			if s.currentModel != "" && s.currentEffort != "" {
				k := strings.ToLower(s.currentModel)
				if _, exists := st.modelDefaultEffort[k]; !exists {
					st.modelDefaultEffort[k] = s.currentEffort
				}
			}
			s.mu.Unlock()
		}
		for _, opt := range res.Config {
			if opt.ID == id && strings.EqualFold(opt.CurrentValue, value) {
				return nil
			}
		}
	}
	return fmt.Errorf("Antigravity did not confirm %s=%s", id, value)
}

func (s *acpSession) applyAgyOverrides(ctx context.Context, turnModel, turnEffort string) error {
	s.mu.Lock()
	st := s.agyStateLocked()
	requested := firstNonEmpty(turnModel, s.openSpec.Model, s.nativeModel)
	variant := st.models[strings.ToLower(requested)]
	curModel := s.currentModel
	modelOpts := make(map[string]string, len(s.modelOptions))
	for k, v := range s.modelOptions {
		modelOpts[k] = v
	}
	s.mu.Unlock()

	base := s.resolveModelOption(requested)
	variantEffort := ""
	if variant != "" && modelOpts[strings.ToLower(base)] == "" && !hasMapValue(modelOpts, base) {
		// Split catalog variant IDs (e.g. gemini-4-neon-low -> base gemini-4-neon + low)
		// only when the base model is explicitly advertised by this live session.
		if pos := strings.LastIndexByte(variant, '-'); pos > 0 {
			if canon := modelOpts[strings.ToLower(variant[:pos])]; canon != "" {
				base, variantEffort = canon, variant[pos+1:]
			}
		}
	}
	if base != "" && base != curModel {
		if !hasMapValue(modelOpts, base) {
			return fmt.Errorf("unsupported Antigravity model %q", requested)
		}
		if err := s.setAgyOption(ctx, "model", base); err != nil {
			return err
		}
	}

	s.mu.Lock()
	effortOpts := make(map[string]string, len(s.effortOptions))
	for k, v := range s.effortOptions {
		effortOpts[k] = v
	}
	curModelAfter := s.currentModel
	curEffort := s.currentEffort
	nativeModel := s.nativeModel
	nativeEffort := s.nativeEffort
	modelDefaultEffort := ""
	if st := s.agyStateLocked(); st.modelDefaultEffort != nil {
		modelDefaultEffort = st.modelDefaultEffort[strings.ToLower(curModelAfter)]
	}
	workerEffort := s.openSpec.ReasoningEffort
	s.mu.Unlock()

	// Models without selectable thought_level (e.g. Orchestrator) should not fail on
	// an inherited worker default when the turn omitted reasoning_effort.
	if len(effortOpts) == 0 && strings.TrimSpace(turnEffort) == "" {
		return nil
	}
	effort := firstNonEmpty(workerEffort, variantEffort)
	if turnModel != "" && variantEffort != "" {
		effort = variantEffort
	}
	effort = s.resolveEffortOption(firstNonEmpty(turnEffort, effort))
	if effort == "" {
		if strings.EqualFold(curModelAfter, nativeModel) && hasMapValue(effortOpts, nativeEffort) {
			effort = nativeEffort
		} else if hasMapValue(effortOpts, modelDefaultEffort) {
			effort = modelDefaultEffort
		} else if hasMapValue(effortOpts, nativeEffort) {
			effort = nativeEffort
		}
	}
	if effort != "" && effort != curEffort {
		if !hasMapValue(effortOpts, effort) {
			return fmt.Errorf("unsupported Antigravity thought_level %q for model %q", effort, base)
		}
		return s.setAgyOption(ctx, "thought_level", effort)
	}
	return nil
}

func hasMapValue(m map[string]string, target string) bool {
	if target == "" {
		return false
	}
	if m[strings.ToLower(target)] != "" {
		return true
	}
	for _, v := range m {
		if v == target {
			return true
		}
	}
	return false
}

func (s *acpSession) configureAgyTurn(ctx context.Context, spec TurnStartSpec) error {
	if err := s.applyAgyOverrides(ctx, spec.Model, spec.ReasoningEffort); err != nil {
		return err
	}
	if spec.OnConfigResolved == nil {
		return nil
	}
	s.mu.Lock()
	base, effort := s.currentModel, s.currentEffort
	variant := s.agyStateLocked().models[strings.ToLower(base+"-"+effort)]
	s.mu.Unlock()
	if variant != "" {
		return spec.OnConfigResolved(variant, effort)
	}
	return spec.OnConfigResolved(base, effort)
}
