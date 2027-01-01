// Package webmodules checks the static native-module closure of embedded pages.
package webmodules

import (
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var scripts = regexp.MustCompile(`<script\s+type="module"\s+src="([^"]+)"`)

// Match declarations, not prose such as `from "extension"` in vendor comments.
// Static declarations in our modules begin on their own line; dynamic imports
// are exercised by native runtime tests rather than this static closure check.
var imports = regexp.MustCompile(`(?m)^[\t ]*(?:import\s+(?:[^;"']*?\bfrom\s*)?|export\s+(?:\*|\{[^}]*\})\s*from\s*)["']([^"']+)["']`)

// Closure starts at the actual HTML entry and follows every static import.
// The project uses native static imports only, with no bundler or bare imports.
func Closure(t *testing.T, files fs.FS, entry string) []string {
	return ClosureWithAliases(t, files, entry, nil)
}

// ClosureWithAliases permits only explicitly supplied embedded resource aliases.
// Relative paths may cross directories within files, never leave its root.
func ClosureWithAliases(t *testing.T, files fs.FS, entry string, aliases map[string]string) []string {
	t.Helper()
	html, err := fs.ReadFile(files, entry)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		data, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatalf("module %s: %v", name, err)
		}
		for _, match := range imports.FindAllSubmatch(data, -1) {
			specifier := string(match[1])
			if target, ok := aliases[specifier]; ok {
				visit(target)
				continue
			}
			target, ok := modulePath(name, specifier)
			if !ok {
				t.Fatalf("module %s has nonlocal dependency %q", name, specifier)
			}
			visit(target)
		}
	}
	for _, match := range scripts.FindAllSubmatch(html, -1) {
		script := string(match[1])
		if strings.HasPrefix(script, "/") {
			script = strings.TrimPrefix(script, "/")
		} else {
			script = path.Join(path.Dir(entry), script)
		}
		if !fs.ValidPath(script) || strings.ContainsAny(script, "\\:#?%") {
			t.Fatalf("page %s has nonlocal script %q", entry, match[1])
		}
		visit(script)
	}
	if len(seen) == 0 {
		t.Fatal("no native module entry found")
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Resolve exactly as native ES modules do, but never normalize a path that
// leaves the embedded root back into the origin.
func modulePath(importer, specifier string) (string, bool) {
	if !strings.HasPrefix(specifier, "./") && !strings.HasPrefix(specifier, "../") {
		return "", false
	}
	name := path.Join(path.Dir(importer), specifier)
	return name, fs.ValidPath(name) && name != "." && !strings.ContainsAny(specifier, "\\:#?%")
}
