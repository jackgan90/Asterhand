package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type SearchArgs struct {
	Query     string   `json:"query"`
	Count     int      `json:"count"`
	Freshness string   `json:"freshness,omitempty"`
	Language  string   `json:"language,omitempty"`
	Country   string   `json:"country,omitempty"`
	Domains   []string `json:"domains,omitempty"`
}

type SearchHit struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet"`
	Published string `json:"published,omitempty"`
	SiteName  string `json:"site_name,omitempty"`
}

type SearchResult struct {
	Provider string      `json:"provider"`
	Query    string      `json:"query"`
	Count    int         `json:"count"`
	Results  []SearchHit `json:"results"`
	TookMS   int64       `json:"took_ms"`
	Cached   bool        `json:"cached,omitempty"`
	Warning  string      `json:"warning,omitempty"`
}

type upstreamHit struct {
	Title         string   `json:"title"`
	URL           string   `json:"url"`
	Description   string   `json:"description"`
	Content       string   `json:"content"`
	Published     string   `json:"publishedDate"`
	PublishedDate string   `json:"published_date"`
	PageAge       string   `json:"page_age"`
	Highlights    []string `json:"highlights"`
}

func siteQuery(args SearchArgs) (string, error) {
	if len(args.Domains) == 0 {
		return args.Query, nil
	}
	query := args.Query + " (site:" + strings.Join(args.Domains, " OR site:") + ")"
	if utf8.RuneCountInString(query) > rules.WebSearch.QueryMaxRunes {
		return "", contract.Fail("invalid_request")
	}
	return query, nil
}

func Search(ctx context.Context, client *http.Client, cfg Config, key string, args SearchArgs) (SearchResult, error) {
	if cfg.Provider == "builtin" {
		return searchBing(ctx, client, args)
	}
	req, warning, err := providerSearchRequest(ctx, cfg, key, args)
	if err != nil {
		return SearchResult{}, err
	}
	body, err := searchResponse(ctx, client, req, cfg.Provider)
	if err != nil {
		return SearchResult{}, err
	}
	hits, err := parseProviderHits(body, cfg.Provider)
	if err != nil {
		if cfg.Provider == "searxng" {
			return SearchResult{}, searxJSONRequired()
		}
		return SearchResult{}, err
	}
	return finishSearch(cfg.Provider, args, hits, warning), nil
}

func providerSearchRequest(ctx context.Context, cfg Config, key string, a SearchArgs) (*http.Request, string, error) {
	var endpoint, authHeader, warning string
	var body map[string]any
	var params url.Values
	switch cfg.Provider {
	case "tavily":
		endpoint, authHeader = "https://api.tavily.com/search", "Authorization"
		body = map[string]any{"query": a.Query, "max_results": a.Count, "include_published_date": true}
		if tavilyLanguage.MatchString(a.Language) {
			body["language"], body["filter_by_language"] = a.Language, true
		}
		if a.Country != "" || a.Language != "" && body["language"] == nil {
			warning = "language_or_country_not_applied"
		}
		if a.Freshness != "" {
			body["time_range"] = a.Freshness
		}
		if len(a.Domains) > 0 {
			body["include_domains"] = a.Domains
		}
		key = "Bearer " + key
	case "exa":
		endpoint, authHeader = "https://api.exa.ai/search", "x-api-key"
		body = map[string]any{
			"query":      a.Query,
			"numResults": a.Count,
			"contents":   map[string]any{"highlights": map[string]int{"maxCharacters": 1200}},
		}
		if len(a.Domains) > 0 {
			body["includeDomains"] = a.Domains
		}
		if a.Freshness != "" {
			now := time.Now().UTC()
			start := map[string]time.Time{
				"day": now.AddDate(0, 0, -1), "week": now.AddDate(0, 0, -7),
				"month": now.AddDate(0, -1, 0), "year": now.AddDate(-1, 0, 0),
			}[a.Freshness]
			body["startPublishedDate"] = start.Format(time.RFC3339)
		}
		if a.Language != "" || a.Country != "" {
			warning = "language_or_country_not_applied"
		}
	case "brave", "searxng":
		var err error
		endpoint, authHeader, params, warning, err = queryProviderRequest(cfg, a)
		if err != nil {
			return nil, "", err
		}
	default:
		return nil, "", contract.Fail("invalid_request")
	}
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		data, _ = json.Marshal(body)
	}
	if params != nil {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, "", contract.Fail("invalid_request")
	}
	SetHeaders(req, "application/json")
	if authHeader != "" {
		req.Header.Set(authHeader, key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, warning, nil
}

func queryProviderRequest(cfg Config, a SearchArgs) (endpoint, auth string, params url.Values, warning string, err error) {
	query, err := siteQuery(a)
	if err != nil {
		return "", "", nil, "", err
	}
	params = url.Values{"q": {query}}
	if cfg.Provider == "brave" {
		if len(strings.Fields(query)) > 75 || utf8.RuneCountInString(query) > 400 {
			return "", "", nil, "", contract.Fail("invalid_request")
		}
		params.Set("count", strconv.Itoa(a.Count))
		if a.Language != "" {
			params.Set("search_lang", a.Language)
		}
		if a.Country != "" {
			params.Set("country", a.Country)
		}
		if a.Freshness != "" {
			params.Set("freshness", map[string]string{"day": "pd", "week": "pw", "month": "pm", "year": "py"}[a.Freshness])
		}
		return "https://api.search.brave.com/res/v1/web/search", "X-Subscription-Token", params, "", nil
	}
	u, _, err := SearxEndpoint(cfg.BaseURL)
	if err != nil {
		return "", "", nil, "", err
	}
	params.Set("format", "json")
	if a.Language != "" {
		params.Set("language", a.Language)
	}
	if a.Freshness != "" && a.Freshness != "week" {
		params.Set("time_range", a.Freshness)
	}
	if a.Freshness == "week" || a.Country != "" {
		warning = "time_or_country_not_applied"
	}
	return u.JoinPath("search").String(), "", params, warning, nil
}

func searxJSONRequired() error {
	return &contract.Error{Code: "invalid_response", Hint: "searxng_json_required"}
}

func searchResponse(ctx context.Context, client *http.Client, req *http.Request, provider string) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, HTTPError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		switch provider {
		case "searxng":
			return nil, searxJSONRequired()
		case "builtin":
			return nil, contract.Fail("upstream_error")
		}
	}
	if err := HTTPStatus(resp.StatusCode); err != nil {
		return nil, err
	}
	body, truncated, err := ReadBody(resp)
	if err != nil {
		return nil, HTTPError(ctx, err)
	}
	if truncated {
		return nil, contract.Fail("invalid_response")
	}
	return body, nil
}

