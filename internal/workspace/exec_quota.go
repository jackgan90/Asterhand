package workspace

import (
	"os"
	"path/filepath"
	"time"
)

const quotaWatchInterval = 2 * time.Second

func (m *execManager) cleanupTemp(turn string, force bool) error {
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

func (m *execManager) PrepareAndClean() error {
	if err := os.MkdirAll(m.tempRoot, 0700); err != nil {
		return err
	}
	if !m.Supported() {
		return nil
	}
	if err := m.cleanupTemp("", true); err != nil {
		return err
	}
	return m.backend.Prepare(m.svc.root, m.tempRoot)
}

func (s *Service) ensureExecQuotaAndActivity() error {
	s.mu.Lock()
	over := s.overQuota
	s.mu.Unlock()
	if over {
		return fail("workspace_limit")
	}
	if _, _, err := s.measureWorkspaceDisk(0, 0); err != nil {
		if Code(err) == "workspace_limit" {
			s.mu.Lock()
			s.overQuota = true
			s.mu.Unlock()
		}
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.pruneAndReserveActivityLocked(MaxOperationBytes); err != nil {
		return err
	}
	s.reservedActivityBytes += MaxOperationBytes
	return nil
}

func (s *Service) refundExecActivity() {
	s.mu.Lock()
	if s.reservedActivityBytes >= MaxOperationBytes {
		s.reservedActivityBytes -= MaxOperationBytes
	} else {
		s.reservedActivityBytes = 0
	}
	s.mu.Unlock()
}

func (m *execManager) ensureWatchdog(turn string) {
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

func (m *execManager) runWatchdog(turn string) {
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
				m.svc.mu.Lock()
				m.svc.overQuota = true
				m.svc.mu.Unlock()
			}
			m.InitiateTurnStop(turn, reason)
			return
		}
	}
}

func (m *execManager) hasLiveTurnSessions(turn string) bool {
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

func (m *execManager) checkTurnQuota() string {
	if _, _, err := m.svc.measureWorkspaceDisk(0, 0); err != nil {
		if Code(err) == "workspace_limit" {
			return "workspace_limit"
		}
	}
	bytesCap, filesCap := int64(MaxSandboxTempBytes), MaxSandboxTempFiles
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
				return fail("sandbox_temp_limit")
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
				return fail("sandbox_temp_limit")
			}
		}
		return nil
	}
	if err := walk(tempRoot); err != nil {
		return 0, 0, err
	}
	return totalBytes, totalFiles, nil
}

func (s *Service) reconcileAfterExec(turn string, forceTempClean bool) (unsafeLinks bool, overQuota bool, err error) {
	unsafe, linkErr := scanUnsafeWorkspaceLinks(s.root)
	if linkErr != nil {
		return false, false, linkErr
	}
	_, _, quotaErr := s.measureWorkspaceDisk(0, 0)
	overQ := Code(quotaErr) == "workspace_limit"
	if quotaErr != nil && !overQ {
		return unsafe, false, quotaErr
	}
	var cleanErr error
	if s.exec != nil && (forceTempClean || turn != "") {
		cleanErr = s.exec.cleanupTemp(turn, forceTempClean)
	}
	s.mu.Lock()
	s.publishGen++
	s.overQuota = overQ
	s.mu.Unlock()
	return unsafe, overQ, cleanErr
}

func (s *Service) refreshOverQuotaIfNeeded() {
	s.mu.Lock()
	over := s.overQuota
	s.mu.Unlock()
	if !over {
		return
	}
	_, _, err := s.measureWorkspaceDisk(0, 0)
	s.mu.Lock()
	s.overQuota = Code(err) == "workspace_limit"
	s.mu.Unlock()
}
