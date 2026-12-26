// Package web implements workspace web_search and web_fetch normalization,
// SSRF protection, provider dispatch, caching, and proxy routing.
package web

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/executor/workspaceplugin"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const (
	SearchTool = "web_search"
	FetchTool  = "web_fetch"
)

type intRangeRule struct {
	Default int `json:"default"`
	Min     int `json:"min"`
	Max     int `json:"max"`
}

type webNormalizeRules struct {
	DigestPattern string `json:"digestPattern"`
	URL           struct {
		Schemes  []string `json:"schemes"`
		MaxRunes int      `json:"maxRunes"`
		MinPort  int      `json:"minPort"`
		MaxPort  int      `json:"maxPort"`
	} `json:"url"`
	WebSearch struct {
		CanonicalKeys   []string          `json:"canonicalKeys"`
		Aliases         map[string]string `json:"aliases"`
		QueryMaxRunes   int               `json:"queryMaxRunes"`
		Count           intRangeRule      `json:"count"`
		FreshnessEnum   []string          `json:"freshnessEnum"`
		LanguagePattern string            `json:"languagePattern"`
		CountryPattern  string            `json:"countryPattern"`
		Domains         struct {
			MaxItems      int    `json:"maxItems"`
			MaxInputRunes int    `json:"maxInputRunes"`
			MaxHostLength int    `json:"maxHostLength"`
			LabelPattern  string `json:"labelPattern"`
		} `json:"domains"`
	} `json:"web_search"`
	WebFetch struct {
		CanonicalKeys []string          `json:"canonicalKeys"`
		Aliases       map[string]string `json:"aliases"`
		ExtractMode   struct {
			Default string   `json:"default"`
			Enum    []string `json:"enum"`
		} `json:"extractMode"`
		MaxChars intRangeRule `json:"maxChars"`
	} `json:"web_fetch"`
}

var (
	rules = func() webNormalizeRules {
		var env struct {
			Web webNormalizeRules `json:"web"`
		}
		if err := json.Unmarshal([]byte(workspaceplugin.NormalizeRules), &env); err != nil {
			panic(err)
		}
		return env.Web
	}()

	languageRe    = regexp.MustCompile(rules.WebSearch.LanguagePattern)
	countryRe     = regexp.MustCompile(rules.WebSearch.CountryPattern)
	domainLabelRe = regexp.MustCompile(rules.WebSearch.Domains.LabelPattern)
	digestRe      = regexp.MustCompile(rules.DigestPattern)
)

func IsTool(name string) bool { return name == SearchTool || name == FetchTool }

func DigestValid(s string) bool { return digestRe.MatchString(s) }

func trimWebArg(value string) string {
	return strings.TrimFunc(value, func(r rune) bool { return r == '\uFEFF' || unicode.IsSpace(r) && r != '\u0085' })
}

// ParseBridgeArgs validates canonicalized bridge web_args and computes their
// length-prefixed SHA-256 digest.
func ParseBridgeArgs(tool string, raw json.RawMessage) (any, string, error) {
	args, _, digest, err := parseArgs(tool, raw, false)
	return args, digest, err
}

// NormalizeRawArgs validates raw model arguments (including declared aliases),
// returning canonical arguments, the raw digest input, and its SHA-256 hex digest.
func NormalizeRawArgs(tool string, raw json.RawMessage) (any, string, string, error) {
	return parseArgs(tool, raw, true)
}

func allowedKeys(canonical []string, aliases map[string]string, acceptAliases bool) []string {
	if !acceptAliases {
		return canonical
	}
	out := append([]string(nil), canonical...)
	for _, alias := range aliases {
		out = append(out, alias)
	}
	return out
}

func canonicalizeAliasFields(fields map[string]json.RawMessage, aliases map[string]string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(fields))
	aliasToCanon := make(map[string]string, len(aliases))
	for canon, alias := range aliases {
		aliasToCanon[alias] = canon
	}
	for k, v := range fields {
		if canon, isAlias := aliasToCanon[k]; isAlias {
			if _, hasCanon := fields[canon]; hasCanon {
				continue
			}
			out[canon] = v
			continue
		}
		out[k] = v
	}
	return out
}

func normalizeRawIntField(fields map[string]json.RawMessage, key string) error {
	raw, ok := fields[key]
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(string(raw))
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
		return contract.Fail("invalid_request")
	}
	num, ok := v.(json.Number)
	if !ok {
		return contract.Fail("invalid_request")
	}
	f, err := strconv.ParseFloat(string(num), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < math.MinInt32 || f > math.MaxInt32 {
		return contract.Fail("invalid_request")
	}
	rat, ok := new(big.Rat).SetString(string(num))
	if !ok || !rat.IsInt() || !rat.Num().IsInt64() {
		return contract.Fail("invalid_request")
	}
	fields[key] = json.RawMessage(strconv.FormatInt(rat.Num().Int64(), 10))
	return nil
}

