package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/config"
)

const (
	webSearchTool     = "web_search"
	webFetchTool      = "web_fetch"
	defaultWebTimeout = 20 * time.Second
	maxWebTimeout     = 30 * time.Second
	webCacheTTL       = 15 * time.Minute
	webCacheEntries   = 64
)

type WebSearchConfig struct {
	Provider       string
	BaseURL        string
	CredentialRefs map[string]string
	Revision       string
}

type WebSearchStatus struct {
	Provider           string `json:"provider"`
	Revision           string `json:"revision"`
	Configured         bool   `json:"configured"`
	HasKey             bool   `json:"has_key"`
	EndpointConfigured bool   `json:"endpoint_configured"`
}

func (c WebSearchConfig) Status() WebSearchStatus {
	hasKey := c.CredentialRefs[c.Provider] != ""
	endpoint := c.Provider == "searxng" && c.BaseURL != ""
	return WebSearchStatus{Provider: c.Provider, Revision: c.Revision, HasKey: hasKey, EndpointConfigured: endpoint,
		Configured: c.Provider == "builtin" || config.WebSearchNeedsKey(c.Provider) && hasKey || endpoint}
}

type webCacheEntry struct {
	value any
	saved time.Time
}

type webService struct {
	mu          sync.Mutex
	secretMu    sync.RWMutex
	config      WebSearchConfig
	readKey     func(string) (string, error)
	searchCache map[string]webCacheEntry
	fetchCache  map[string]webCacheEntry
	fixed       http.RoundTripper
	direct      func(webAddressClass) http.RoundTripper
}

func newWebService() *webService {
	return &webService{
		config:      WebSearchConfig{Provider: "builtin", Revision: config.DefaultWebSearchRevision},
		searchCache: make(map[string]webCacheEntry), fetchCache: make(map[string]webCacheEntry),
		fixed:  fixedWebTransport(),
		direct: func(class webAddressClass) http.RoundTripper { return directWebTransport(class) },
	}
}

func (s *Service) ConfigureWebSearch(policy config.WebSearchPolicy, readKey func(string) (string, error)) {
	w := s.web
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.config.Revision != policy.Revision {
		clear(w.searchCache)
		clear(w.fetchCache)
	}
	w.config = WebSearchConfig{Provider: policy.Provider, BaseURL: policy.BaseURL, Revision: policy.Revision,
		CredentialRefs: maps.Clone(policy.CredentialRefs)}
	w.readKey = readKey
}

// WaitForWebSecretReaders drains readers of the previous snapshot before the
// caller removes its credential. No reader holds this lock during network I/O.
func (s *Service) WaitForWebSecretReaders() {
	s.web.secretMu.Lock()
	s.web.secretMu.Unlock()
}

func (w *webService) status() WebSearchStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.config.Status()
}

