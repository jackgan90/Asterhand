package harnesses

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func generateCallerToken() (string, string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	token := hex.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

// AuthenticateCaller maps a revocable managed-harness token to a live Principal
// reflecting the harness's current general/collab switches.
func (s *Service) AuthenticateCaller(token string) (core.Principal, bool, error) {
	if len(token) < 32 {
		return core.Principal{}, false, nil
	}
	sum := sha256.Sum256([]byte(token))
	hexHash := hex.EncodeToString(sum[:])

	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range KnownHarnessIDs() {
		p := s.state.Harnesses[id]
		if p.CredentialHash == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(hexHash), []byte(p.CredentialHash)) != 1 {
			continue
		}
		ts := map[string]bool{}
		scopes := map[string][]string{}
		if p.GeneralToolsEnabled {
			ts[core.ToolsetGeneral] = true
			scopes["commands"] = []string{"*"}
			scopes["projects"] = []string{"*"}
			scopes["conversations"] = []string{"*"}
			scopes["workspaces"] = []string{"*"}
			scopes["node"] = []string{"*"}
		}
		if p.CollabCallerEnabled {
			ts[core.ToolsetCollab] = true
			scopes["workers"] = []string{"*"}
		}
		roles := []string{}
		if len(ts) > 0 {
			roles = []string{"read", "edit", "execute"}
		}
		caps, _ := StaticCapabilities(id)
		return core.Principal{
			ID:                  "harness:" + id,
			Name:                "Managed harness " + id,
			CallerID:            id,
			PolicyRevision:      s.state.Revision,
			Roles:               roles,
			Scopes:              scopes,
			Toolsets:            ts,
			CollabCallerEpoch:   readEpochLocked(s.collabCallerEpochs, id),
			DesktopPanelEnabled: caps.SupportsDesktopPanel && p.CollabCallerEnabled && p.DesktopPanelEnabled,
		}, true, nil
	}
	return core.Principal{}, false, nil
}

// RevokeCallerCredential immediately invalidates the harness's caller token
// without changing worker authorization.
func (s *Service) RevokeCallerCredential(harnessID string) (StatusView, error) {
	if s.isolated {
		return StatusView{}, i18n.Err("err.devnodes.user_settings")
	}
	if _, ok := StaticCapabilities(harnessID); !ok {
		return StatusView{}, core.Fail("invalid_parameters", "Unknown harness_id")
	}
	s.mu.Lock()
	p := s.state.Harnesses[harnessID]
	p.CredentialHash = ""
	p.CredentialIssuedAt = time.Time{}
	p.GeneralToolsEnabled = false
	p.CollabCallerEnabled = false
	nextState := s.cloneStateWithPolicyLocked(harnessID, p)
	if err := s.saveStateLocked(nextState); err != nil {
		s.mu.Unlock()
		return StatusView{}, err
	}
	s.state = nextState
	_ = os.Remove(s.callerTokenPath(harnessID))
	newCallerEpoch := s.bumpCollabCallerEpochLocked(harnessID)
	revokeCallerCB := s.OnRevokeCaller
	s.mu.Unlock()
	if revokeCallerCB != nil {
		revokeCallerCB(harnessID, newCallerEpoch)
	}
	return s.Status(), nil
}

// IssueCallerCredential rotates or creates a fresh revocable token for harnessID
// and returns the caller token path (never the raw secret in status endpoints).
func (s *Service) IssueCallerCredential(harnessID string) (string, error) {
	if s.isolated {
		return "", i18n.Err("err.devnodes.user_settings")
	}
	if _, ok := StaticCapabilities(harnessID); !ok {
		return "", core.Fail("invalid_parameters", "Unknown harness_id")
	}
	s.mu.Lock()
	p := s.state.Harnesses[harnessID]
	path := s.callerTokenPath(harnessID)
	if _, statErr := os.Stat(path); statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		s.mu.Unlock()
		return "", statErr
	}
	token, hashHex, err := generateCallerToken()
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		s.mu.Unlock()
		return "", err
	}
	stagePath := path + ".next"
	if err := config.AtomicFile(stagePath, []byte(token), 0600); err != nil {
		s.mu.Unlock()
		return "", err
	}
	p.CredentialHash = hashHex
	p.CredentialIssuedAt = s.now().UTC()
	prevState := s.state
	nextState := s.cloneStateWithPolicyLocked(harnessID, p)
	if err := s.saveStateLocked(nextState); err != nil {
		_ = os.Remove(stagePath)
		s.mu.Unlock()
		return "", err
	}
	if err := config.AtomicFile(path, []byte(token), 0600); err != nil {
		_ = os.Remove(stagePath)
		_ = s.saveStateLocked(prevState)
		s.mu.Unlock()
		return "", err
	}
	_ = os.Remove(stagePath)
	s.state = nextState
	newCallerEpoch := s.bumpCollabCallerEpochLocked(harnessID)
	revokeCallerCB := s.OnRevokeCaller
	s.mu.Unlock()
	if revokeCallerCB != nil {
		revokeCallerCB(harnessID, newCallerEpoch)
	}
	return path, nil
}

func (s *Service) issueCredentialLocked(p *HarnessPolicy) error {
	token, hashHex, err := generateCallerToken()
	if err != nil {
		return err
	}
	path := s.callerTokenPath(p.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := config.AtomicFile(path, []byte(token), 0600); err != nil {
		return err
	}
	p.CredentialHash = hashHex
	p.CredentialIssuedAt = s.now().UTC()
	return nil
}

func (s *Service) CallerTokenForTest(harnessID string) (string, error) {
	b, err := os.ReadFile(s.callerTokenPath(harnessID))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
