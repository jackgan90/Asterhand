package exec

import (
	"os"
	"path/filepath"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const quotaWatchInterval = 2 * time.Second

func (m *Manager) CleanupTemp(turn string, force bool) error {
	if !m.Supported() {
		return nil
	}
	m.cleanMu.Lock()
	defer m.cleanMu.Unlock()
	if !force {
		m.mu.Lock()
		for _, other := range m.sessions {
			if other.turn == turn && !other.exited {
				m.mu.Unlock()
				return nil
			}
		}
		m.mu.Unlock()
	}
	return m.backend.CleanupTemp(m.tempRoot)
}

func (m *Manager) PrepareAndClean() error {
	if err := os.MkdirAll(m.tempRoot, 0700); err != nil {
		return err
	}
	if !m.Supported() {
		return nil
	}
	if err := m.CleanupTemp("", true); err != nil {
		return err
	}
	return m.backend.Prepare(m.host.WorkspaceRoot(), m.tempRoot)
}

func (m *Manager) ensureWatchdog(turn string) {
	if turn == "" {
		return
	}
	m.mu.Lock()
	if m.watchdogTurns[turn] {
		m.mu.Unlock()
		return
	}
	m.watchdogTurns[turn] = true
	m.mu.Unlock()
	go m.runWatchdog(turn)
}

func (m *Manager) runWatchdog(turn string) {
	ticker := time.NewTicker(quotaWatchInterval)
	defer func() {
		ticker.Stop()
		m.mu.Lock()
		delete(m.watchdogTurns, turn)
		m.mu.Unlock()
	}()
	for range ticker.C {
		if !m.hasLiveTurnSessions(turn) {
			return
		}
		if reason := m.checkTurnQuota(); reason != "" {
			if reason == "workspace_limit" {
				m.host.MarkOverQuota()
			}
			m.InitiateTurnStop(turn, reason)
			return
		}
	}
}

func (m *Manager) hasLiveTurnSessions(turn string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turnStopped[turn] != "" {
		return false
	}
	for _, sess := range m.sessions {
		if sess.turn == turn && !sess.exited {
			return true
		}
	}
	return false
}

func (m *Manager) checkTurnQuota() string {
	if err := m.host.CheckWorkspaceQuota(); err != nil {
		if contract.Code(err) == "workspace_limit" {
			return "workspace_limit"
		}
	}
	bytesCap, filesCap := int64(contract.MaxSandboxTempBytes), contract.MaxSandboxTempFiles
	m.mu.Lock()
	if m.testTempBytes > 0 {
		bytesCap = m.testTempBytes
	}
	if m.testTempFiles > 0 {
		filesCap = m.testTempFiles
	}
	m.mu.Unlock()
	if _, _, err := measureSandboxTemp(m.tempRoot, bytesCap, filesCap); err != nil {
		return "sandbox_temp_limit"
	}
	return ""
}

func measureSandboxTemp(tempRoot string, maxBytes int64, maxFiles int) (int64, int, error) {
	var totalBytes int64
	totalFiles := 0
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		for _, item := range entries {
			if item.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				continue
			}
			info, err := item.Info()
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return err
			}
			if hasReparseAttribute(info) {
				continue
			}
			totalFiles++
			if totalFiles > maxFiles {
				return contract.Fail("sandbox_temp_limit")
			}
			full := filepath.Join(dir, item.Name())
			if info.IsDir() {
				if err := walk(full); err != nil {
					return err
				}
				continue
			}
			totalBytes += info.Size()
			if totalBytes > maxBytes {
				return contract.Fail("sandbox_temp_limit")
			}
		}
		return nil
	}
	if err := walk(tempRoot); err != nil {
		return 0, 0, err
	}
	return totalBytes, totalFiles, nil
}
