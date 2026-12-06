package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWebSearchPolicyCopiesAcrossManagerBoundaries(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := m.Get()
	c.LocalTools.WebSearch = WebSearchPolicy{Provider: "exa", Revision: "test", CredentialRefs: map[string]string{"exa": "web_search_exa_old"}}
	normalized := normalize(c)
	normalized.LocalTools.WebSearch.CredentialRefs["exa"] = "web_search_exa_normalize_mutation"
	if c.LocalTools.WebSearch.CredentialRefs["exa"] != "web_search_exa_old" {
		t.Fatal("normalize aliased caller configuration")
	}
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	c.LocalTools.WebSearch.CredentialRefs["exa"] = "web_search_exa_save_mutation"
	snapshot := m.Get()
	snapshot.LocalTools.WebSearch.CredentialRefs["exa"] = "web_search_exa_get_mutation"

	_, err = m.UpdateLocalToolsWebSearch(func(policy WebSearchPolicy) (WebSearchPolicy, error) {
		policy.CredentialRefs["exa"] = "web_search_exa_discarded"
		return policy, errors.New("abort")
	})
	if err == nil || m.Get().LocalTools.WebSearch.CredentialRefs["exa"] != "web_search_exa_old" {
		t.Fatal("unsaved configuration escaped into committed state")
	}
	var retained map[string]string
	saved, err := m.UpdateLocalToolsWebSearch(func(policy WebSearchPolicy) (WebSearchPolicy, error) {
		retained = policy.CredentialRefs
		policy.CredentialRefs["exa"] = "web_search_exa_new"
		return policy, nil
	})
	if err != nil || saved.Revision == "test" {
		t.Fatal(saved, err)
	}
	retained["exa"], saved.CredentialRefs["exa"] = "web_search_exa_retained", "web_search_exa_returned"
	if latest := m.Get(); latest.LocalTools.WebSearch.CredentialRefs["exa"] != "web_search_exa_new" ||
		latest.LocalTools.Revision != c.LocalTools.Revision {
		t.Fatal("search edit mutated another revision or aliased configuration", latest.LocalTools)
	}
	if _, err := os.Stat(filepath.Join(m.Home, "config.json")); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(m.Home)
	if err != nil || reopened.Get().LocalTools.WebSearch.CredentialRefs["exa"] != "web_search_exa_new" {
		t.Fatal("committed reference was not persisted", err)
	}
}
