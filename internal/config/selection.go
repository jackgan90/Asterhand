package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/packaging"
)

var credentialID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// normalize is the only migration from the original flat model configuration.
// Credentials stay at the original path so migration never duplicates a secret.
func normalize(c Config) Config {
	if c.ConfigVersion >= CurrentConfigVersion {
		c.LocalTools = LocalToolPolicy{}
		c.WebSearch.CredentialRefs = maps.Clone(c.WebSearch.CredentialRefs)
		c.WebSearch = normalizeWebSearch(c.WebSearch)
		c.Roles = CloneRoles(c.Roles)
		for i := range c.Roles {
			c.Roles[i].Tools = normalizeRoleTools(c.Roles[i].Tools, c.Roles[i].ID == DefaultRoleID)
			if c.Roles[i].Revision == "" {
				c.Roles[i].Revision = model.ID()
			}
		}
		if len(c.Roles) > 0 && c.RolesRevision == "" {
			c.RolesRevision = model.ID()
		}
	} else {
		// Earlier defaults serialized enabled=false without a policy revision.
		// Only an actual saved choice must survive a change to the product default.
		if c.LocalTools.Revision == "" {
			c.LocalTools.Enabled = true
			c.LocalTools.Revision = DefaultRoleToolsRevision
		}
		if c.LocalTools.ExecutionMode != ExecutionModeTurbo {
			c.LocalTools.ExecutionMode = ExecutionModeStandard
		}
		if c.LocalTools.TrustRevision == "" {
			c.LocalTools.TrustRevision = DefaultRoleTrustRevision
		}
		c.LocalTools.TrustRules = normalizeTrustRules(c.LocalTools.TrustRules)
		c.LocalTools.WebSearch.CredentialRefs = maps.Clone(c.LocalTools.WebSearch.CredentialRefs)
		c.LocalTools.WebSearch = normalizeWebSearch(c.LocalTools.WebSearch)
	}
	if c.AgentRuntime == "" {
		c.AgentRuntime = packaging.Dependencies().DefaultTarget().Runtime
	}
	if c.LLM.Provider == "" && c.LLM.Model == "" {
		c.LLM = llm.Default()
		if c.Model != "" {
			c.LLM.Model = c.Model
		}
	}
	c.Model = ""
	return c
}
func ValidateSelection(c Config) error {
	if !credentialID.MatchString(c.LLM.CredentialRef) {
		return i18n.Err("err.config.invalid_credential_ref")
	}
	return llm.Validate(c.LLM)
}
func (m *Manager) SetCredential(ref, key string) error {
	if !credentialID.MatchString(ref) {
		return i18n.Err("err.config.invalid_credential_ref")
	}
	path := filepath.Join(m.Home, ref+".secret")
	if key == "" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := protect([]byte(key))
	if err != nil {
		return err
	}
	return AtomicFile(path, b, 0600)
}
func (m *Manager) Credential(ref string) (string, error) {
	if !credentialID.MatchString(ref) {
		return "", i18n.Err("err.config.invalid_credential_ref")
	}
	b, err := os.ReadFile(filepath.Join(m.Home, ref+".secret"))
	if err != nil {
		return "", err
	}
	b, err = unprotect(b)
	return string(b), err
}
