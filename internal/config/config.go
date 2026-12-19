package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

const Version = "0.1.0-alpha.2"

// SourceDigest is supplied by the candidate builder and binds live evidence to source.
var SourceDigest = "development"

type Config struct {
	ConfigVersion          int                        `json:"config_version,omitempty"`
	PeerProtocol           int                        `json:"peer_protocol,omitempty"`
	WebSearch              WebSearchPolicy            `json:"web_search,omitzero"`
	Roles                  []RoleConfig               `json:"roles,omitempty"`
	RolesRevision          string                     `json:"roles_revision,omitempty"`
	LocalTools             LocalToolPolicy            `json:"local_runtime_tools,omitzero"` // Legacy v1 read-only migration field; cleared in v2.
	Revision               string                     `json:"revision,omitempty"`
	Publication            *operations.Publication    `json:"automation_publication,omitempty"`
	NodeID                 string                     `json:"node_id"`
	Name                   string                     `json:"name"`
	NameDefault            bool                       `json:"name_default,omitempty"`
	WebListen              string                     `json:"web_listen"`
	PeerListen             string                     `json:"peer_listen"`
	Endpoint               string                     `json:"endpoint"`
	Model                  string                     `json:"model,omitempty"` // Legacy read-only migration field.
	LLM                    llm.Selection              `json:"llm"`
	AgentRuntime           string                     `json:"agent_runtime"`
	RuntimeOptions         map[string]json.RawMessage `json:"runtime_options,omitempty"`
	RuntimeOptionsExplicit map[string]bool            `json:"runtime_options_explicit,omitempty"`
	Configured             bool                       `json:"configured"`
	Profile                string                     `json:"profile,omitempty"`
	ModelVerified          bool                       `json:"model_verified"`
	ModelDiagnostic        DiagnosticState            `json:"model_diagnostic,omitempty"`
	VerifiedBundle         string                     `json:"verified_bundle,omitempty"`
	VerifiedExecution      string                     `json:"verified_execution,omitempty"`
}

const (
	ExecutionModeStandard = "standard"
	ExecutionModeTurbo    = "turbo"
)

