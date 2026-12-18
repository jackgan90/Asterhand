package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
)

const (
	CurrentConfigVersion     = 2
	CurrentPeerProtocol      = 3
	DefaultRoleID            = "default"
	DefaultRoleToolsRevision = "default-tools-v1"
	DefaultRoleTrustRevision = "default-trust-v1"
	MaxActiveRoles           = 32
	MaxTotalRoles            = 64
	MaxRoleNameRunes         = 40
	MaxRoleDescriptionRunes  = 200
	MaxRolePersonaBytes      = 4096
)

var (
	ErrConfigVersionNewer = errors.New("config version is newer than this Asterhand build")
	ErrRolesCorrupt       = errors.New("roles configuration is missing or corrupt")
	ErrRoleNotFound       = errors.New("role not found")
	ErrRoleArchived       = errors.New("role is archived")
	ErrRoleNameInvalid    = errors.New("invalid role name")
	ErrRoleNameConflict   = errors.New("role name already in use")
	ErrRoleLimitReached   = errors.New("role count limit reached")
	ErrRoleProtected      = errors.New("default role cannot be archived or deleted")
	ErrRoleModelInvalid   = errors.New("invalid role model override")
	ErrRoleDescInvalid    = errors.New("invalid role description")
	ErrRolePersonaInvalid = errors.New("invalid role persona")
)

var (
	roleIDPattern       = regexp.MustCompile(`^r_[0-9a-f]{16}$`)
	markdownLinkPattern = regexp.MustCompile(`\[[^\]]*\]\([^)]*\)`)
)

// Exact normalized placeholder set matching locked OpenClaw 2026.10.7 identity-file.ts.
var openClawIdentityPlaceholders = map[string]bool{
	"not set yet":                                                true,
	"pick something you like":                                    true,
	"ai? robot? familiar? ghost in the machine? something weirder?": true,
	"how do you come across? sharp? warm? chaotic? calm?":        true,
	"your signature - pick one that feels right":                 true,
	"workspace-relative path, http(s) url, or data uri":          true,
}

// RoleToolPolicy holds per-role coarse-grained tool authorization and trust rules.
type RoleToolPolicy struct {
	Enabled       bool        `json:"enabled"`
	Revision      string      `json:"revision,omitempty"`
	ExecutionMode string      `json:"execution_mode,omitempty"`
	TrustRevision string      `json:"trust_revision,omitempty"`
	TrustRules    []TrustRule `json:"trust_rules,omitempty"`
}

// RoleConfig is the host-authoritative definition of a single role on a node.
type RoleConfig struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	NameDefault   bool           `json:"name_default,omitempty"`
	Description   string         `json:"description,omitempty"`
	Persona       string         `json:"persona,omitempty"`
	ModelOverride string         `json:"model_override,omitempty"`
	Tools         RoleToolPolicy `json:"tools"`
	Archived      bool           `json:"archived,omitempty"`
	Revision      string         `json:"revision"`
	CreatedAt     string         `json:"created_at,omitempty"`
	UpdatedAt     string         `json:"updated_at,omitempty"`
	ArchivedAt    string         `json:"archived_at,omitempty"`
}

// EffectiveToolsEnabled reports whether this role may currently use tools.
// Archived roles preserve their stored Tools.Enabled for unarchive, while
// enforcing tools disabled during archival.
func (r RoleConfig) EffectiveToolsEnabled() bool {
	return !r.Archived && r.Tools.Enabled
}

// ValidRoleID checks whether id is "default" or a fixed-length generated role ID.
func ValidRoleID(id string) bool {
	return id == DefaultRoleID || roleIDPattern.MatchString(id)
}

// NewRoleID generates a fixed-length lowercase role ID r_<16 hex> not present in used.
func NewRoleID(used map[string]bool) string {
	var raw [8]byte
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			panic("crypto/rand failed: " + err.Error())
		}
		candidate := "r_" + hex.EncodeToString(raw[:])
		if !used[candidate] {
			return candidate
		}
	}
}

// OpenClawAgentIDForRole maps a host role ID to its locked OpenClaw agentId.
func OpenClawAgentIDForRole(roleID string) (string, bool) {
	if roleID == DefaultRoleID {
		return "main", true
	}
	if roleIDPattern.MatchString(roleID) {
		return "role_" + roleID, true
	}
	return "", false
}

