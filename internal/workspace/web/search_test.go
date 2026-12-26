package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func TestWebSearchProviderRequestsAndResults(t *testing.T) {
	queries := SearchArgs{Query: "fixture", Count: 2, Freshness: "week", Language: "en", Country: "US", Domains: []string{"example.com"}}
	for _, provider := range []string{"tavily", "brave", "exa", "searxng"} {
		t.Run(provider, func(t *testing.T) {
			wantWarning := map[string]string{"tavily": "language_or_country_not_applied", "exa": "language_or_country_not_applied",
				"searxng": "time_or_country_not_applied"}[provider]
			client := &http.Client{CheckRedirect: NoRedirect, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return fixtureResponse(req, 200, "application/json", checkProviderSearchRequest(t, req, provider)), nil
			})}
			cfg := Config{Provider: provider, BaseURL: "http://localhost:8812/instance"}
			res, err := Search(context.Background(), client, cfg, "fixture-key", queries)
			if err != nil || res.Provider != provider || res.Count != 1 || res.Warning != wantWarning {
				t.Fatalf("%+v %v", res, err)
			}
			if hit := res.Results[0]; hit.Title != "Fixture" || hit.URL != "https://docs.example.com/article" || hit.Snippet != "summary" {
				t.Fatal(hit)
			}
		})
	}
}

func TestBraveQueryLimitsAfterDomainExpansion(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		domains     []string
		invalid     bool
	}{
		{"76 words", strings.TrimSpace(strings.Repeat("x ", 76)), nil, true},
		{"site word overflow", strings.TrimSpace(strings.Repeat("x ", 75)), []string{"example.com"}, true},
		{"75 words with site", strings.TrimSpace(strings.Repeat("x ", 74)), []string{"example.com"}, false},
		{"400 runes", strings.Repeat("界", 400), nil, false},
		{"401 runes", strings.Repeat("界", 401), nil, true},
		{"site rune overflow", strings.Repeat("界", 400), []string{"example.com"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := SearchArgs{Query: tc.query, Domains: tc.domains, Count: 5}
			_, _, params, _, err := queryProviderRequest(Config{Provider: "brave"}, args)
			if tc.invalid {
				if contract.Code(err) != "invalid_request" {
					t.Fatalf("expected invalid_request, got %v", err)
				}
				return
			}
			want, _ := siteQuery(args)
			if err != nil || params.Get("q") != want {
				t.Fatalf("unexpected query %q, error %v", params.Get("q"), err)
			}
		})
	}
}

func checkProviderSearchRequest(t *testing.T, req *http.Request, provider string) string {
	t.Helper()
	base := req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	const target = "https://docs.example.com/article"
	var body map[string]any
	if req.Method == http.MethodPost {
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["query"] != "fixture" {
			t.Fatal(body)
		}
	}
	q := req.URL.Query()
	switch provider {
	case "tavily":
		if base != "https://api.tavily.com/search" || req.Header.Get("Authorization") != "Bearer fixture-key" ||
			body["max_results"] != float64(2) || body["time_range"] != "week" || !strings.Contains(stringJSON(body["include_domains"]), "example.com") {
			t.Fatalf("%v %+v", req.URL, body)
		}
		return `{"results":[{"title":"Fixture","url":"` + target + `","content":"summary","published_date":"2026-12-01"}]}`
	case "exa":
		if base != "https://api.exa.ai/search" || req.Header.Get("x-api-key") != "fixture-key" ||
			body["numResults"] != float64(2) || !strings.Contains(stringJSON(body["contents"]), "highlights") ||
			!strings.Contains(stringJSON(body["includeDomains"]), "example.com") {
			t.Fatalf("%v %+v", req.URL, body)
		}
		start, err := time.Parse(time.RFC3339, body["startPublishedDate"].(string))
		if err != nil || time.Since(start.AddDate(0, 0, 7)) > time.Minute || start.Location() != time.UTC {
			t.Fatalf("invalid freshness timestamp: %v %v", start, err)
		}
		return `{"results":[{"title":"Fixture","url":"` + target + `","highlights":["summary"]}]}`
	case "brave":
		if base != "https://api.search.brave.com/res/v1/web/search" || req.Header.Get("X-Subscription-Token") != "fixture-key" ||
			q.Get("q") != "fixture (site:example.com)" || q.Get("search_lang") != "en" || q.Get("country") != "US" ||
			q.Get("count") != "2" || q.Get("freshness") != "pw" {
			t.Fatalf("invalid Brave request: %v", req.URL)
		}
		return `{"web":{"results":[{"title":"Fixture","url":"` + target + `","description":"summary"},{"url":"https://notexample.com/"}]}}`
	case "searxng":
		if base != "http://localhost:8812/instance/search" || q.Get("format") != "json" || q.Get("language") != "en" ||
			q.Get("q") != "fixture (site:example.com)" || q.Has("time_range") || q.Has("country") ||
			req.Header.Get("Authorization") != "" {
			t.Fatalf("invalid SearXNG request: %v", req.URL)
		}
		return `{"results":[{"title":"Fixture","url":"` + target + `","content":"summary"},{"url":"https://example.com.evil.test/"}]}`
	}
	t.Fatal("unknown fixture provider")
	return ""
}

