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
)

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
	a.dialect = &antigravityACPDialect{adapter: a}
	return a
}

func (a *AntigravityAdapter) OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error) {
	if a == nil || a.dialect == nil {
		return ThreadHandle{}, errors.New("antigravity adapter is not initialized")
	}
	return a.acpWorkerAdapter.OpenThread(ctx, spec)
}

type antigravityACPDialect struct {
	adapter *AntigravityAdapter
}

func (*antigravityACPDialect) harnessID() string             { return harnesses.HarnessAntigravity }
func (*antigravityACPDialect) displayName() string           { return "Antigravity" }
func (*antigravityACPDialect) descriptor() AdapterDescriptor { return antigravityAdapterDescriptor() }
func (*antigravityACPDialect) turnIDPrefix() string          { return "agyturn_" }
func (*antigravityACPDialect) errorPrefix() string           { return "antigravity" }
func (*antigravityACPDialect) initTimeout() time.Duration {
	return 90 * time.Second // includes per-session worker and MCP startup
}

func (d *antigravityACPDialect) launch(ctx context.Context, spawn spawnProcessFunc, s *acpSession) (workerProcess, error) {
	return d.adapter.launch(ctx, spawn, s)
}

func (*antigravityACPDialect) clientCapabilities() map[string]any {
	return map[string]any{
		"fs":          map[string]any{"readTextFile": false, "writeTextFile": false},
		"terminal":    false,
		"elicitation": map[string]any{"form": map[string]any{}},
	}
}

func (*antigravityACPDialect) verifyInit(s *acpSession, initResult json.RawMessage) error {
	return s.verifyAgyInit(initResult)
}

func (*antigravityACPDialect) sessionMeta(s *acpSession) map[string]any {
	return s.agySessionMeta()
}

func (*antigravityACPDialect) sessionMCPServers(s *acpSession) []any {
	return s.agySessionMCPServers()
}

func (*antigravityACPDialect) configureSession(ctx context.Context, s *acpSession, raw json.RawMessage) error {
	return s.configureAgySession(ctx, raw)
}

func (*antigravityACPDialect) configureTurn(ctx context.Context, s *acpSession, spec TurnStartSpec) error {
	return s.configureAgyTurn(ctx, spec)
}

func (*antigravityACPDialect) promptRolePrefix(string, bool) string { return "" }

func (*antigravityACPDialect) consumeInitialApprovalEventLocked(s *acpSession) string {
	st := s.agyStateLocked()
	if st.effectiveApproval != "" && !st.approvalEmitted {
		st.approvalEmitted = true
		return st.effectiveApproval
	}
	return ""
}

func (*antigravityACPDialect) awaitPromptReply(s *acpSession, curID int64, replies <-chan rpcReply, active *acpActiveTurn) rpcReply {
	return s.waitAgyPromptWithSteer(curID, replies, active)
}

func (*antigravityACPDialect) isFatalResumeError(err error) bool {
	return errors.Is(err, errAgyLoginRequired)
}

func (*antigravityACPDialect) mapRPCError(code int, message string) error {
	lower := strings.ToLower(message)
	if code == -32000 && (strings.Contains(lower, "authentication required") || strings.Contains(lower, "not logged in")) {
		return errAgyLoginRequired
	}
	return fmt.Errorf("rpc error %d: %s", code, firstLine(message, 240))
}

func (*antigravityACPDialect) mapTurnErrorCode(err error) string {
	if errors.Is(err, errAgyLoginRequired) {
		return "login_required"
	}
	return "antigravity_turn_failed"
}

func (*antigravityACPDialect) emitsVisibleDelta() bool { return true }

func (*antigravityACPDialect) shouldAcceptSessionUpdateLocked(_ *acpSession, active *acpActiveTurn, sessionVerified bool) bool {
	return sessionVerified && active.dispatched.Load() && !active.interrupted
}

func (*antigravityACPDialect) handleServerRequest(s *acpSession, proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage) {
	s.handleAgyServerRequest(proc, rawID, method, params)
}

func (*antigravityACPDialect) classifyUnknownStopReason(string) (state, code, msg string) {
	return TurnInterrupted, "antigravity_unknown_stop_reason", "Antigravity returned an unrecognized stop reason. Any partial output was preserved."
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

var errAgyLoginRequired = errors.New("Antigravity requires sign-in through the official agy CLI")

const agyReadOnlyAgentName = "asterhand-ro"

const agyReadOnlyAgentProfile = `---
name: asterhand-ro
description: Read-only collaborator for inspecting code, searching files, and reading git state.
mainAgent: true
subagent: false
tools:
  - read_file
  - ask_question
  - search_web
---
You are operating in read-only mode. Prefer read_file for reading source files. For read-only shell commands (such as git status/diff/log/show, git -C, rg, pipes, or cross-repo queries), call MCP server asterhand_ro tool readonly_exec with JSON arguments {"command": "<powershell command>"} (optional "workdir", "timeout_seconds"); it runs inside an OS write-restricted sandbox where standard-ACL project and global files are write-protected. Do not modify files or Git configuration, request elevation, access private credentials, or call unrelated MCP servers. Report denied operations without retrying them.
`

func (s *acpSession) agySessionMCPServers() []any {
	if s == nil || s.openSpec.AccessMode != harnesses.AccessReadOnly || s.openSpec.ReadOnlyMCP == nil {
		return []any{}
	}
	ep := s.openSpec.ReadOnlyMCP
	if strings.TrimSpace(ep.URL) == "" || strings.TrimSpace(ep.BearerToken) == "" {
		return []any{}
	}
	return []any{
		map[string]any{
			"type": "http",
			"name": firstNonEmpty(ep.ServerName, ReadOnlyMCPServerName),
			"url":  ep.URL,
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + ep.BearerToken},
			},
		},
	}
}

func (a *AntigravityAdapter) launch(ctx context.Context, spawn spawnProcessFunc, s *acpSession) (workerProcess, error) {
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

	env := applyReadOnlyGitEnv(spec.AccessMode, spec.WorkspaceRoot, spec.NodeHome, agyWorkerEnv())
	var (
		proc workerProcess
		err  error
	)
	if spec.AdmitResume != nil && a.spawn == nil {
		fn := a.spawnAdmit
		if fn == nil {
			fn = defaultSpawnWorkerProcessWithAdmit
		}
		proc, err = fn(spec.Executable, args, spec.WorkspaceRoot, env, func(p workerProcess, resume func() error) error {
			return spec.AdmitResume(ctx, p, resume)
		})
	} else {
		proc, err = spawn(spec.Executable, args, spec.WorkspaceRoot, env)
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

func (s *acpSession) verifyAgyInit(raw json.RawMessage) error {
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
	s.agyStateLocked().systemPromptAppend = init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	s.mu.Unlock()
	return nil
}