// RoleIDForOpenClawAgent maps an OpenClaw agentId back to a host role ID.
func RoleIDForOpenClawAgent(agentID string) (string, bool) {
	if agentID == "main" {
		return DefaultRoleID, true
	}
	if strings.HasPrefix(agentID, "role_") {
		id := strings.TrimPrefix(agentID, "role_")
		if roleIDPattern.MatchString(id) {
			return id, true
		}
	}
	return "", false
}

// DefaultRoleDisplayName returns the localized default display name for the
// built-in default role when NameDefault is true.
func DefaultRoleDisplayName(locale string) string {
	loc := strings.TrimSpace(locale)
	if loc == "" {
		loc = i18n.Effective()
	} else {
		loc, _ = i18n.MatchLocale(loc)
	}
	return i18n.T(loc, "chat.role.default_name")
}

// ReservedDefaultRoleNames returns all built-in localized default names that
// must be reserved while the built-in default role has NameDefault == true.
func ReservedDefaultRoleNames() []string {
	entries := i18n.Locales()
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := strings.TrimSpace(i18n.T(entry.ID, "chat.role.default_name")); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func isBidiOrControlRune(r rune) bool {
	if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
		return true
	}
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x2028, r == 0x2029, r == 0xFEFF:
		return true
	}
	return false
}

// SanitizeDisplayText strips control and Bidi formatting runes for safe UI projection.
func SanitizeDisplayText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isBidiOrControlRune(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// NormalizeOpenClawIdentityValue mirrors OpenClaw 2026.10.7 normalizeIdentityValue.
func NormalizeOpenClawIdentityValue(value string) string {
	v := strings.TrimSpace(value)
	v = strings.Trim(v, "*_` \t\r\n")
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "(") && strings.HasSuffix(v, ")") && len(v) >= 2 {
		v = strings.TrimSpace(v[1 : len(v)-1])
	}
	v = strings.ReplaceAll(v, "\u2013", "-")
	v = strings.ReplaceAll(v, "\u2014", "-")
	fields := strings.Fields(v)
	return strings.ToLower(strings.Join(fields, " "))
}

// IsOpenClawIdentityPlaceholder reports whether raw normalizes to an explicit
// OpenClaw 2026.10.7 native placeholder value (matching IDENTITY_PLACEHOLDER_VALUES;
// empty normalization alone is not a placeholder).
func IsOpenClawIdentityPlaceholder(raw string) bool {
	norm := NormalizeOpenClawIdentityValue(raw)
	return norm != "" && openClawIdentityPlaceholders[norm]
}

// ValidateRoleName validates and normalizes a role display name according to
// host & OpenClaw 2026.10.7 round-trip constraints.
func ValidateRoleName(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrRoleNameInvalid
	}
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > MaxRoleNameRunes {
		return "", ErrRoleNameInvalid
	}
	for _, r := range name {
		if isBidiOrControlRune(r) {
			return "", ErrRoleNameInvalid
		}
		if r == '`' {
			return "", ErrRoleNameInvalid
		}
	}
	// Reject leading/trailing Markdown emphasis characters stripped by OpenClaw's
	// native parseIdentityMarkdown, as well as Markdown link syntax.
	if strings.Trim(name, "*_` \t") != name {
		return "", ErrRoleNameInvalid
	}
	if markdownLinkPattern.MatchString(name) {
		return "", ErrRoleNameInvalid
	}
	if IsOpenClawIdentityPlaceholder(name) {
		return "", ErrRoleNameInvalid
	}
	return name, nil
}

// CheckRoleNameUnique ensures candidateName is case-insensitively unique among
// active roles (excluding excludeRoleID) and respects reserved localized default
// names while the built-in default role has NameDefault == true.
func CheckRoleNameUnique(roles []RoleConfig, excludeRoleID, candidateName string) error {
	want := strings.ToLower(strings.TrimSpace(candidateName))
	defaultIsDefault := false
	for _, r := range roles {
		if r.ID == DefaultRoleID && r.NameDefault {
			defaultIsDefault = true
		}
		if r.Archived || r.ID == excludeRoleID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(r.Name)) == want {
			return ErrRoleNameConflict
		}
	}
	if defaultIsDefault && excludeRoleID != DefaultRoleID {
		for _, reserved := range ReservedDefaultRoleNames() {
			if strings.ToLower(reserved) == want {
				return ErrRoleNameConflict
			}
		}
	}
	return nil
}

