package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type DeepSeekAdapter = acpWorkerAdapter

func NewDeepSeekAdapter() *DeepSeekAdapter {
	return &DeepSeekAdapter{
		spawn:   defaultSpawnWorkerProcess,
		dialect: deepseekACPDialect{},
	}
}

type deepseekACPDialect struct{}

func (deepseekACPDialect) harnessID() string             { return harnesses.HarnessDeepSeek }
func (deepseekACPDialect) displayName() string           { return "DeepSeek" }
func (deepseekACPDialect) descriptor() AdapterDescriptor { return deepseekAdapterDescriptor() }
func (deepseekACPDialect) turnIDPrefix() string          { return "dshturn_" }
func (deepseekACPDialect) errorPrefix() string           { return "deepseek" }
func (deepseekACPDialect) initTimeout() time.Duration    { return 25 * time.Second }

func (deepseekACPDialect) launch(_ context.Context, spawn spawnProcessFunc, s *acpSession) (workerProcess, error) {
	return launchDeepSeek(spawn, s.openSpec)
}

func (deepseekACPDialect) clientCapabilities() map[string]any {
	return map[string]any{
		"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal": false,
	}
}

func (deepseekACPDialect) verifyInit(*acpSession, json.RawMessage) error { return nil }
func (deepseekACPDialect) sessionMeta(*acpSession) map[string]any        { return nil }
func (deepseekACPDialect) sessionMCPServers(*acpSession) []any           { return []any{} }

func (deepseekACPDialect) configureSession(ctx context.Context, s *acpSession, _ json.RawMessage) error {
	return s.applyDeepSeekOverrides(ctx, "", "")
}

func (deepseekACPDialect) configureTurn(ctx context.Context, s *acpSession, spec TurnStartSpec) error {
	return s.applyDeepSeekOverrides(ctx, spec.Model, spec.ReasoningEffort)
}

func (deepseekACPDialect) promptRolePrefix(roleHint string, firstTurn bool) string {
	return formatRoleHintPrefix(roleHint, firstTurn)
}

func (deepseekACPDialect) consumeInitialApprovalEventLocked(*acpSession) string { return "" }

func (deepseekACPDialect) awaitPromptReply(_ *acpSession, _ int64, replies <-chan rpcReply, active *acpActiveTurn) rpcReply {
	if active != nil && active.steerClosed != nil {
		close(active.steerClosed)
	}
	return <-replies
}

func (deepseekACPDialect) isFatalResumeError(error) bool { return false }

func (deepseekACPDialect) mapRPCError(code int, message string) error {
	return fmt.Errorf("rpc error %d: %s", code, firstLine(message, 240))
}

func (deepseekACPDialect) mapTurnErrorCode(error) string { return "deepseek_turn_failed" }

func (deepseekACPDialect) emitsVisibleDelta() bool { return false }

func (deepseekACPDialect) shouldAcceptSessionUpdateLocked(*acpSession, *acpActiveTurn, bool) bool {
	return true
}

func (deepseekACPDialect) handleServerRequest(s *acpSession, proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
	s.handleDeepSeekServerRequest(proc, rawID, method, params)
}

func (deepseekACPDialect) classifyUnknownStopReason(stopReason string) (state, code, msg string) {
	return TurnInterrupted, stopReason, fmt.Sprintf("DeepSeek stopped before completing the turn (stop_reason=%s); any partial output was preserved.", stopReason)
}

func launchDeepSeek(spawn spawnProcessFunc, spec ThreadOpenSpec) (workerProcess, error) {
	perm := "read-only"
	if spec.AccessMode == harnesses.AccessWorkspaceWrite {
		perm = "workspace-write"
	}
	env := applyReadOnlyGitEnv(spec.AccessMode, spec.WorkspaceRoot, spec.NodeHome,
		sanitizedWorkerEnvWith(map[string]string{"DSH_PERMISSION_MODE": perm}))
	return spawn(spec.Executable, []string{"--profile", "acp"}, spec.WorkspaceRoot, env)
}

func (s *acpSession) resolveEffectiveModel(turnOverride string) string {
	if want := strings.TrimSpace(turnOverride); want != "" {
		return s.resolveModelOption(want)
	}
	if want := strings.TrimSpace(s.openSpec.Model); want != "" {
		return s.resolveModelOption(want)
	}
	s.mu.Lock()
	native := s.nativeModel
	s.mu.Unlock()
	return s.resolveModelOption(native)
}

func (s *acpSession) resolveEffectiveEffort(turnOverride string) string {
	if want := strings.TrimSpace(turnOverride); want != "" {
		return s.resolveEffortOption(want)
	}
	if want := strings.TrimSpace(s.openSpec.ReasoningEffort); want != "" {
		return s.resolveEffortOption(want)
	}
	s.mu.Lock()
	native := s.nativeEffort
	s.mu.Unlock()
	return s.resolveEffortOption(native)
}

func (s *acpSession) applyDeepSeekOverrides(ctx context.Context, modelReq, effortReq string) error {
	if resolvedModel := s.resolveEffectiveModel(modelReq); resolvedModel != "" {
		s.mu.Lock()
		changed := resolvedModel != s.currentModel
		sid := s.sessionID
		s.mu.Unlock()
		if changed {
			raw, err := s.request(ctx, "session/set_config_option", map[string]any{
				"sessionId": sid,
				"configId":  "model",
				"value":     resolvedModel,
			})
			if err != nil {
				return fmt.Errorf("deepseek set model failed: %w", err)
			}
			s.syncConfigAfterSet("model", resolvedModel, raw)
		}
	}
	if resolvedEffort := s.resolveEffectiveEffort(effortReq); resolvedEffort != "" {
		s.mu.Lock()
		changed := resolvedEffort != s.currentEffort
		sid := s.sessionID
		s.mu.Unlock()
		if changed {
			raw, err := s.request(ctx, "session/set_config_option", map[string]any{
				"sessionId": sid,
				"configId":  "reasoning_effort",
				"value":     resolvedEffort,
			})
			if err != nil {
				return fmt.Errorf("deepseek set reasoning_effort failed: %w", err)
			}
			s.syncConfigAfterSet("reasoning_effort", resolvedEffort, raw)
		}
	}
	return nil
}

func (s *acpSession) syncConfigAfterSet(configID, appliedValue string, raw json.RawMessage) {
	var resp struct {
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seenTarget := false
	if len(raw) > 0 && json.Unmarshal(raw, &resp) == nil && len(resp.ConfigOptions) > 0 {
		s.indexConfigOptionsLocked(resp.ConfigOptions, false)
		for _, opt := range resp.ConfigOptions {
			if opt.ID == configID && opt.CurrentValue != "" {
				seenTarget = true
				break
			}
		}
	}
	if !seenTarget {
		switch configID {
		case "model":
			s.currentModel = appliedValue
		case "reasoning_effort":
			s.currentEffort = appliedValue
		}
	}
}
