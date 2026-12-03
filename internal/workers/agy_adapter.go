package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Both native harnesses speak ACP v1. Their launch, configuration, steering and
// permission policies differ, while the JSON-RPC transport and lifecycle are shared.
type acpWorkerAdapter struct {
	spawn spawnProcessFunc
	agy   *AntigravityAdapter
}

func (a *acpWorkerAdapter) HarnessID() string {
	if a != nil && a.agy != nil {
		return harnesses.HarnessAntigravity
	}
	return harnesses.HarnessDeepSeek
}

func (a *acpWorkerAdapter) localTurnID() string {
	prefix := "dshturn_"
	if a.agy != nil {
		prefix = "agyturn_"
	}
	return prefix + model.ID()[:12]
}

// AntigravityAdapter runs the installed official agy CLI through ACP v1.
type AntigravityAdapter struct {
	acpWorkerAdapter
	spawnAdmit spawnWithAdmitFunc
}

func (a *AntigravityAdapter) HarnessID() string { return harnesses.HarnessAntigravity }

func NewAntigravityAdapter() *AntigravityAdapter {
	a := &AntigravityAdapter{
		spawnAdmit: defaultSpawnWorkerProcessWithAdmit,
	}
	a.agy = a
	return a
}

func (a *AntigravityAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if a == nil || a.agy != a {
		return ThreadHandle{}, errors.New("antigravity adapter is not initialized")
	}
	return a.acpWorkerAdapter.OpenThread(ctx, spec)
}

func agyWorkerEnv() []string {
	return sanitizedWorkerEnvWith(map[string]string{
		"ASTERHAND_MANAGED_WORKER":  "1",
		"ASTERHAND_MANAGED_HARNESS": harnesses.HarnessAntigravity,
	})
}

func isAntigravityGUIExecutable(exe string) bool {
	return strings.EqualFold(filepath.Base(strings.TrimSpace(exe)), "antigravity.exe")
}

func (s *deepseekSession) acpErrorPrefix() string {
	if s.adapter != nil && s.adapter.agy != nil {
		return "antigravity"
	}
	return "deepseek"
}

var errAgyLoginRequired = errors.New("Antigravity requires sign-in through the official agy CLI")

func (s *deepseekSession) acpRPCError(code int, message string) error {
	if s.adapter != nil && s.adapter.agy != nil {
		lower := strings.ToLower(message)
		if code == -32000 && (strings.Contains(lower, "authentication required") || strings.Contains(lower, "not logged in")) {
			return errAgyLoginRequired
		}
	}
	return fmt.Errorf("rpc error %d: %s", code, firstLine(message, 240))
}

func (s *deepseekSession) launchACP(ctx context.Context, spawn spawnProcessFunc) (workerProcess, error) {
	spec := s.openSpec
	if s.adapter != nil && s.adapter.agy != nil {
		a := s.adapter.agy
		return a.launch(ctx, spawn, s)
	}
	perm := "read-only"
	if spec.AccessMode == harnesses.AccessWorkspaceWrite {
		perm = "workspace-write"
	}
	env := sanitizedWorkerEnvWith(map[string]string{"DSH_PERMISSION_MODE": perm})
	return spawn(spec.Executable, []string{"--profile", "acp"}, spec.WorkspaceRoot, env)
}

const agyReadOnlyAgentName = "asterhand-ro"

const agyReadOnlyAgentProfile = `---
name: asterhand-ro
description: Read-only collaborator for inspecting code, searching files, and reading git state.
mainAgent: true
subagent: false
tools:
  - read_file
  - run_command
  - ask_question
  - search_web
---
You are operating in read-only mode. Inspect project files, search code, check git status/diff/log, and ask clarifying questions as needed, without modifying files or running mutating commands.
`