// ValidateRoleDescription validates and trims an optional role description.
func ValidateRoleDescription(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrRoleDescInvalid
	}
	for _, r := range raw {
		if isBidiOrControlRune(r) {
			return "", ErrRoleDescInvalid
		}
	}
	desc := strings.TrimSpace(raw)
	if utf8.RuneCountInString(desc) > MaxRoleDescriptionRunes {
		return "", ErrRoleDescInvalid
	}
	return desc, nil
}

// ValidateRolePersona validates and normalizes an optional role persona text.
func ValidateRolePersona(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrRolePersonaInvalid
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if len(normalized) > MaxRolePersonaBytes {
		return "", ErrRolePersonaInvalid
	}
	return normalized, nil
}

// ValidateRoleModelOverride verifies that an optional model override is either
// empty (inherit node default) or valid under the node's current LLM provider.
func ValidateRoleModelOverride(c Config, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	sel := c.LLM
	sel.Model = trimmed
	if err := llm.Validate(sel); err != nil {
		return "", fmt.Errorf("%w: %v", ErrRoleModelInvalid, err)
	}
	return trimmed, nil
}

// CloneRoles returns a deep copy of roles including each role's TrustRules.
func CloneRoles(roles []RoleConfig) []RoleConfig {
	if len(roles) == 0 {
		return nil
	}
	out := make([]RoleConfig, len(roles))
	for i, r := range roles {
		r.Tools.TrustRules = cloneTrustRules(r.Tools.TrustRules)
		out[i] = r
	}
	return out
}

func cloneRole(r RoleConfig) RoleConfig {
	r.Tools.TrustRules = cloneTrustRules(r.Tools.TrustRules)
	return r
}

func normalizeRoleTools(t RoleToolPolicy, defaultOn bool) RoleToolPolicy {
	if t.Revision == "" {
		t.Enabled = defaultOn
		t.Revision = DefaultRoleToolsRevision
	}
	if t.ExecutionMode != ExecutionModeTurbo {
		t.ExecutionMode = ExecutionModeStandard
	}
	if t.TrustRevision == "" {
		t.TrustRevision = DefaultRoleTrustRevision
	}
	t.TrustRules = normalizeTrustRules(t.TrustRules)
	return t
}

