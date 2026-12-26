package web

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const (
	DefaultTimeout = 20 * time.Second
	MaxTimeout     = 30 * time.Second
	CacheTTL       = 15 * time.Minute
	CacheEntries   = 64
)

type Config struct {
	Provider       string
	BaseURL        string
	CredentialRefs map[string]string
	Revision       string
}

type Status struct {
	Provider           string `json:"provider"`
	Revision           string `json:"revision"`
	Configured         bool   `json:"configured"`
	HasKey             bool   `json:"has_key"`
	EndpointConfigured bool   `json:"endpoint_configured"`
}

func (c Config) Status() Status {
	hasKey := c.CredentialRefs[c.Provider] != ""
	endpoint := c.Provider == "searxng" && c.BaseURL != ""
	return Status{
		Provider:           c.Provider,
		Revision:           c.Revision,
		HasKey:             hasKey,
		EndpointConfigured: endpoint,
		Configured:         c.Provider == "builtin" || config.WebSearchNeedsKey(c.Provider) && hasKey || endpoint,
	}
}

type CacheEntry struct {
	Value any
	Saved time.Time
}

type Service struct {
	mu          sync.Mutex
	secretMu    sync.RWMutex
	config      Config
	readKey     func(string) (string, error)
	searchCache map[string]CacheEntry
	fetchCache  map[string]CacheEntry
	fixed       http.RoundTripper
	direct      func(AddressClass) http.RoundTripper
}

func NewService() *Service {
	return &Service{
		config:      Config{Provider: "builtin", Revision: config.DefaultWebSearchRevision},
		searchCache: make(map[string]CacheEntry),
		fetchCache:  make(map[string]CacheEntry),
		fixed:       FixedTransport(),
		direct:      func(class AddressClass) http.RoundTripper { return DirectTransport(class) },
	}
}

func (w *Service) Configure(policy config.WebSearchPolicy, readKey func(string) (string, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.config.Revision != policy.Revision {
		clear(w.searchCache)
		clear(w.fetchCache)
	}
	w.config = Config{
		Provider:       policy.Provider,
		BaseURL:        policy.BaseURL,
		Revision:       policy.Revision,
		CredentialRefs: maps.Clone(policy.CredentialRefs),
	}
	w.readKey = readKey
}

// WaitForSecretReaders drains readers of the previous snapshot before the
// caller removes its credential. No reader holds this lock during network I/O.
func (w *Service) WaitForSecretReaders() {
	w.secretMu.Lock()
	w.secretMu.Unlock()
}

func (w *Service) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.config.Status()
}

func (w *Service) Snapshot() (Config, func(string) (string, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.config
	c.CredentialRefs = maps.Clone(c.CredentialRefs)
	return c, w.readKey
}

func (w *Service) SearchSnapshot() (Config, string, error) {
	w.secretMu.RLock()
	defer w.secretMu.RUnlock()
	cfg, readKey := w.Snapshot()
	if !config.WebSearchNeedsKey(cfg.Provider) {
		if cfg.Provider == "searxng" && cfg.BaseURL == "" {
			return cfg, "", contract.Fail("endpoint_not_configured")
		}
		return cfg, "", nil
	}
	ref := cfg.CredentialRefs[cfg.Provider]
	if ref == "" || readKey == nil {
		return cfg, "", contract.Fail("missing_api_key")
	}
	key, err := readKey(ref)
	if err != nil || key == "" || strings.ContainsFunc(key, unicode.IsControl) {
		return cfg, "", contract.Fail("missing_api_key")
	}
	return cfg, key, nil
}

func (w *Service) CacheLookup(tool, key string) (CacheEntry, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cache := w.cacheFor(tool)
	hit, ok := cache[key]
	return hit, ok
}

// CommitCache stores value into the tool's bounded cache if revision still matches.
// Caller may invoke under outer locks without holding w.mu.
func (w *Service) CommitCache(tool, rev, key string, value any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.config.Revision != rev {
		return
	}
	cache := w.cacheFor(tool)
	if _, exists := cache[key]; !exists && len(cache) >= CacheEntries {
		var oldest string
		for k, v := range cache {
			if oldest == "" || v.Saved.Before(cache[oldest].Saved) {
				oldest = k
			}
		}
		delete(cache, oldest)
	}
	cache[key] = CacheEntry{Value: value, Saved: time.Now()}
}

func (w *Service) cacheFor(tool string) map[string]CacheEntry {
	if tool == SearchTool {
		return w.searchCache
	}
	return w.fetchCache
}

func (w *Service) Execute(ctx context.Context, cfg Config, key string, args any) (any, error) {
	switch args := args.(type) {
	case FetchArgs:
		transport, closeIdle := BindTransport(ctx, w.direct(Public))
		defer closeIdle()
		return Fetch(ctx, &http.Client{Transport: transport, CheckRedirect: FetchRedirect}, args)
	case SearchArgs:
		client := &http.Client{Transport: w.fixed, CheckRedirect: NoRedirect}
		switch cfg.Provider {
		case "builtin":
			client.CheckRedirect = BingRedirect
		case "searxng":
			_, class, err := SearxEndpoint(cfg.BaseURL)
			if err != nil {
				return nil, err
			}
			client.Transport = w.direct(class)
		}
		transport, closeIdle := BindTransport(ctx, client.Transport)
		defer closeIdle()
		client.Transport = transport
		return Search(ctx, client, cfg, key, args)
	default:
		return nil, contract.Fail("invalid_request")
	}
}

func StampResult(v any, start time.Time, cached bool) any {
	switch value := v.(type) {
	case SearchResult:
		value.TookMS, value.Cached = time.Since(start).Milliseconds(), cached
		return value
	case FetchResult:
		value.TookMS, value.Cached = time.Since(start).Milliseconds(), cached
		return value
	default:
		return nil
	}
}

// SetTestTransports replaces fixed and direct HTTP round-trippers for tests.
func (w *Service) SetTestTransports(fixed http.RoundTripper, direct func(AddressClass) http.RoundTripper) {
	w.mu.Lock()
	w.fixed = fixed
	w.direct = direct
	w.mu.Unlock()
}

// CacheLen returns the current number of entries cached for tool (test helper).
func (w *Service) CacheLen(tool string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.cacheFor(tool))
}

// ExpireCacheForTest ages all entries for tool past CacheTTL (test helper).
func (w *Service) ExpireCacheForTest(tool string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cache := w.cacheFor(tool)
	expired := time.Now().Add(-CacheTTL - time.Second)
	for k, entry := range cache {
		entry.Saved = expired
		cache[k] = entry
	}
}
