package workers

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestModelCatalogCacheCopiesAndExpiry(t *testing.T) {
	s := &Service{}
	key := modelCacheKey{harnessID: harnesses.HarnessCodex}
	now := time.Unix(1700000000, 0)
	catalog := HarnessModelCatalog{
		Status: "ready",
		Models: []HarnessModelInfo{{
			ID: "model", Aliases: []string{"alias"}, SupportedReasoningEfforts: []string{"high"},
		}},
		Warnings: []string{"original"},
	}
	alter := func(c HarnessModelCatalog) {
		c.Models[0].ID = "changed"
		c.Models[0].Aliases[0] = "changed"
		c.Models[0].SupportedReasoningEfforts[0] = "changed"
		c.Warnings[0] = "changed"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modelCatalog.storeCacheLocked(key, 1, catalog, now)
	alter(catalog)
	for _, age := range []time.Duration{time.Second, 5*time.Minute - time.Second} {
		got, ok := s.modelCatalog.lookupCacheLocked(key, 1, now.Add(age))
		if !ok || !got.Cached || got.Source != "cache" || got.AgeSeconds != int(age.Seconds()) {
			t.Fatalf("cache hit at %s: %+v", age, got)
		}
		m := got.Models[0]
		if m.ID != "model" || m.Aliases[0] != "alias" || m.SupportedReasoningEfforts[0] != "high" || got.Warnings[0] != "original" {
			t.Fatalf("caller mutated cached data: %+v", got)
		}
		alter(got)
	}
	if _, ok := s.modelCatalog.lookupCacheLocked(key, 1, now.Add(5*time.Minute)); ok {
		t.Fatal("cache hits must not extend the five-minute lifetime")
	}
}

func TestModelCatalogCacheEvictionAndPolicyChange(t *testing.T) {
	s := &Service{}
	now := time.Unix(1700000000, 0)
	key := func(i int) modelCacheKey {
		return modelCacheKey{harnessID: harnesses.HarnessCodex, modUnixNano: int64(i)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < 16; i++ {
		s.modelCatalog.storeCacheLocked(key(i), 1, HarnessModelCatalog{Status: "ready"}, now.Add(time.Duration(i)*time.Second))
	}
	if _, ok := s.modelCatalog.lookupCacheLocked(key(0), 1, now.Add(16*time.Second)); !ok {
		t.Fatal("first entry evicted before reaching capacity")
	}
	s.modelCatalog.storeCacheLocked(key(16), 1, HarnessModelCatalog{Status: "ready"}, now.Add(17*time.Second))
	if len(s.modelCatalog.cache) != 16 || s.modelCatalog.cache[key(0)] == nil || s.modelCatalog.cache[key(1)] != nil || s.modelCatalog.cache[key(16)] == nil {
		t.Fatal("expected to evict the least recently used entry")
	}
	if _, ok := s.modelCatalog.lookupCacheLocked(key(0), 2, now.Add(18*time.Second)); ok || s.modelCatalog.cache[key(0)] != nil {
		t.Fatal("policy change must invalidate the cached entry before expiry")
	}
}