func newDefaultRole(now string, tools RoleToolPolicy) RoleConfig {
	return RoleConfig{
		ID:          DefaultRoleID,
		Name:        DefaultRoleDisplayName(i18n.Effective()),
		NameDefault: true,
		Tools:       normalizeRoleTools(tools, true),
		Revision:    model.ID(),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// migrateV1ToV2 performs lossless offline migration from v1 Config to v2 multi-role Config.
// It explicitly preserves PeerListen/Endpoint (only PeerProtocol < 2 clears them).
func migrateV1ToV2(c Config) Config {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	legacyTools := RoleToolPolicy{
		Enabled:       c.LocalTools.Enabled,
		Revision:      c.LocalTools.Revision,
		ExecutionMode: c.LocalTools.ExecutionMode,
		TrustRevision: c.LocalTools.TrustRevision,
		TrustRules:    cloneTrustRules(c.LocalTools.TrustRules),
	}
	ws := c.WebSearch
	if ws.Revision == "" && ws.Provider == "" && len(ws.CredentialRefs) == 0 && ws.BaseURL == "" {
		ws = c.LocalTools.WebSearch
	}
	ws.CredentialRefs = mapsClone(ws.CredentialRefs)
	c.WebSearch = normalizeWebSearch(ws)
	if len(c.Roles) == 0 {
		c.Roles = []RoleConfig{newDefaultRole(now, legacyTools)}
	}
	if c.RolesRevision == "" {
		c.RolesRevision = model.ID()
	}
	c.LocalTools = LocalToolPolicy{}
	c.ConfigVersion = CurrentConfigVersion
	if c.PeerProtocol < CurrentPeerProtocol {
		c.PeerProtocol = CurrentPeerProtocol
	}
	return c
}

func validateV2Config(c Config) error {
	if c.ConfigVersion > CurrentConfigVersion {
		return ErrConfigVersionNewer
	}
	if c.ConfigVersion < CurrentConfigVersion {
		return nil
	}
	if len(c.Roles) == 0 || len(c.Roles) > MaxTotalRoles {
		return ErrRolesCorrupt
	}
	seenID := make(map[string]bool, len(c.Roles))
	hasDefault := false
	activeCount := 0
	for _, r := range c.Roles {
		if !ValidRoleID(r.ID) || seenID[r.ID] {
			return ErrRolesCorrupt
		}
		seenID[r.ID] = true
		if r.ID == DefaultRoleID {
			hasDefault = true
			if r.Archived {
				return ErrRolesCorrupt
			}
		}
		if !r.Archived {
			activeCount++
		}
	}
	if !hasDefault || activeCount > MaxActiveRoles {
		return ErrRolesCorrupt
	}
	return nil
}

// DefaultRole returns the built-in default role. For in-memory unmigrated struct
// literals in unit tests (ConfigVersion < 2 && len(Roles) == 0), it projects a
// consistent default role view from legacy LocalTools.
func (c Config) DefaultRole() RoleConfig {
	for _, r := range c.Roles {
		if r.ID == DefaultRoleID {
			return cloneRole(r)
		}
	}
	return RoleConfig{
		ID:          DefaultRoleID,
		Name:        DefaultRoleDisplayName(i18n.Effective()),
		NameDefault: true,
		Tools: RoleToolPolicy{
			Enabled:       c.LocalTools.Enabled,
			Revision:      c.LocalTools.Revision,
			ExecutionMode: c.LocalTools.ExecutionMode,
			TrustRevision: c.LocalTools.TrustRevision,
			TrustRules:    cloneTrustRules(c.LocalTools.TrustRules),
		},
	}
}

// Role looks up a role by ID (empty ID resolves to DefaultRoleID for legacy callers).
func (c Config) Role(roleID string) (RoleConfig, bool) {
	if roleID == "" {
		roleID = DefaultRoleID
	}
	for _, r := range c.Roles {
		if r.ID == roleID {
			return cloneRole(r), true
		}
	}
	if c.ConfigVersion < CurrentConfigVersion && len(c.Roles) == 0 && roleID == DefaultRoleID {
		return c.DefaultRole(), true
	}
	return RoleConfig{}, false
}

// ActiveRoles returns a deep copy of all non-archived roles in registry order.
func (c Config) ActiveRoles() []RoleConfig {
	if len(c.Roles) == 0 && c.ConfigVersion < CurrentConfigVersion {
		return []RoleConfig{c.DefaultRole()}
	}
	out := make([]RoleConfig, 0, len(c.Roles))
	for _, r := range c.Roles {
		if !r.Archived {
			out = append(out, cloneRole(r))
		}
	}
	return out
}

// EffectiveModel returns the role's model override when set, otherwise the node default.
func (c Config) EffectiveModel(roleID string) string {
	if r, ok := c.Role(roleID); ok && strings.TrimSpace(r.ModelOverride) != "" {
		return strings.TrimSpace(r.ModelOverride)
	}
	return c.LLM.Model
}

// EffectiveWebSearch returns the node-level web search policy (or legacy fallback
// for unmigrated in-memory test structs).
func (c Config) EffectiveWebSearch() WebSearchPolicy {
	if c.ConfigVersion >= CurrentConfigVersion || c.WebSearch.Revision != "" || c.WebSearch.Provider != "" || len(c.WebSearch.CredentialRefs) > 0 || c.WebSearch.BaseURL != "" {
		ws := c.WebSearch
		ws.CredentialRefs = mapsClone(ws.CredentialRefs)
		return normalizeWebSearch(ws)
	}
	ws := c.LocalTools.WebSearch
	ws.CredentialRefs = mapsClone(ws.CredentialRefs)
	return normalizeWebSearch(ws)
}

// AnyRoleToolsEnabled reports whether any active role has tools enabled.
func (c Config) AnyRoleToolsEnabled() bool {
	if len(c.Roles) == 0 && c.ConfigVersion < CurrentConfigVersion {
		return c.LocalTools.Enabled
	}
	for _, r := range c.Roles {
		if r.EffectiveToolsEnabled() {
			return true
		}
	}
	return false
}

// EffectiveRoleDisplayName returns the sanitized display name for a role in the given locale.
func EffectiveRoleDisplayName(r RoleConfig, locale string) string {
	if r.ID == DefaultRoleID && r.NameDefault {
		return DefaultRoleDisplayName(locale)
	}
	name := SanitizeDisplayText(r.Name)
	if name == "" && r.ID == DefaultRoleID {
		return DefaultRoleDisplayName(locale)
	}
	return name
}

// CountRoles returns (activeCount, totalCount).
func CountRoles(roles []RoleConfig) (int, int) {
	active := 0
	for _, r := range roles {
		if !r.Archived {
			active++
		}
	}
	return active, len(roles)
}

// DistinctActiveModels returns the deduplicated union of node default model and
// all active roles' effective models (in deterministic order, default model first).
func (c Config) DistinctActiveModels() []string {
	out := make([]string, 0, 1+len(c.Roles))
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	add(c.LLM.Model)
	for _, r := range c.Roles {
		if !r.Archived {
			add(r.ModelOverride)
		}
	}
	return out
}

// UpdateRoleTrust atomically updates ExecutionMode and/or TrustRules for roleID
// under writeMu while preserving Tools.Enabled and Tools.Revision (zero Gateway restart).
func (m *Manager) UpdateRoleTrust(roleID string, fn func(cur RoleToolPolicy) (RoleToolPolicy, error)) (RoleToolPolicy, error) {
	if roleID == "" {
		roleID = DefaultRoleID
	}
	var updated RoleToolPolicy
	_, err := m.Update(func(c Config) (Config, error) {
		idx := -1
		for i := range c.Roles {
			if c.Roles[i].ID == roleID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return Config{}, ErrRoleNotFound
		}
		if c.Roles[idx].Archived {
			return Config{}, ErrRoleArchived
		}
		cur := c.Roles[idx].Tools
		cur.TrustRules = cloneTrustRules(cur.TrustRules)
		next, err := fn(cur)
		if err != nil {
			return Config{}, err
		}
		next.Enabled = cur.Enabled
		next.Revision = cur.Revision
		next.TrustRevision = model.ID()
		if next.ExecutionMode != ExecutionModeTurbo {
			next.ExecutionMode = ExecutionModeStandard
		}
		next.TrustRules = normalizeTrustRules(next.TrustRules)
		c.Roles[idx].Tools = next
		updated = next
		updated.TrustRules = cloneTrustRules(next.TrustRules)
		return c, nil
	})
	if err != nil {
		return RoleToolPolicy{}, err
	}
	return updated, nil
}

// UpdateWebSearch atomically updates the node-level web search policy independently
// of Gateway admission and per-role tool revisions.
func (m *Manager) UpdateWebSearch(fn func(WebSearchPolicy) (WebSearchPolicy, error)) (WebSearchPolicy, error) {
	saved, err := m.Update(func(c Config) (Config, error) {
		cur := c.EffectiveWebSearch()
		next, err := fn(cur)
		if err != nil {
			return Config{}, err
		}
		next.CredentialRefs = mapsClone(next.CredentialRefs)
		next.Revision = model.ID()
		c.WebSearch = normalizeWebSearch(next)
		return c, nil
	})
	if err != nil {
		return WebSearchPolicy{}, err
	}
	return saved.EffectiveWebSearch(), nil
}

func mapsClone(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// rolesCatalogDigest hashes the persisted role catalog projection (membership,
// display name, description, archived state) so Config.RolesRevision advances
// automatically on any catalog mutation and stays stable on non-catalog edits.
func rolesCatalogDigest(roles []RoleConfig) string {
	type item struct {
		ID          string
		Name        string
		NameDefault bool
		Description string
		Archived    bool
	}
	proj := make([]item, len(roles))
	for i, r := range roles {
		proj[i] = item{
			ID:          r.ID,
			Name:        r.Name,
			NameDefault: r.NameDefault,
			Description: r.Description,
			Archived:    r.Archived,
		}
	}
	return model.Hash(proj)
}
