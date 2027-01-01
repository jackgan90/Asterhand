package i18n

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type guardRules struct {
	Schema           int               `json:"schema"`
	GoCheckedDirs    []string          `json:"go_checked_dirs"`
	JSCheckedDirs    []string          `json:"js_checked_dirs"`
	HTMLCheckedFiles []string          `json:"html_checked_files"`
	ExcludedPaths    []string          `json:"excluded_paths"`
	GoSymbolExempts  []symbolExemption `json:"go_symbol_exemptions"`
	JSUISinks        []jsSinkRule      `json:"js_ui_sinks"`
	GoDesktopUISinks []goSinkRule      `json:"go_desktop_ui_sinks"`
}

type jsSinkRule struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	ArgIndices []int    `json:"arg_indices"`
	Attributes []string `json:"attributes"`
}

func (r *jsSinkRule) UnmarshalJSON(data []byte) error {
	var shorthand string
	if err := json.Unmarshal(data, &shorthand); err == nil {
		if strings.TrimSpace(shorthand) == "" {
			return fmt.Errorf("empty js_ui_sinks shorthand")
		}
		*r = jsSinkRule{Kind: "call", Name: strings.TrimSpace(shorthand), ArgIndices: []int{0}}
		return nil
	}
	type rawRule jsSinkRule
	var parsed rawRule
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	if strings.TrimSpace(parsed.Name) == "" {
		return fmt.Errorf("js_ui_sinks entry missing name")
	}
	switch parsed.Kind {
	case "property", "call":
	case "attribute_call":
		if len(parsed.Attributes) == 0 {
			return fmt.Errorf("js_ui_sinks attribute_call %q missing attributes", parsed.Name)
		}
	default:
		return fmt.Errorf("unsupported js_ui_sinks kind %q", parsed.Kind)
	}
	*r = jsSinkRule(parsed)
	return nil
}

type goSinkRule struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Receiver   string   `json:"receiver"`
	Method     string   `json:"method"`
	ProcNames  []string `json:"proc_names"`
	ArgIndices []int    `json:"arg_indices"`
}

func (r *goSinkRule) UnmarshalJSON(data []byte) error {
	var shorthand string
	if err := json.Unmarshal(data, &shorthand); err == nil {
		trimmed := strings.TrimSpace(shorthand)
		if trimmed == "" {
			return fmt.Errorf("empty go_desktop_ui_sinks shorthand")
		}
		if recv, method, ok := strings.Cut(trimmed, "."); ok {
			*r = goSinkRule{Kind: "selector", Receiver: recv, Method: method, ArgIndices: []int{0}}
			return nil
		}
		*r = goSinkRule{Kind: "func", Name: trimmed, ArgIndices: []int{0}}
		return nil
	}
	type rawRule goSinkRule
	var parsed rawRule
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	switch parsed.Kind {
	case "func":
		if strings.TrimSpace(parsed.Name) == "" {
			return fmt.Errorf("go_desktop_ui_sinks func rule missing name")
		}
	case "selector":
		if strings.TrimSpace(parsed.Method) == "" {
			return fmt.Errorf("go_desktop_ui_sinks selector rule missing method")
		}
	case "win32_proc":
		if len(parsed.ProcNames) == 0 {
			return fmt.Errorf("go_desktop_ui_sinks win32_proc rule missing proc_names")
		}
	default:
		return fmt.Errorf("unsupported go_desktop_ui_sinks kind %q", parsed.Kind)
	}
	*r = goSinkRule(parsed)
	return nil
}

type symbolExemption struct {
	File   string `json:"file"`
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
}

type jsLocaleMeta struct {
	ID                string   `json:"id"`
	Label             string   `json:"label"`
	HTMLLang          string   `json:"htmlLang"`
	Prefixes          []string `json:"prefixes"`
	ShowBrandSubtitle bool     `json:"showBrandSubtitle"`
}