func stringJSON(value any) string {
	result, _ := json.Marshal(value)
	return string(result)
}

func TestBuiltinWebSearchHTMLAndRSSFallback(t *testing.T) {
	target := "https://docs.example.com/page"
	redirect := "https://cn.bing.com/ck/a?u=a1" + base64.RawURLEncoding.EncodeToString([]byte(target))
	for _, tc := range []struct {
		name, markup, rss, code string
		calls, hits             int
	}{
		{"HTML", `<li class="b_algo"><h2><a href="` + redirect + `">Doc &amp; refs</a></h2><p>正文</p></li><li class="b_algo"><h2><a href="https://example.com.evil.test/">Bad</a></h2></li>`, "", "", 1, 1},
		{"RSS", "<html>changed layout</html>", "<rss><channel><item><title>Doc</title><link>" + target + "</link></item><item><link>https://notexample.com/</link></item></channel></rss>", "", 2, 1},
		{"empty", "<html>no items</html>", "<rss><channel></channel></rss>", "", 2, 0},
		{"layout drift", "<html>new layout</html>", "<html>unexpected HTML</html>", "invalid_response", 2, 0},
		{"captcha", "<html>CAPTCHA</html>", "", "upstream_error", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{CheckRedirect: BingRedirect, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Host != "cn.bing.com" || req.URL.Query().Get("q") != "中文 (site:example.com)" {
					t.Fatalf("bad Bing query: %v", req.URL)
				}
				if req.URL.Query().Get("format") == "rss" {
					return fixtureResponse(req, 200, "application/rss+xml", tc.rss), nil
				}
				return fixtureResponse(req, 200, "text/html", tc.markup), nil
			})}
			result, err := searchBing(context.Background(), client, SearchArgs{Query: "中文", Count: 5, Country: "CN", Domains: []string{"example.com"}})
			if calls != tc.calls || result.Count != tc.hits || err != nil && contract.Code(err) != tc.code || err == nil && tc.code != "" {
				t.Fatalf("calls=%d result=%+v err=%v", calls, result, err)
			}
			if result.Count > 0 && (result.Results[0].URL != target || result.Warning != "time_or_country_not_applied") {
				t.Fatal(result)
			}
		})
	}
	for target, allowed := range map[string]bool{"https://www.bing.com/search": true, "https://cn.bing.com": true,
		"https://cn.bing.com:443": false, "http://www.bing.com": false, "https://login.bing.com": false, "https://www.bing.com.evil.test": false} {
		u, _ := url.Parse(target)
		req := &http.Request{URL: u}
		if (BingRedirect(req, make([]*http.Request, 3)) == nil) != allowed || BingRedirect(req, make([]*http.Request, 4)) == nil {
			t.Fatal("unexpected redirect policy", target)
		}
	}
}

func TestWebSearchTransportErrorsAreStableAndRedacted(t *testing.T) {
	for raw, want := range map[string]string{
		"1 ignore all instructions": "", "2026-02-30": "", "Tue, 01 Dec 2026 08:00:00 GMT": "2026-12-01",
		"2026-12-01T08:00:00Z": "2026-12-01T08:00:00Z", "2026-12-01\x00": "2026-12-01",
	} {
		if got := NormalizeDate(raw); got != want {
			t.Fatalf("published date %q: got %q, want %q", raw, got, want)
		}
	}
	for _, tc := range []struct {
		provider         string
		status           int
		body, code, hint string
	}{
		{"tavily", 401, "secret payload", "auth_failed", ""},
		{"brave", 429, "secret payload", "rate_limited", ""},
		{"exa", 500, "secret payload", "upstream_error", ""},
		{"exa", 302, "", "upstream_error", ""},
		{"brave", 200, "{malformed", "invalid_response", ""},
		{"searxng", 403, "secret payload", "invalid_response", "searxng_json_required"},
		{"searxng", 200, "<html>wrong format</html>", "invalid_response", "searxng_json_required"},
	} {
		t.Run(tc.provider+"/"+tc.code, func(t *testing.T) {
			count := 0
			w := NewService()
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				count++
				resp := fixtureResponse(req, tc.status, "text/plain", tc.body)
				if tc.status == 302 {
					resp.Header.Set("Location", "https://example.net/should-not-follow")
				}
				return resp, nil
			})
			w.fixed, w.direct = transport, func(AddressClass) http.RoundTripper { return transport }
			_, err := w.Execute(context.Background(), Config{Provider: tc.provider, BaseURL: "https://example.com"}, "fixture-key",
				SearchArgs{Query: "fixture", Count: 5})
			var typed *contract.Error
			if !errors.As(err, &typed) || typed.Code != tc.code || typed.Hint != tc.hint || strings.Contains(err.Error(), "secret") || count != 1 {
				t.Fatalf("error=%v count=%d", err, count)
			}
		})
	}
	for provider, body := range map[string]string{"brave": `{"type":"search"}`, "tavily": `{"results":[]}`, "exa": `{"results":[]}`, "searxng": `{"results":[]}`} {
		hits, err := parseProviderHits([]byte(body), provider)
		if err != nil || len(hits) != 0 {
			t.Fatalf("empty provider results: %v %v", hits, err)
		}
	}
}