func (w *webService) snapshot() (WebSearchConfig, func(string) (string, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.config
	c.CredentialRefs = maps.Clone(c.CredentialRefs)
	return c, w.readKey
}

func (w *webService) searchSnapshot() (WebSearchConfig, string, error) {
	w.secretMu.RLock()
	defer w.secretMu.RUnlock()
	cfg, readKey := w.snapshot()
	if !config.WebSearchNeedsKey(cfg.Provider) {
		if cfg.Provider == "searxng" && cfg.BaseURL == "" {
			return cfg, "", fail("endpoint_not_configured")
		}
		return cfg, "", nil
	}
	ref := cfg.CredentialRefs[cfg.Provider]
	if ref == "" || readKey == nil {
		return cfg, "", fail("missing_api_key")
	}
	key, err := readKey(ref)
	if err != nil || key == "" || strings.ContainsFunc(key, unicode.IsControl) {
		return cfg, "", fail("missing_api_key")
	}
	return cfg, key, nil
}

func isWebTool(name string) bool { return name == webSearchTool || name == webFetchTool }

func isCancellableBridgeTool(name string) bool {
	return isWebTool(name) || name == readPDFTool || name == readImageTool || name == materializeAttachmentTool
}

func isReadOnlyFileTool(name string) bool {
	return name == "read_file" || name == "list_dir" || name == "search_files"
}

// These calls can be drained on stop and retired after a crash. Attachment
// publication is create-only and a retry checks the digest before reuse.
func isRestartSafeTool(name string) bool {
	return isCancellableBridgeTool(name) || isReadOnlyFileTool(name)
}

func (s *Service) enterWebCall(ctx context.Context, req bridgeRequest, tool, digest string) (context.Context, *schedEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if s.turn == "" || req.Run != s.turn || !strings.EqualFold(req.Conversation, s.scope.Conversation) {
		return nil, nil, fail("invalid_turn")
	}
	if !s.enabled || !platformSupported() || s.scope.Policy != s.policy || s.blocked {
		return nil, nil, fail("not_authorized")
	}
	if s.turnCancelled {
		return nil, nil, fail("cancelled")
	}
	c := s.callsByID[req.ID]
	if c == nil || c.op.Scope != s.scope || c.op.Tool != tool || c.webRequestDigest == "" {
		return nil, nil, fail("invalid_call")
	}
	e := c.entry
	if e.admissionClosed || e.phase != PhaseRunning {
		return nil, nil, fail("cancelled")
	}
	if digest != c.webRequestDigest {
		return nil, nil, fail("fingerprint_mismatch")
	}
	if e.webExecuted {
		return nil, nil, fail("duplicate_execution")
	}
	timeout := defaultWebTimeout
	if req.TimeoutSec > 0 {
		timeout = time.Duration(min(req.TimeoutSec, int(maxWebTimeout/time.Second))) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	e.webExecuted, e.cancelFn = true, cancel
	e.inflight++
	return ctx, e, nil
}

// closeTurnAdmissionLocked closes the turn before inspecting the scheduler.
// Signal all selected calls before waiting for their work to exit.
func (s *Service) closeTurnAdmissionLocked(turn, reason string, cancellableOnly bool) []string {
	return s.closeAdmissionsLocked(reason, func(e *schedEntry) bool {
		return e.scope.Turn == turn && (!cancellableOnly || isCancellableBridgeTool(e.tool))
	})
}

func (s *Service) closeAdmissionsLocked(reason string, includes func(*schedEntry) bool) []string {
	s.turnCancelled = true
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	var ids []string
	for id, e := range s.sched.entries {
		if e.system || !includes(e) {
			continue
		}
		e.admissionClosed, e.cancelReason = true, reason
		if e.cancelFn != nil {
			e.cancelFn()
		}
		ids = append(ids, id)
	}
	s.sched.broadcastLocked()
	return ids
}

func (s *Service) finishStoppedNonBlockingCalls(ids []string, reason string) error {
	var firstErr error
	for _, id := range ids {
		s.sched.mu.Lock()
		e := s.sched.entries[id]
		var prepared <-chan struct{}
		if e != nil {
			prepared = e.readPrepared
		}
		s.sched.mu.Unlock()
		_ = s.CancelCall(id, reason)
		if prepared != nil {
			<-prepared
			if _, err := s.End(id, "cancelled", reason); err != nil && Code(err) != "not_found" && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *Service) closeCancellableCall(e *schedEntry) {
	s.sched.mu.Lock()
	if e.cancelFn != nil {
		e.cancelFn()
		e.cancelFn = nil
	}
	e.inflight--
	s.sched.broadcastLocked()
	s.sched.mu.Unlock()
}

func (s *Service) callWeb(ctx context.Context, req bridgeRequest) (any, error) {
	tool := webFetchTool
	if req.Action == "web/search" {
		tool = webSearchTool
	}
	args, digest, err := parseWebArgs(tool, req.WebArgs)
	if err != nil {
		return nil, err
	}
	ctx, entry, err := s.enterWebCall(ctx, req, tool, digest)
	if err != nil {
		return nil, err
	}
	defer s.closeCancellableCall(entry)

	w := s.web
	var cfg WebSearchConfig
	var key string
	cache := w.fetchCache
	if tool == webSearchTool {
		cfg, key, err = w.searchSnapshot()
		if err != nil {
			return nil, err
		}
		cache = w.searchCache
	} else {
		cfg, _ = w.snapshot()
	}
	cacheKey := cfg.Revision + ":" + cfg.Provider + ":" + digest
	start := time.Now()
	w.mu.Lock()
	hit, exists := cache[cacheKey]
	w.mu.Unlock()
	if ctx.Err() != nil {
		return nil, webHTTPError(ctx, ctx.Err())
	}
	if exists && start.Sub(hit.saved) < webCacheTTL {
		return stampWebResult(hit.value, start, true), nil
	}
	result, err := w.execute(ctx, cfg, key, args)
	if err != nil || ctx.Err() != nil {
		return nil, webHTTPError(ctx, err)
	}
	if fetched, ok := result.(webFetchResult); !ok || !fetched.Truncated {
		s.commitWebCache(ctx, entry, cfg.Revision, cacheKey, cache, result)
	}
	return stampWebResult(result, start, false), nil
}

func (w *webService) execute(ctx context.Context, cfg WebSearchConfig, key string, args any) (any, error) {
	switch args := args.(type) {
	case webFetchArgs:
		transport, closeIdle := bindWebTransport(ctx, w.direct(webPublic))
		defer closeIdle()
		return fetchWeb(ctx, &http.Client{Transport: transport, CheckRedirect: webFetchRedirect}, args)
	case webSearchArgs:
		client := &http.Client{Transport: w.fixed, CheckRedirect: noWebRedirect}
		switch cfg.Provider {
		case "builtin":
			client.CheckRedirect = bingRedirect
		case "searxng":
			_, class, err := searxEndpoint(cfg.BaseURL)
			if err != nil {
				return nil, err
			}
			client.Transport = w.direct(class)
		}
		transport, closeIdle := bindWebTransport(ctx, client.Transport)
		defer closeIdle()
		client.Transport = transport
		return searchWeb(ctx, client, cfg, key, args)
	default:
		return nil, fail("invalid_request")
	}
}

func stampWebResult(v any, start time.Time, cached bool) any {
	switch value := v.(type) {
	case webSearchResult:
		value.TookMS, value.Cached = time.Since(start).Milliseconds(), cached
		return value
	case webFetchResult:
		value.TookMS, value.Cached = time.Since(start).Milliseconds(), cached
		return value
	default:
		return nil
	}
}

func (s *Service) commitWebCache(ctx context.Context, e *schedEntry, rev, key string, cache map[string]webCacheEntry, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	s.web.mu.Lock()
	defer s.web.mu.Unlock()
	if ctx.Err() != nil || e.admissionClosed || s.turnCancelled || s.web.config.Revision != rev {
		return
	}
	if _, exists := cache[key]; !exists && len(cache) >= webCacheEntries {
		var oldest string
		for k, v := range cache {
			if oldest == "" || v.saved.Before(cache[oldest].saved) {
				oldest = k
			}
		}
		delete(cache, oldest)
	}
	cache[key] = webCacheEntry{value: value, saved: time.Now()}
}

var (
	webLanguage      = regexp.MustCompile(`^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,4})?$`)
	webCountry       = regexp.MustCompile(`^[A-Za-z]{2}$`)
	webDomainLabel   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	webDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func trimWebArg(value string) string {
	return strings.TrimFunc(value, func(r rune) bool { return r == '\uFEFF' || unicode.IsSpace(r) && r != '\u0085' })
}

func parseWebArgs(tool string, raw json.RawMessage) (any, string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || !utf8.Valid(raw) {
		return nil, "", fail("invalid_request")
	}
	allowed := []string{"query", "count", "freshness", "language", "country", "domains"}
	if tool == webFetchTool {
		allowed = []string{"url", "extractMode", "maxChars"}
	}
	for key, value := range fields {
		if !slices.Contains(allowed, key) || string(value) == "null" {
			return nil, "", fail("invalid_request")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if tool == webFetchTool {
		a := webFetchArgs{ExtractMode: "markdown", MaxChars: 16000}
		if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF ||
			a.MaxChars < 100 || a.MaxChars > 20000 || a.ExtractMode != "markdown" && a.ExtractMode != "text" {
			return nil, "", fail("invalid_request")
		}
		a.URL = trimWebArg(a.URL)
		if _, err := parseWebURL(a.URL); err != nil {
			return nil, "", err
		}
		return a, webArgsDigest(tool, a.URL, a.ExtractMode, strconv.Itoa(a.MaxChars)), nil
	}
	a := webSearchArgs{Count: 5}
	if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF || !normalizeSearchArgs(&a, fields) {
		return nil, "", fail("invalid_request")
	}
	return a, webArgsDigest(tool, append([]string{a.Query, strconv.Itoa(a.Count), a.Freshness, a.Language, a.Country}, a.Domains...)...), nil
}

func normalizeSearchArgs(a *webSearchArgs, fields map[string]json.RawMessage) bool {
	a.Query = trimWebArg(a.Query)
	if a.Query == "" || utf8.RuneCountInString(a.Query) > 500 || a.Count < 1 || a.Count > 10 || len(a.Domains) > 10 {
		return false
	}
	if _, set := fields["freshness"]; set {
		switch a.Freshness {
		case "day", "week", "month", "year":
		default:
			return false
		}
	}
	if _, set := fields["language"]; set && !webLanguage.MatchString(a.Language) {
		return false
	}
	if _, set := fields["country"]; set && !webCountry.MatchString(a.Country) {
		return false
	}
	a.Language, a.Country = strings.ToLower(a.Language), strings.ToUpper(a.Country)
	for i, value := range a.Domains {
		domain := webHost(trimWebArg(value))
		if len(domain) > 253 || !strings.Contains(domain, ".") || strings.Trim(domain, "0123456789.") == "" {
			return false
		}
		for _, label := range strings.Split(domain, ".") {
			if !webDomainLabel.MatchString(label) {
				return false
			}
		}
		a.Domains[i] = domain
	}
	return true
}

// Length-prefixed UTF-8 fields avoid JSON escaping differences at the bridge.
func webArgsDigest(tool string, fields ...string) string {
	var b strings.Builder
	for _, field := range append([]string{tool}, fields...) {
		b.WriteString(strconv.Itoa(len(field)))
		b.WriteByte(':')
		b.WriteString(field)
	}
	return revision([]byte(b.String()))
}
