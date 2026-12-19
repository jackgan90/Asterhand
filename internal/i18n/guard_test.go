package i18n

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func stripJSCommentsForKeyScan(src string) string {
	var out strings.Builder
	for i := 0; i < len(src); {
		ch := src[i]
		if ch == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					out.WriteByte('\n')
				}
				i++
			}
			i += 2
			out.WriteByte(' ')
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote := ch
			out.WriteByte(ch)
			i++
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' && i+1 < len(src) {
					out.WriteByte(src[i])
					out.WriteByte(src[i+1])
					i += 2
					continue
				}
				out.WriteByte(src[i])
				i++
			}
			if i < len(src) {
				out.WriteByte(src[i])
				i++
			}
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

func scanJSKeyLiterals(rel, src string, allowedKeys, referenced map[string]bool) []string {
	var errs []string
	stripped := stripJSCommentsForKeyScan(src)
	for _, m := range guardJSKeyRe.FindAllStringSubmatch(stripped, -1) {
		referenced[m[1]] = true
		if !allowedKeys[m[1]] {
			errs = append(errs, fmt.Sprintf("%s: unknown i18n key literal %q", rel, m[1]))
		}
	}
	return errs
}

func filterKeysByPrefixes(all map[string]bool, prefixes []string) map[string]bool {
	out := map[string]bool{}
	for k := range all {
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				out[k] = true
				break
			}
		}
	}
	return out
}

func walkCheckedJSRefs(t *testing.T, root string, rules guardRules, allKeys, webKeys, quickKeys, referenced map[string]bool) []string {
	t.Helper()
	var errs []string
	for _, jsDir := range rules.JSCheckedDirs {
		dirPath := filepath.Join(root, filepath.FromSlash(jsDir))
		err := filepath.WalkDir(dirPath, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || (!strings.HasSuffix(d.Name(), ".js") && !strings.HasSuffix(d.Name(), ".mjs")) {
				return walkErr
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if isExcludedRel(rel, rules.ExcludedPaths) {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			allowed := allKeys
			if strings.HasPrefix(rel, "web/") {
				allowed = webKeys
			} else if strings.HasPrefix(rel, "internal/quickinput/") {
				allowed = quickKeys
			}
			errs = append(errs, scanJSKeyLiterals(rel, string(raw), allowed, referenced)...)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", jsDir, err)
		}
	}
	return errs
}

func TestG2AndG4FullStackGuardrails(t *testing.T) {
	loadBundle()
	rules := loadGuardRules(t)
	root := repoRootDir(t)
	validKeys := map[string]bool{}
	for k := range catalogData[manifestData.DefaultFallback] {
		validKeys[k] = true
	}
	webKeys := filterKeysByPrefixes(validKeys, manifestData.WebPrefixes)
	quickKeys := filterKeysByPrefixes(validKeys, manifestData.QuickInputPrefixes)
	exemptByFile := map[string]map[string]bool{}
	for _, ex := range rules.GoSymbolExempts {
		if ex.Reason == "" {
			t.Fatalf("go_symbol_exemptions entry %s:%s missing reason", ex.File, ex.Symbol)
		}
		if exemptByFile[ex.File] == nil {
			exemptByFile[ex.File] = map[string]bool{}
		}
		exemptByFile[ex.File][ex.Symbol] = true
	}

	referenced := map[string]bool{}
	var allErrs []string

	for _, dirRel := range rules.GoCheckedDirs {
		dirPath := filepath.Join(root, filepath.FromSlash(dirRel))
		err := filepath.WalkDir(dirPath, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return walkErr
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if isExcludedRel(rel, rules.ExcludedPaths) {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			errs, refs := checkGoFileAST(rel, src, exemptByFile[rel], validKeys, rules.GoDesktopUISinks)
			allErrs = append(allErrs, errs...)
			for k := range refs {
				referenced[k] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dirRel, err)
		}
	}

	for _, htmlRel := range rules.HTMLCheckedFiles {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(htmlRel)))
		if err != nil {
			t.Fatalf("read %s: %v", htmlRel, err)
		}
		allowed := quickKeys
		if strings.HasPrefix(htmlRel, "web/") {
			allowed = webKeys
		}
		for _, m := range guardHTMLAttrRe.FindAllStringSubmatch(string(raw), -1) {
			referenced[m[1]] = true
			if !allowed[m[1]] {
				allErrs = append(allErrs, fmt.Sprintf("%s: unknown i18n key %q", htmlRel, m[1]))
			}
		}
	}

	allErrs = append(allErrs, walkCheckedJSRefs(t, root, rules, validKeys, webKeys, quickKeys, referenced)...)

	var deadKeys []string
	for k := range validKeys {
		if !referenced[k] {
			deadKeys = append(deadKeys, k)
		}
	}
	sort.Strings(deadKeys)
	for _, k := range deadKeys {
		allErrs = append(allErrs, "unused dead catalog key: "+k)
	}
	if len(allErrs) > 0 {
		t.Fatalf("i18n static guardrails failed (%d issues):\n%s", len(allErrs), strings.Join(allErrs, "\n"))
	}
}