var (
	guardCJKRe      = regexp.MustCompile(`[\x{3400}-\x{4dbf}\x{4e00}-\x{9fff}\x{f900}-\x{faff}\x{3000}-\x{303f}\x{ff00}-\x{ffef}]`)
	guardKeyRe      = regexp.MustCompile(`^(common|brand|web|quickinput|desktop|status|err)\.[a-z0-9_.]+$`)
	guardHTMLAttrRe = regexp.MustCompile(`data-i18n(?:-(?:placeholder|aria-label|title))?\s*=\s*["']([^"']+)["']`)
	guardJSKeyRe    = regexp.MustCompile("['\"`]((?:common|brand|web|quickinput|desktop|status|err)\\.[a-z0-9_.]+)['\"`]")
	guardEnglishRe  = regexp.MustCompile(`[A-Za-z]{2,}`)
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func loadGuardRules(t *testing.T) guardRules {
	t.Helper()
	raw, err := os.ReadFile("guard-rules.json")
	if err != nil {
		t.Fatalf("read guard-rules.json: %v", err)
	}
	var r guardRules
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("parse guard-rules.json: %v", err)
	}
	if r.Schema != 1 {
		t.Fatalf("unexpected guard-rules.json schema: %d", r.Schema)
	}
	if len(r.JSUISinks) == 0 || len(r.GoDesktopUISinks) == 0 {
		t.Fatalf("guard-rules.json must declare non-empty js_ui_sinks and go_desktop_ui_sinks")
	}
	return r
}

func extractParams(s string) string {
	matches := paramPattern.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var names []string
	for _, m := range matches {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func validateCatalogBundle(m Manifest, tables map[string]map[string]string) []string {
	var errs []string
	if m.Schema != 1 || len(m.Locales) == 0 {
		return []string{"invalid manifest schema or empty locales"}
	}
	seen := map[string]bool{}
	for _, loc := range m.Locales {
		if loc.ID == "" || loc.Label == "" || loc.HTMLLang == "" || len(loc.Prefixes) == 0 {
			errs = append(errs, fmt.Sprintf("incomplete locale metadata: %+v", loc))
		}
		if seen[loc.ID] {
			errs = append(errs, "duplicate locale ID: "+loc.ID)
		}
		seen[loc.ID] = true
	}
	if !seen[m.DefaultFallback] {
		errs = append(errs, "default_fallback not registered: "+m.DefaultFallback)
	}
	baseID := m.Locales[0].ID
	base := tables[baseID]
	if len(base) == 0 {
		return append(errs, "empty baseline catalog: "+baseID)
	}
	for _, loc := range m.Locales {
		cat := tables[loc.ID]
		if cat == nil {
			errs = append(errs, "missing catalog: "+loc.ID)
			continue
		}
		for k, baseVal := range base {
			val, ok := cat[k]
			if !ok {
				errs = append(errs, fmt.Sprintf("locale %s missing key %s", loc.ID, k))
				continue
			}
			if val == "" {
				errs = append(errs, fmt.Sprintf("locale %s empty value for %s", loc.ID, k))
			}
			if loc.DisallowCJK && guardCJKRe.MatchString(val) {
				errs = append(errs, fmt.Sprintf("locale %s (disallow_cjk) has CJK in %s: %q", loc.ID, k, val))
			}
			if p1, p2 := extractParams(baseVal), extractParams(val); p1 != p2 {
				errs = append(errs, fmt.Sprintf("locale %s placeholder mismatch in %s: {%s} vs {%s}", loc.ID, k, p1, p2))
			}
		}
		for k := range cat {
			if _, ok := base[k]; !ok {
				errs = append(errs, fmt.Sprintf("locale %s extra key %s", loc.ID, k))
			}
		}
	}
	return errs
}

func marshalJSJSON(v any, indent bool) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func renderExpectedJSModule(m Manifest, tables map[string]map[string]string, prefixes, exact []string) (string, error) {
	meta := make([]jsLocaleMeta, 0, len(m.Locales))
	for _, loc := range m.Locales {
		meta = append(meta, jsLocaleMeta{
			ID:                loc.ID,
			Label:             loc.Label,
			HTMLLang:          loc.HTMLLang,
			Prefixes:          loc.Prefixes,
			ShowBrandSubtitle: loc.ShowBrandSubtitle,
		})
	}
	var catBuf bytes.Buffer
	catBuf.WriteString("{\n")
	for idx, loc := range m.Locales {
		src := tables[loc.ID]
		var keys []string
		seen := make(map[string]bool)
		for _, k := range exact {
			if _, ok := src[k]; !ok || seen[k] || !strings.HasPrefix(k, "web.desktop_panel.") {
				return "", fmt.Errorf("invalid bootstrap key %q for %s", k, loc.ID)
			}
			seen[k] = true
			keys = append(keys, k)
		}
		for k := range src {
			for _, p := range prefixes {
				if strings.HasPrefix(k, p) {
					keys = append(keys, k)
					break
				}
			}
		}
		sort.Strings(keys)
		idJSON, _ := marshalJSJSON(loc.ID, false)
		catBuf.WriteString("  " + idJSON + ": {\n")
		for ki, k := range keys {
			kJSON, _ := marshalJSJSON(k, false)
			vJSON, _ := marshalJSJSON(src[k], false)
			comma := ","
			if ki == len(keys)-1 {
				comma = ""
			}
			catBuf.WriteString("    " + kJSON + ": " + vJSON + comma + "\n")
		}
		endComma := ","
		if idx == len(m.Locales)-1 {
			endComma = ""
		}
		catBuf.WriteString("  }" + endComma + "\n")
	}
	catBuf.WriteString("}")
	fbJSON, err := marshalJSJSON(m.DefaultFallback, false)
	if err != nil {
		return "", err
	}
	metaJSON, err := marshalJSJSON(meta, true)
	if err != nil {
		return "", err
	}
	return "// Code generated by scripts/sync-i18n.mjs; DO NOT EDIT.\n" +
		"export const defaultFallback = " + fbJSON + ";\n" +
		"export const locales = Object.freeze(" + metaJSON + ");\n" +
		"export const catalog = Object.freeze(" + catBuf.String() + ");\n", nil
}

func isExcludedRel(rel string, excluded []string) bool {
	for _, ex := range excluded {
		if rel == ex || strings.HasPrefix(rel, ex) {
			return true
		}
	}
	return false
}

func TestG1CatalogSymmetryAndGeneratedModules(t *testing.T) {
	loadBundle()
	if errs := validateCatalogBundle(manifestData, catalogData); len(errs) > 0 {
		t.Fatalf("G1 catalog validation failed:\n%s", strings.Join(errs, "\n"))
	}
	root := repoRootDir(t)
	if len(manifestData.DesktopPanelBootstrapKeys) == 0 {
		t.Fatal("missing bootstrap key list")
	}
	targets := []struct {
		rel             string
		prefixes, exact []string
	}{
		{"web/sharedweb/i18n-catalog.mjs", manifestData.WebPrefixes, nil},
		{"internal/quickinput/assets/i18n-catalog.mjs", manifestData.QuickInputPrefixes, nil},
		{"web/panel/desktop-panel-bootstrap-catalog.mjs", nil, manifestData.DesktopPanelBootstrapKeys},
	}
	for _, target := range targets {
		expected, err := renderExpectedJSModule(manifestData, catalogData, target.prefixes, target.exact)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(target.rel)))
		if err != nil {
			t.Fatalf("read %s: %v", target.rel, err)
		}
		if string(actual) != expected {
			t.Fatalf("%s is out of sync with internal/i18n/locales/*.json (run node ./scripts/sync-i18n.mjs)", target.rel)
		}
	}
}

