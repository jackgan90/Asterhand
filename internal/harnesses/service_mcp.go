package harnesses

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackgan90/Asterhand/internal/launch"
)

// mcpSpecForCaller resolves the stable versionless <InstallRoot>\asterhand-mcp.exe
// entry when running from an installed node, falling back to direct asterhand.exe mcp
// in development mode.
func (s *Service) mcpSpecForCaller(callerID string) MCPEntrySpec {
	spec := MCPEntrySpec{
		CallerID: callerID,
		NodeHome: s.home,
		Command:  s.executable,
		Args:     []string{"mcp", "--home", s.home, "--caller", callerID},
	}
	if s.executable == "" {
		return spec
	}
	if installPath := launch.FindInstallation(s.executable, s.home); installPath != "" {
		stable := filepath.Join(filepath.Dir(installPath), "asterhand-mcp.exe")
		if info, err := os.Stat(stable); err == nil && !info.IsDir() {
			spec.StableCommand = stable
			spec.Command = stable
			spec.Args = []string{"--caller", callerID}
		}
	}
	return spec
}

func (s *Service) observeHarnessMCP(id string, p HarnessPolicy, exe string, detected bool) (string, string) {
	if s.isolated {
		return MCPObservedNotConfigured, ""
	}
	spec := s.mcpSpecForCaller(id)
	switch id {
	case HarnessAntigravity:
		agPath := s.antigravityConfigPath()
		if agPath == "" {
			return MCPObservedNotConfigured, ""
		}
		if obs, err := ObserveAntigravityMCP(agPath, spec); err == nil {
			return obs, agPath
		}
		return MCPObservedError, agPath
	case HarnessClaudeCode:
		clPath := s.claudeConfigPath()
		if clPath == "" {
			return MCPObservedNotConfigured, ""
		}
		if obs, err := ObserveClaudeMCP(clPath, spec); err == nil {
			return obs, clPath
		}
		return MCPObservedError, clPath
	case HarnessCodex:
		cfgPath, _ := DefaultCodexConfigPath()
		if !detected || exe == "" {
			if p.LastObservedMCP != "" {
				return p.LastObservedMCP, cfgPath
			}
			return MCPObservedNotConfigured, cfgPath
		}
		s.cacheMu.Lock()
		cached := s.codexObs
		s.cacheMu.Unlock()
		if SamePath(cached.exe, exe) && cached.observed != "" && s.now().Sub(cached.observedAt) < 5*time.Second {
			return cached.observed, cfgPath
		}
		obs, err := ObserveCodexMCP(context.Background(), s.runner(), exe, spec)
		if err != nil {
			obs = MCPObservedError
		}
		s.cacheMu.Lock()
		s.codexObs = codexObserveCache{exe: exe, observed: obs, observedAt: s.now()}
		s.cacheMu.Unlock()
		return obs, cfgPath
	default:
		if p.LastObservedMCP != "" {
			return p.LastObservedMCP, ""
		}
		return MCPObservedNotConfigured, ""
	}
}

func (s *Service) invalidateCodexObserveCache() {
	s.cacheMu.Lock()
	s.codexObs = codexObserveCache{}
	s.cacheMu.Unlock()
}

func (s *Service) reconcileHarnessMCP(harnessID, manualPath string, desired, takeOver bool) {
	spec := s.mcpSpecForCaller(harnessID)
	var (
		obs  string
		rec  *ManagedMCPRecord
		rErr error
	)
	switch harnessID {
	case HarnessAntigravity:
		agPath := s.antigravityConfigPath()
		if agPath == "" {
			return
		}
		obs, rec, rErr = ReconcileAntigravityMCP(agPath, spec, desired, takeOver)
	case HarnessCodex:
		exe, ok := s.resolveExecutable(HarnessCodex, manualPath)
		if !ok {
			obs, rErr = MCPObservedError, errors.New("codex executable not found")
		} else {
			obs, rec, rErr = ReconcileCodexMCP(context.Background(), s.runner(), exe, spec, desired, takeOver)
		}
		s.invalidateCodexObserveCache()
	case HarnessClaudeCode:
		clPath := s.claudeConfigPath()
		exe, ok := s.resolveExecutable(HarnessClaudeCode, manualPath)
		if !ok {
			obs, rErr = MCPObservedError, errors.New("claude executable not found")
		} else {
			obs, rec, rErr = ReconcileClaudeMCP(context.Background(), s.runner(), exe, clPath, spec, desired, takeOver)
		}
	default:
		return
	}

	s.mu.Lock()
	cur := s.state.Harnesses[harnessID]
	cur.LastObservedMCP = obs
	cur.LastReconcileAt = s.now().UTC()
	if rErr != nil {
		cur.LastReconcileError = rErr.Error()
	} else {
		cur.LastReconcileError = ""
		cur.ManagedMCP = rec
	}
	s.state.Harnesses[harnessID] = cur
	_ = s.saveLocked()
	s.mu.Unlock()
}

// ReconcileManagedOnStartup refreshes already-enabled managed MCP entries when
// the node starts (e.g. after upgrading from versioned asterhand.exe to stable
// asterhand-mcp.exe), without touching unmanaged conflicting entries or disabled harnesses.
func (s *Service) ReconcileManagedOnStartup() {
	if s.executable == "" {
		return
	}
	for _, id := range KnownHarnessIDs() {
		caps, ok := StaticCapabilities(id)
		if !ok || !caps.CallerManaged {
			continue
		}
		s.mu.RLock()
		p := s.state.Harnesses[id]
		s.mu.RUnlock()
		mcpDesired := p.GeneralToolsEnabled || p.CollabCallerEnabled
		if !mcpDesired {
			continue
		}
		spec := s.mcpSpecForCaller(id)
		exe, detected := s.resolveExecutable(id, p.ManualPath)
		if (id == HarnessCodex || id == HarnessClaudeCode) && !detected {
			continue
		}
		obs, _ := s.observeHarnessMCP(id, p, exe, detected)
		if obs == MCPObservedConflict {
			continue
		}
		if obs == MCPObservedRegistered && p.ManagedMCP != nil &&
			SamePath(p.ManagedMCP.Command, spec.Command) &&
			slices.Equal(p.ManagedMCP.Args, spec.Args) {
			continue
		}
		s.reconcileHarnessMCP(id, p.ManualPath, true, false)
	}
}

func (s *Service) antigravityConfigPath() string {
	if s.AntigravityConfigPath != "" {
		return s.AntigravityConfigPath
	}
	p, err := DefaultAntigravityMCPConfigPath()
	if err != nil {
		return ""
	}
	return p
}

func (s *Service) claudeConfigPath() string {
	if s.ClaudeConfigPath != "" {
		return s.ClaudeConfigPath
	}
	p, err := DefaultClaudeConfigPath()
	if err != nil {
		return ""
	}
	return p
}
