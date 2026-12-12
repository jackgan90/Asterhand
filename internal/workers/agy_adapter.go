package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

var errAgyLoginRequired = errors.New("Antigravity requires sign-in through the official agy CLI")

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
	s.agySystemPromptAppend = init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	s.mu.Unlock()
	return nil
}