func parseArgs(tool string, raw json.RawMessage, acceptAliases bool) (any, string, string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || !utf8.Valid(raw) {
		return nil, "", "", contract.Fail("invalid_request")
	}
	var allowed []string
	var aliases map[string]string
	var intField string
	switch tool {
	case FetchTool:
		allowed = allowedKeys(rules.WebFetch.CanonicalKeys, rules.WebFetch.Aliases, acceptAliases)
		aliases = rules.WebFetch.Aliases
		intField = "maxChars"
	case SearchTool:
		allowed = allowedKeys(rules.WebSearch.CanonicalKeys, rules.WebSearch.Aliases, acceptAliases)
		aliases = rules.WebSearch.Aliases
		intField = "count"
	default:
		return nil, "", "", contract.Fail("invalid_request")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return nil, "", "", contract.Fail("invalid_request")
		}
	}
	if acceptAliases {
		fields = canonicalizeAliasFields(fields, aliases)
	}
	for _, value := range fields {
		if string(bytes.TrimSpace(value)) == "null" {
			return nil, "", "", contract.Fail("invalid_request")
		}
	}
	if acceptAliases {
		if err := normalizeRawIntField(fields, intField); err != nil {
			return nil, "", "", err
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return nil, "", "", contract.Fail("invalid_request")
		}
		raw = encoded
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if tool == FetchTool {
		return decodeFetchArgs(decoder)
	}
	return decodeSearchArgs(decoder, fields)
}

func decodeFetchArgs(decoder *json.Decoder) (FetchArgs, string, string, error) {
	a := FetchArgs{ExtractMode: rules.WebFetch.ExtractMode.Default, MaxChars: rules.WebFetch.MaxChars.Default}
	if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF ||
		a.MaxChars < rules.WebFetch.MaxChars.Min || a.MaxChars > rules.WebFetch.MaxChars.Max ||
		!slices.Contains(rules.WebFetch.ExtractMode.Enum, a.ExtractMode) {
		return FetchArgs{}, "", "", contract.Fail("invalid_request")
	}
	a.URL = trimWebArg(a.URL)
	if _, err := ParseURL(a.URL); err != nil {
		return FetchArgs{}, "", "", err
	}
	input := DigestInput(FetchTool, a.URL, a.ExtractMode, strconv.Itoa(a.MaxChars))
	return a, input, contract.Revision([]byte(input)), nil
}

func decodeSearchArgs(decoder *json.Decoder, fields map[string]json.RawMessage) (SearchArgs, string, string, error) {
	a := SearchArgs{Count: rules.WebSearch.Count.Default}
	if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF || !normalizeSearchArgs(&a, fields) {
		return SearchArgs{}, "", "", contract.Fail("invalid_request")
	}
	input := DigestInput(SearchTool, append([]string{a.Query, strconv.Itoa(a.Count), a.Freshness, a.Language, a.Country}, a.Domains...)...)
	return a, input, contract.Revision([]byte(input)), nil
}

func normalizeSearchArgs(a *SearchArgs, fields map[string]json.RawMessage) bool {
	a.Query = trimWebArg(a.Query)
	if a.Query == "" || utf8.RuneCountInString(a.Query) > rules.WebSearch.QueryMaxRunes ||
		a.Count < rules.WebSearch.Count.Min || a.Count > rules.WebSearch.Count.Max ||
		len(a.Domains) > rules.WebSearch.Domains.MaxItems {
		return false
	}
	if _, set := fields["freshness"]; set && !slices.Contains(rules.WebSearch.FreshnessEnum, a.Freshness) {
		return false
	}
	if _, set := fields["language"]; set && !languageRe.MatchString(a.Language) {
		return false
	}
	if _, set := fields["country"]; set && !countryRe.MatchString(a.Country) {
		return false
	}
	a.Language, a.Country = strings.ToLower(a.Language), strings.ToUpper(a.Country)
	for i, value := range a.Domains {
		trimmed := trimWebArg(value)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > rules.WebSearch.Domains.MaxInputRunes {
			return false
		}
		domain := Host(trimmed)
		if len(domain) > rules.WebSearch.Domains.MaxHostLength || !strings.Contains(domain, ".") || strings.Trim(domain, "0123456789.") == "" {
			return false
		}
		for _, label := range strings.Split(domain, ".") {
			if !domainLabelRe.MatchString(label) {
				return false
			}
		}
		a.Domains[i] = domain
	}
	if len(a.Domains) == 0 {
		a.Domains = nil
	}
	return true
}

// DigestInput builds length-prefixed UTF-8 fields to avoid JSON escaping differences at the bridge.
func DigestInput(tool string, fields ...string) string {
	var b strings.Builder
	for _, field := range append([]string{tool}, fields...) {
		b.WriteString(strconv.Itoa(len(field)))
		b.WriteByte(':')
		b.WriteString(field)
	}
	return b.String()
}