func (a *AntigravityAdapter) launch(ctx context.Context, spawn spawnProcessFunc, s *deepseekSession) (workerProcess, error) {
	spec := s.openSpec
	if isAntigravityGUIExecutable(spec.Executable) {
		return nil, errors.New("Antigravity worker requires the official agy CLI executable, not the desktop Antigravity.exe app")
	}
	if spec.AccessMode != harnesses.AccessReadOnly && spec.AccessMode != harnesses.AccessWorkspaceWrite {
		return nil, errors.New("unsupported_access_mode: unknown Antigravity access mode")
	}
	if spec.MemoryMode == MemoryModeDisabled {
		return nil, errors.New("unsupported_memory_mode: Antigravity ACP does not expose per-worker memory isolation")
	}

	args := []string{"acp", "--stdio", "--process-per-session"}
	roAgentDir := ""
	if spec.AccessMode == harnesses.AccessReadOnly {
		dir, err := createAgyReadOnlyAgentDir()
		if err != nil {
			return nil, fmt.Errorf("prepare antigravity read-only agent: %w", err)
		}
		roAgentDir = dir
		args = append(args, "--add-dir", roAgentDir, "--agent", agyReadOnlyAgentName)
	}

	var (
		proc workerProcess
		err  error
	)
	if spec.AdmitResume != nil && a.spawn == nil {
		fn := a.spawnAdmit
		if fn == nil {
			fn = defaultSpawnWorkerProcessWithAdmit
		}
		proc, err = fn(spec.Executable, args, spec.WorkspaceRoot, agyWorkerEnv(), func(p workerProcess, resume func() error) error {
			return spec.AdmitResume(ctx, p, resume)
		})
	} else {
		proc, err = spawn(spec.Executable, args, spec.WorkspaceRoot, agyWorkerEnv())
		if err == nil && spec.AdmitResume != nil {
			if aErr := spec.AdmitResume(ctx, proc, func() error { return nil }); aErr != nil {
				_ = proc.Kill()
				proc, err = nil, aErr
			}
		}
	}
	if err != nil {
		if roAgentDir != "" {
			removeTempDirWithRetry(roAgentDir)
		}
		return nil, err
	}
	if roAgentDir != "" {
		go func() {
			<-proc.Done()
			removeTempDirWithRetry(roAgentDir)
		}()
	}
	return proc, nil
}