func TestG1KanjiLocaleExtensionAllowedWhenDisallowCJKUnset(t *testing.T) {
	m := Manifest{
		Schema:          1,
		DefaultFallback: "en-US",
		Locales: []LocaleEntry{
			{ID: "en-US", Label: "English", HTMLLang: "en-US", Prefixes: []string{"en"}, DisallowCJK: true},
			{ID: "ja-JP", Label: "日本語", HTMLLang: "ja-JP", Prefixes: []string{"ja"}, DisallowCJK: false},
		},
	}
	tables := map[string]map[string]string{
		"en-US": {"web.topbar.settings": "Settings ({count})"},
		"ja-JP": {"web.topbar.settings": "設定 ({count})"},
	}
	if errs := validateCatalogBundle(m, tables); len(errs) > 0 {
		t.Fatalf("expected ja-JP Kanji catalog to pass G1, got: %v", errs)
	}
	if got, ok := MatchLocaleAgainst(m, "ja_JP.UTF-8"); !ok || got != "ja-JP" {
		t.Fatalf("expected ja-JP match without code edits, got %q %v", got, ok)
	}
	tables["en-US"]["web.topbar.settings"] = "Settings 设置 ({count})"
	if errs := validateCatalogBundle(m, tables); len(errs) == 0 {
		t.Fatal("expected disallow_cjk locale to reject residual CJK")
	}
}