// TrustRule stores a user-managed persistent rule for escalated workspace execution.
type TrustRule struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // "folder" | "command"
	Pattern   string `json:"pattern"`
	Action    string `json:"action"` // "allow" | "ask" | "deny"
	Label     string `json:"label,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// LocalToolPolicy defaults on until configured. Later changes are made only
// through the dedicated human permission control and receive a new revision.
type LocalToolPolicy struct {
	Enabled       bool            `json:"enabled"`
	Revision      string          `json:"revision,omitempty"`
	ExecutionMode string          `json:"execution_mode,omitempty"`
	TrustRevision string          `json:"trust_revision,omitempty"`
	TrustRules    []TrustRule     `json:"trust_rules,omitempty"`
	WebSearch     WebSearchPolicy `json:"web_search,omitzero"`
}
type Manager struct {
	writeMu sync.Mutex
	mu      sync.RWMutex
	Home    string
	cfg     Config
	journal operations.Journal
}

func DefaultHome() string {
	if p := os.Getenv("ASTERHAND_HOME"); p != "" {
		return p
	}
	p, err := os.UserConfigDir()
	if err != nil {
		return "asterhand-data"
	}
	return filepath.Join(p, "Asterhand")
}
func Open(home string) (*Manager, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	if err := validateHome(abs); err != nil {
		return nil, err
	}
	if err := privateDirectory(abs); err != nil {
		return nil, err
	}
	m := &Manager{Home: abs}
	b, err := os.ReadFile(filepath.Join(abs, "config.json"))
	if err == nil {
		if err = json.Unmarshal(b, &m.cfg); err != nil {
			return nil, err
		}
		// Keep legacy PeerProtocol < 2 listener cleanup untouched; never widen to < 3.
		if m.cfg.PeerProtocol < 2 {
			m.cfg.PeerListen = ""
			m.cfg.Endpoint = ""
			m.cfg.PeerProtocol = 2
		}
		if m.cfg.ConfigVersion > CurrentConfigVersion {
			return nil, ErrConfigVersionNewer
		}
		if m.cfg.ConfigVersion >= CurrentConfigVersion {
			if err = validateV2Config(m.cfg); err != nil {
				return nil, err
			}
			m.cfg = normalize(m.cfg)
			if m.cfg.PeerProtocol < CurrentPeerProtocol {
				m.cfg.PeerProtocol = CurrentPeerProtocol
				if err = validateV2Config(m.cfg); err != nil {
					return nil, err
				}
				return m, m.Save(m.cfg)
			}
			return m, validateV2Config(m.cfg)
		}
		m.cfg = migrateV1ToV2(m.cfg)
		m.cfg = normalize(m.cfg)
		if err = validateV2Config(m.cfg); err != nil {
			return nil, err
		}
		return m, m.Save(m.cfg)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	m.cfg = Config{
		ConfigVersion: CurrentConfigVersion,
		PeerProtocol:  CurrentPeerProtocol,
		NodeID:        model.ID(),
		Name:          i18n.T(i18n.Effective(), "common.default_node_name"),
		NameDefault:   true,
		WebListen:     "127.0.0.1:17432",
		PeerListen:    "",
		WebSearch:     normalizeWebSearch(WebSearchPolicy{}),
		Roles:         []RoleConfig{newDefaultRole(now, RoleToolPolicy{})},
		RolesRevision: model.ID(),
	}
	return m, m.Save(m.cfg)
}
func validateHome(path string) error {
	user, _ := os.UserHomeDir()
	if filepath.Dir(path) == path || path == user {
		return i18n.Err("err.config.dedicated_dir_required")
	}
	if _, err := os.Stat(filepath.Join(path, "config.json")); err == nil {
		return nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "startup.txt", "error.txt", "process.pid", "startup.log", "error.log", "launcher.log", "service.lock", "launch-state.json":
		default:
			return i18n.Err("err.config.dir_not_empty")
		}
	}
	return nil
}
func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cfg
	c.RuntimeOptions = cloneOptions(c.RuntimeOptions)
	c.RuntimeOptionsExplicit = maps.Clone(c.RuntimeOptionsExplicit)
	c.Roles = CloneRoles(c.Roles)
	c.WebSearch.CredentialRefs = maps.Clone(c.WebSearch.CredentialRefs)
	c.LocalTools.TrustRules = cloneTrustRules(c.LocalTools.TrustRules)
	c.LocalTools.WebSearch.CredentialRefs = maps.Clone(c.LocalTools.WebSearch.CredentialRefs)
	return c
}
func (m *Manager) Save(c Config) error {
	return m.save(c, nil)
}

// Update atomically reads the latest config, applies fn, and persists the result under writeMu.
func (m *Manager) Update(fn func(cur Config) (Config, error)) (Config, error) {
	return m.update(nil, fn)
}

func (m *Manager) update(identity *operations.Identity, fn func(cur Config) (Config, error)) (Config, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	cur := m.Get()
	next, err := fn(cur)
	if err != nil {
		return Config{}, err
	}
	if err := m.saveLocked(next, identity); err != nil {
		return Config{}, err
	}
	return m.Get(), nil
}

func (m *Manager) save(c Config, identity *operations.Identity) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return m.saveLocked(c, identity)
}

func (m *Manager) saveLocked(c Config, identity *operations.Identity) error {
	if c.ConfigVersion > CurrentConfigVersion {
		return ErrConfigVersionNewer
	}
	if c.ConfigVersion < CurrentConfigVersion {
		c = migrateV1ToV2(c)
	}
	if err := validateV2Config(c); err != nil {
		return err
	}
	c = normalize(c)
	if err := validateV2Config(c); err != nil {
		return err
	}
	c.RuntimeOptions = cloneOptions(c.RuntimeOptions)
	c.RuntimeOptionsExplicit = maps.Clone(c.RuntimeOptionsExplicit)
	c.Roles = CloneRoles(c.Roles)
	c.WebSearch.CredentialRefs = maps.Clone(c.WebSearch.CredentialRefs)
	c.LocalTools = LocalToolPolicy{}
	if m.journal != nil {
		if err := m.completePublication(); err != nil {
			return err
		}
	}
	prev := m.Get()
	c.Publication = prev.Publication
	c.Revision = model.ID()
	if c.RolesRevision == "" || rolesCatalogDigest(prev.Roles) != rolesCatalogDigest(c.Roles) {
		c.RolesRevision = model.ID()
	} else if prev.RolesRevision != "" {
		c.RolesRevision = prev.RolesRevision
	}
	if identity != nil {
		if m.journal == nil {
			return operations.ErrMissing
		}
		result, _ := json.Marshal(map[string]string{"revision": c.Revision})
		c.Publication = &operations.Publication{Identity: *identity, Result: result}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err = AtomicFile(filepath.Join(m.Home, "config.json"), b, 0600); err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = c
	m.mu.Unlock()
	if identity != nil {
		return m.completePublication()
	}
	return nil
}
func AtomicFile(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".asterhand-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}
func (m *Manager) SetKey(key string) error { return m.SetCredential(m.Get().LLM.CredentialRef, key) }
func (m *Manager) Key() (string, error)    { return m.Credential(m.Get().LLM.CredentialRef) }
func Seal(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	b, err := protect([]byte(secret))
	if err != nil {
		return "", err
	}
	return "sealed:" + base64.RawStdEncoding.EncodeToString(b), nil
}
func Unseal(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	if len(secret) < 7 || secret[:7] != "sealed:" {
		return "", i18n.Err("err.config.credential_corrupt")
	}
	b, err := base64.RawStdEncoding.DecodeString(secret[7:])
	if err != nil {
		return "", err
	}
	b, err = unprotect(b)
	return string(b), err
}