func createAgyReadOnlyAgentDir() (string, error) {
	dir, err := os.MkdirTemp("", "asterhand-agy-ro-")
	if err != nil {
		return "", err
	}
	agentsDir := filepath.Join(dir, ".agents", "agents")
	if err := os.MkdirAll(agentsDir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(agentsDir, agyReadOnlyAgentName+".md"), []byte(agyReadOnlyAgentProfile), 0600); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (s *deepseekSession) verifyAgyInit(raw json.RawMessage) error {
	var init struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			Meta struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(raw, &init) != nil || init.ProtocolVersion != 1 {
		return errors.New("unsupported Antigravity ACP protocol version")
	}
	s.mu.Lock()
	s.agySystemPromptAppend = init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	s.mu.Unlock()
	return nil
}

func (s *deepseekSession) acpInitParams() map[string]any {
	clientCaps := map[string]any{
		"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal": false,
	}
	if s.adapter != nil && s.adapter.agy != nil {
		clientCaps["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	return map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": clientCaps,
		"clientInfo":         map[string]any{"name": "asterhand", "version": "1.0"},
	}
}

func (s *deepseekSession) acpSessionParams(resume bool) map[string]any {
	params := map[string]any{
		"cwd":        s.openSpec.WorkspaceRoot,
		"mcpServers": []any{},
	}
	if resume {
		params["sessionId"] = s.sessionID
	}
	if meta := s.agySessionMeta(); meta != nil {
		params["_meta"] = meta
	}
	return params
}

func (s *deepseekSession) agySessionMeta() map[string]any {
	if s.adapter == nil || s.adapter.agy == nil {
		return nil
	}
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

func (s *deepseekSession) configureAgySession(ctx context.Context, raw json.RawMessage) error {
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
	s.agyModels = models
	s.agyModes = modes
	s.agyEffectiveApproval = effectiveApproval
	s.agyApprovalEmitted = false
	if s.agyModelDefaultEffort == nil {
		s.agyModelDefaultEffort = map[string]string{}
	}
	if !hasEffort {
		s.currentEffort = ""
		s.effortOptions = nil
	} else if s.currentModel != "" && s.currentEffort != "" {
		k := strings.ToLower(s.currentModel)
		if _, exists := s.agyModelDefaultEffort[k]; !exists {
			s.agyModelDefaultEffort[k] = s.currentEffort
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

func (s *deepseekSession) setAgyOption(ctx context.Context, id, value string) error {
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
			if s.agyModelDefaultEffort == nil {
				s.agyModelDefaultEffort = map[string]string{}
			}
			if s.currentModel != "" && s.currentEffort != "" {
				k := strings.ToLower(s.currentModel)
				if _, exists := s.agyModelDefaultEffort[k]; !exists {
					s.agyModelDefaultEffort[k] = s.currentEffort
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

func (s *deepseekSession) applyAgyOverrides(ctx context.Context, turnModel, turnEffort string) error {
	s.mu.Lock()
	requested := firstNonEmpty(turnModel, s.openSpec.Model, s.nativeModel)
	variant := s.agyModels[strings.ToLower(requested)]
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
	if s.agyModelDefaultEffort != nil {
		modelDefaultEffort = s.agyModelDefaultEffort[strings.ToLower(curModelAfter)]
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

func (s *deepseekSession) configureTurn(ctx context.Context, spec TurnStartSpec) error {
	if err := s.applyConfigOverrides(ctx, spec.Model, spec.ReasoningEffort); err != nil {
		return err
	}
	if s.adapter == nil || s.adapter.agy == nil || spec.OnConfigResolved == nil {
		return nil
	}
	s.mu.Lock()
	base, effort := s.currentModel, s.currentEffort
	variant := s.agyModels[strings.ToLower(base+"-"+effort)]
	s.mu.Unlock()
	if variant != "" {
		return spec.OnConfigResolved(variant, effort)
	}
	return spec.OnConfigResolved(base, effort)
}

type agySteerHandoff struct {
	ctx         context.Context
	sid         string
	text        string
	checkCaller func() error
	res         chan error
}

type steerCallerCheckKey struct{}

func withSteerCallerCheck(ctx context.Context, fn func() error) context.Context {
	if fn == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, steerCallerCheckKey{}, fn)
}

func steerCallerCheck(ctx context.Context) func() error {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(steerCallerCheckKey{}).(func() error)
	return fn
}

func (s *deepseekSession) steerBeforeWriteGuard(active *deepseekActiveTurn, checkCaller func() error) error {
	s.mu.Lock()
	turnCtx := active.turnCtx
	beforeWrite := active.beforeWriteFrame
	checkPolicy := s.openSpec.CheckPolicy
	s.mu.Unlock()
	if turnCtx != nil && turnCtx.Err() != nil {
		return errors.New("antigravity turn is cancelled or no longer active")
	}
	if checkCaller != nil {
		if err := checkCaller(); err != nil {
			return err
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return err
		}
	}
	if checkPolicy != nil {
		if err := checkPolicy(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.proc == nil || s.active != active || active.interrupted || active.cancelSent || active.blockedCode != "" {
		return errors.New("antigravity turn is cancelled or no longer active")
	}
	if active.currentPromptID != 0 {
		if _, ok := s.pending[active.currentPromptID]; !ok {
			return errors.New("antigravity turn ended before steering was written")
		}
	}
	return nil
}

func (s *deepseekSession) waitPromptWithSteer(curID int64, replies <-chan rpcReply, active *deepseekActiveTurn) rpcReply {
	if active.steerClosed != nil {
		defer close(active.steerClosed)
	}
	var (
		pendingID      int64
		pendingRes     chan error
		pendingCtx     context.Context
		pendingCtxDone <-chan struct{}
	)
	replyPending := func(err error) {
		if pendingRes != nil {
			pendingRes <- err
			pendingRes = nil
		}
		pendingCtx = nil
		pendingCtxDone = nil
	}
	defer func() {
		replyPending(errors.New("antigravity turn ended before steering was accepted"))
	}()
	for {
		select {
		case rep := <-replies:
			if pendingID != 0 && rep.id == pendingID {
				pendingID = 0
				if rep.err != nil {
					replyPending(rep.err)
					continue
				}
				replyPending(nil)
				return rep
			}
			if curID != 0 && rep.id != 0 && rep.id != curID {
				continue
			}
			if pendingID == 0 {
				return rep
			}
			if rep.err != nil {
				replyPending(rep.err)
				return rep
			}
			// agy acp resolved the superseded prompt RPC first in wire order to
			// hand turn completion ownership over to the concurrent steer prompt.
			replyPending(nil)
			s.mu.Lock()
			active.currentPromptID = pendingID
			s.mu.Unlock()
			curID = pendingID
			pendingID = 0
		case <-pendingCtxDone:
			// Caller wait deadline expired, but the steer prompt is already on the wire:
			// return timeout to caller while continuing to track pendingID until settled.
			replyPending(pendingCtx.Err())
		case h := <-active.steerReq:
			if pendingID != 0 {
				h.res <- errors.New("antigravity previous steer is still settling")
				continue
			}
			select {
			case rep := <-replies:
				if curID == 0 || rep.id == 0 || rep.id == curID {
					h.res <- errors.New("antigravity turn ended before steering was accepted")
					return rep
				}
			default:
			}
			steerID, _, err := s.dispatchPromptWithGuard(h.ctx, h.sid, h.text, 0, active.promptReplies, func() error {
				return s.steerBeforeWriteGuard(active, h.checkCaller)
			})
			if err != nil {
				h.res <- err
				continue
			}
			pendingID = steerID
			pendingRes = h.res
			pendingCtx = h.ctx
			if h.ctx != nil {
				pendingCtxDone = h.ctx.Done()
			}
		}
	}
}

// SteerTurn sends a concurrent ACP session/prompt on the active Antigravity turn.
// agy acp natively steers the running turn and hands completion ownership from the
// prior prompt RPC to the new one.
func (a *AntigravityAdapter) SteerTurn(ctx context.Context, handle ThreadHandle, nativeTurnID, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("steer text is required")
	}
	sess, ok := handle.ProcessRef.(*deepseekSession)
	if !ok || sess == nil {
		return errors.New("antigravity session is not active")
	}
	checkCaller := steerCallerCheck(ctx)
	sess.mu.Lock()
	active := sess.active
	sid := sess.sessionID
	checkPolicy := sess.openSpec.CheckPolicy
	var beforeWrite func() error
	if active != nil {
		beforeWrite = active.beforeWriteFrame
	}
	running := sess.proc != nil && !sess.closed && active != nil && !active.interrupted && !active.cancelSent &&
		(nativeTurnID == "" || active.turnID == nativeTurnID)
	sess.mu.Unlock()
	if !running {
		return errors.New("antigravity turn is no longer running")
	}
	if checkCaller != nil {
		if err := checkCaller(); err != nil {
			return err
		}
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return err
		}
	}
	if checkPolicy != nil {
		if err := checkPolicy(); err != nil {
			return err
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	steerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	handoff := agySteerHandoff{
		ctx:         steerCtx,
		sid:         sid,
		text:        text,
		checkCaller: checkCaller,
		res:         make(chan error, 1),
	}
	select {
	case active.steerReq <- handoff:
	case <-active.steerClosed:
		return errors.New("antigravity turn ended before steering was accepted")
	case <-steerCtx.Done():
		return steerCtx.Err()
	}
	select {
	case err := <-handoff.res:
		return err
	case <-active.steerClosed:
		select {
		case err := <-handoff.res:
			return err
		default:
			return errors.New("antigravity turn ended before steering was accepted")
		}
	case <-steerCtx.Done():
		select {
		case err := <-handoff.res:
			return err
		default:
			return steerCtx.Err()
		}
	}
}