func parseProviderHits(body []byte, provider string) ([]SearchHit, error) {
	var response struct {
		Results []upstreamHit `json:"results"`
		Web     *struct {
			Results []upstreamHit `json:"results"`
		} `json:"web"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, contract.Fail("invalid_response")
	}
	raw := response.Results
	if provider == "brave" {
		switch {
		case response.Web != nil:
			raw = response.Web.Results
		case response.Type == "search":
			// Brave omits web when the response has no web section.
			raw = []upstreamHit{}
		}
	}
	if raw == nil {
		return nil, contract.Fail("invalid_response")
	}
	out := make([]SearchHit, 0, len(raw))
	for _, item := range raw {
		hit := SearchHit{Title: item.Title, URL: item.URL}
		switch provider {
		case "tavily":
			hit.Snippet, hit.Published = item.Content, item.PublishedDate
		case "exa":
			hit.Snippet, hit.Published = strings.Join(item.Highlights, " "), item.Published
		case "brave":
			hit.Snippet, hit.Published = item.Description, item.PageAge
		case "searxng":
			hit.Snippet, hit.Published = item.Content, item.Published
		}
		out = append(out, hit)
	}
	return out, nil
}

var tavilyLanguage = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]{2})?$`)

func finishSearch(provider string, args SearchArgs, hits []SearchHit, warning string) SearchResult {
	out := SearchResult{Provider: provider, Query: args.Query, Results: []SearchHit{}, Warning: warning}
	for _, hit := range hits {
		hit.URL = strings.TrimSpace(StripControls(hit.URL))
		u, err := ParseURL(hit.URL)
		if err != nil || !MatchesSearchDomain(u.Hostname(), args.Domains) {
			continue
		}
		hit.URL = u.String()
		if utf8.RuneCountInString(hit.URL) > rules.URL.MaxRunes {
			continue
		}
		hit.Published = NormalizeDate(hit.Published)
		hit.Title = capRunes(hit.Title, 300)
		hit.Snippet = capRunes(hit.Snippet, 1200)
		hit.SiteName = capRunes(Host(u.Hostname()), 128)
		out.Results = append(out.Results, hit)
		if len(out.Results) == args.Count {
			break
		}
	}
	out.Count = len(out.Results)
	return out
}

func capRunes(value string, limit int) string {
	for i := range value {
		if limit == 0 {
			return value[:i]
		}
		limit--
	}
	return value
}

func searchBing(ctx context.Context, client *http.Client, args SearchArgs) (SearchResult, error) {
	query, err := siteQuery(args)
	if err != nil {
		return SearchResult{}, err
	}
	host := "www.bing.com"
	if strings.HasPrefix(strings.ToLower(args.Language), "zh") ||
		strings.ContainsFunc(args.Query, func(r rune) bool {
			return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
		}) {
		host = "cn.bing.com"
	}
	warning := ""
	if args.Freshness != "" || args.Country != "" {
		warning = "time_or_country_not_applied"
	}
	params := url.Values{"q": {query}}
	htmlBody, err := fetchBingFormat(ctx, client, host, params, "text/html")
	if err != nil && contract.Code(err) != "invalid_response" {
		return SearchResult{}, err
	}
	hits := scanBingHTML(string(htmlBody))
	if len(hits) == 0 {
		if bytes.Contains(bytes.ToLower(htmlBody), []byte("captcha")) {
			return SearchResult{}, contract.Fail("upstream_error")
		}
		params.Set("format", "rss")
		body, err := fetchBingFormat(ctx, client, host, params, "application/rss+xml")
		if err != nil {
			return SearchResult{}, err
		}
		hits, err = parseBingRSS(body)
		if err != nil {
			return SearchResult{}, err
		}
	}
	return finishSearch("builtin", args, hits, warning), nil
}

func fetchBingFormat(ctx context.Context, client *http.Client, host string, params url.Values, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/search?"+params.Encode(), nil)
	if err != nil {
		return nil, contract.Fail("invalid_request")
	}
	SetHeaders(req, accept)
	return searchResponse(ctx, client, req, "builtin")
}

var (
	bingListTag = regexp.MustCompile(`(?is)<li\b([^>]*)>`)
	bingClass   = regexp.MustCompile(`(?i)\sclass\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	bingHeading = regexp.MustCompile(`(?is)<h2\b[^>]*>(.*?)</h2\s*>`)
	bingAnchor  = regexp.MustCompile(`(?is)<a\b[^>]*?\shref\s*=\s*(?:"([^"]*)"|'([^']*)')[^>]*>(.*?)</a\s*>`)
	bingSnippet = regexp.MustCompile(`(?is)<p\b[^>]*>(.*?)</p\s*>`)
	webHTMLTag  = regexp.MustCompile(`<[^>]*>`)
)

func scanBingHTML(body string) []SearchHit {
	var hits []SearchHit
	starts := bingListTag.FindAllStringSubmatchIndex(body, -1)
	for i, start := range starts {
		attr := bingClass.FindStringSubmatch(body[start[2]:start[3]])
		if len(attr) == 0 || !strings.Contains(" "+strings.Join(strings.Fields(strings.Join(attr[1:], " ")), " ")+" ", " b_algo ") {
			continue
		}
		end := len(body)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := body[start[1]:end]
		heading := bingHeading.FindStringSubmatch(block)
		if len(heading) == 0 {
			continue
		}
		anchor := bingAnchor.FindStringSubmatch(heading[1])
		if len(anchor) == 0 {
			continue
		}
		target := bingLink(html.UnescapeString(anchor[1] + anchor[2]))
		if target == "" {
			continue
		}
		hit := SearchHit{Title: html.UnescapeString(webHTMLTag.ReplaceAllString(anchor[3], "")), URL: target}
		if snippet := bingSnippet.FindStringSubmatch(block); len(snippet) > 0 {
			hit.Snippet = html.UnescapeString(webHTMLTag.ReplaceAllString(snippet[1], ""))
		}
		hits = append(hits, hit)
	}
	return hits
}

func bingLink(link string) string {
	u, err := ParseURL(link)
	if err != nil {
		return ""
	}
	if BingOrigin(u) && u.Path == "/ck/a" {
		encoded, ok := strings.CutPrefix(u.Query().Get("u"), "a1")
		if !ok {
			return ""
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
		if err != nil {
			return ""
		}
		link = string(raw)
		if _, err = ParseURL(link); err != nil {
			return ""
		}
	}
	return link
}

func parseBingRSS(body []byte) ([]SearchHit, error) {
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Channel *struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				Published   string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil || feed.Channel == nil {
		return nil, contract.Fail("invalid_response")
	}
	var hits []SearchHit
	for _, item := range feed.Channel.Items {
		hits = append(hits, SearchHit{Title: item.Title, URL: bingLink(item.Link), Snippet: item.Description, Published: item.Published})
	}
	return hits, nil
}
