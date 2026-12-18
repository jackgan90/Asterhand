package config

import (
	"strings"
)

func cloneTrustRules(rules []TrustRule) []TrustRule {
	if len(rules) == 0 {
		return nil
	}
	return append([]TrustRule(nil), rules...)
}

func normalizeTrustRules(rules []TrustRule) []TrustRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]TrustRule, 0, len(rules))
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		r.ID = strings.TrimSpace(r.ID)
		r.Kind = strings.ToLower(strings.TrimSpace(r.Kind))
		r.Pattern = strings.TrimSpace(r.Pattern)
		r.Action = strings.ToLower(strings.TrimSpace(r.Action))
		r.Label = strings.TrimSpace(r.Label)
		if r.ID == "" || r.Pattern == "" {
			continue
		}
		if r.Kind != "folder" && r.Kind != "command" {
			continue
		}
		if r.Action != "allow" && r.Action != "ask" && r.Action != "deny" {
			continue
		}
		key := r.Kind + "\x00" + strings.ToLower(r.Pattern) + "\x00" + r.Action
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// UpdateLocalToolsTrust atomically updates ExecutionMode and/or TrustRules on
// the default role while preserving its Tools.Enabled and Tools.Revision.
func (m *Manager) UpdateLocalToolsTrust(fn func(cur LocalToolPolicy) (LocalToolPolicy, error)) (LocalToolPolicy, error) {
	updated, err := m.UpdateRoleTrust(DefaultRoleID, func(cur RoleToolPolicy) (RoleToolPolicy, error) {
		ws := m.Get().EffectiveWebSearch()
		legacy := LocalToolPolicy{
			Enabled:       cur.Enabled,
			Revision:      cur.Revision,
			ExecutionMode: cur.ExecutionMode,
			TrustRevision: cur.TrustRevision,
			TrustRules:    cloneTrustRules(cur.TrustRules),
			WebSearch:     ws,
		}
		next, err := fn(legacy)
		if err != nil {
			return RoleToolPolicy{}, err
		}
		return RoleToolPolicy{
			Enabled:       cur.Enabled,
			Revision:      cur.Revision,
			ExecutionMode: next.ExecutionMode,
			TrustRevision: cur.TrustRevision,
			TrustRules:    next.TrustRules,
		}, nil
	})
	if err != nil {
		return LocalToolPolicy{}, err
	}
	return LocalToolPolicy{
		Enabled:       updated.Enabled,
		Revision:      updated.Revision,
		ExecutionMode: updated.ExecutionMode,
		TrustRevision: updated.TrustRevision,
		TrustRules:    cloneTrustRules(updated.TrustRules),
		WebSearch:     m.Get().EffectiveWebSearch(),
	}, nil
}

type WebSearchPolicy struct {
	Provider       string            `json:"provider"`
	BaseURL        string            `json:"base_url,omitempty"`
	CredentialRefs map[string]string `json:"credential_refs,omitempty"`
	Revision       string            `json:"revision"`
}

const DefaultWebSearchRevision = "default-web-search-v1"

func WebSearchNeedsKey(provider string) bool {
	return provider == "tavily" || provider == "brave" || provider == "exa"
}

func ValidWebSearchProvider(provider string) bool {
	return provider == "builtin" || provider == "searxng" || WebSearchNeedsKey(provider)
}

func normalizeWebSearch(policy WebSearchPolicy) WebSearchPolicy {
	if !ValidWebSearchProvider(policy.Provider) {
		policy.Provider = "builtin"
	}
	if policy.Revision == "" {
		policy.Revision = DefaultWebSearchRevision
	}
	for provider, ref := range policy.CredentialRefs {
		if !WebSearchNeedsKey(provider) || !strings.HasPrefix(ref, "web_search_"+provider+"_") || !credentialID.MatchString(ref) {
			delete(policy.CredentialRefs, provider)
		}
	}
	return policy
}

// UpdateLocalToolsWebSearch delegates to node-level UpdateWebSearch.
func (m *Manager) UpdateLocalToolsWebSearch(fn func(WebSearchPolicy) (WebSearchPolicy, error)) (WebSearchPolicy, error) {
	return m.UpdateWebSearch(fn)
}
