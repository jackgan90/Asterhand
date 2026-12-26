package archcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	modulePath   = "github.com/jackgan90/Asterhand"
	modulePrefix = modulePath + "/"
)

// allowedInternalImports locks direct internal imports for foundational packages.
// Keys and values are module-relative package paths (without modulePrefix).
var allowedInternalImports = map[string][]string{
	"internal/operations": nil,
	"internal/model":      nil,
	"internal/i18n":       nil,
	"internal/platform/textcodec": {
		"internal/i18n",
		"internal/platform/textcodec/encodingdata",
	},
}

// allowedInternalDeps locks transitive internal dependencies for foundational packages.
// Keys and values are module-relative package paths (without modulePrefix).
var allowedInternalDeps = map[string][]string{
	"internal/operations": nil,
	"internal/model":      nil,
	"internal/i18n":       nil,
	"internal/platform/textcodec": {
		"internal/i18n",
		"internal/platform/textcodec/encodingdata",
	},
}

type forbiddenDepRule struct {
	name      string
	sources   []string
	forbidden []string
}

// forbiddenInternalDeps enforces layer isolation by banning direct or transitive
// internal dependencies from source packages onto forbidden package subtrees.
var forbiddenInternalDeps = []forbiddenDepRule{
	// Wave 2 (enable once CLI/MCP/launcher and domain packages decouple from UI):
	// {
	// 	name: "non-ui-entrypoints-and-domains-no-ui-deps",
	// 	sources: []string{
	// 		"cmd/asterhand-cli",
	// 		"cmd/asterhand-mcp",
	// 		"cmd/asterhand-launcher",
	// 		"internal/workers",
	// 		"internal/harnesses",
	// 		"internal/contexts",
	// 	},
	// 	forbidden: []string{
	// 		"internal/quickinput",
	// 		"internal/desktop",
	// 		"web",
	// 	},
	// },
}

type listedPackage struct {
	ImportPath string   `json:"ImportPath"`
	ForTest    string   `json:"ForTest"`
	Imports    []string `json:"Imports"`
	Deps       []string `json:"Deps"`
}

func TestArchitectureBoundaries(t *testing.T) {
	packages := loadProductionDependencyGraph(t)

	if violations := checkAllowedInternal(packages, allowedInternalImports, func(p listedPackage) []string { return p.Imports }, "direct import"); len(violations) > 0 {
		t.Errorf("direct internal import boundary violations:\n%s", strings.Join(violations, "\n"))
	}

	if violations := checkAllowedInternal(packages, allowedInternalDeps, func(p listedPackage) []string { return p.Deps }, "transitive dep"); len(violations) > 0 {
		t.Errorf("transitive internal dependency boundary violations:\n%s", strings.Join(violations, "\n"))
	}

	if violations := checkForbiddenInternal(packages, forbiddenInternalDeps); len(violations) > 0 {
		t.Errorf("forbidden internal dependency boundary violations:\n%s", strings.Join(violations, "\n"))
	}
}

func TestBoundaryEvaluators(t *testing.T) {
	graph := map[string]listedPackage{
		"internal/leaf": {
			ImportPath: modulePrefix + "internal/leaf",
			Imports:    []string{"fmt", modulePrefix + "internal/allowed", modulePrefix + "internal/disallowed"},
			Deps:       []string{"fmt", modulePrefix + "internal/allowed", modulePrefix + "internal/disallowed", modulePrefix + "internal/transitive"},
		},
		"cmd/tool": {
			ImportPath: modulePrefix + "cmd/tool",
			Imports:    []string{modulePrefix + "internal/mid"},
			Deps:       []string{modulePrefix + "internal/mid", modulePrefix + "internal/quickinput/hostipc", modulePrefix + "web"},
		},
	}

	importViolations := checkAllowedInternal(
		graph,
		map[string][]string{
			"internal/leaf":    {"internal/allowed"},
			"internal/missing": nil,
		},
		func(p listedPackage) []string { return p.Imports },
		"direct import",
	)
	if len(importViolations) != 2 {
		t.Fatalf("expected 2 direct import violations (1 disallowed + 1 missing), got %d: %v", len(importViolations), importViolations)
	}

	depViolations := checkAllowedInternal(
		graph,
		map[string][]string{"internal/leaf": {"internal/allowed"}},
		func(p listedPackage) []string { return p.Deps },
		"transitive dep",
	)
	if len(depViolations) != 2 {
		t.Fatalf("expected 2 transitive dep violations, got %d: %v", len(depViolations), depViolations)
	}

	forbiddenViolations := checkForbiddenInternal(graph, []forbiddenDepRule{
		{
			name:      "no-ui",
			sources:   []string{"cmd/tool"},
			forbidden: []string{"internal/quickinput", "web"},
		},
	})
	if len(forbiddenViolations) != 2 {
		t.Fatalf("expected 2 forbidden dep violations (subtree + exact), got %d: %v", len(forbiddenViolations), forbiddenViolations)
	}
}

func loadProductionDependencyGraph(t *testing.T) map[string]listedPackage {
	t.Helper()

	repoRoot := findRepoRoot(t)
	cmd := exec.Command(resolveGoBinary(), "list", "-deps", "-json", "./...")
	cmd.Dir = repoRoot

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list -deps -json ./... failed: %v\nstderr:\n%s", err, stderr.String())
	}

	packages := make(map[string]listedPackage)
	dec := json.NewDecoder(&stdout)
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decode go list json stream: %v", err)
		}
		if pkg.ForTest != "" {
			continue
		}
		if rel, ok := toInternalPackage(pkg.ImportPath); ok {
			packages[rel] = pkg
		}
	}
	if len(packages) == 0 {
		t.Fatalf("go list -deps -json ./... returned zero module packages under %s", modulePath)
	}
	return packages
}

func checkAllowedInternal(
	packages map[string]listedPackage,
	rules map[string][]string,
	extract func(listedPackage) []string,
	kind string,
) []string {
	var violations []string
	targets := sortedKeys(rules)
	for _, pkgPath := range targets {
		pkg, ok := packages[pkgPath]
		if !ok {
			violations = append(violations, fmt.Sprintf("%s: package not found in production dependency graph", pkgPath))
			continue
		}
		allowed := make(map[string]struct{}, len(rules[pkgPath]))
		for _, dep := range rules[pkgPath] {
			allowed[dep] = struct{}{}
		}
		for _, dep := range internalPackages(extract(pkg)) {
			if _, ok := allowed[dep]; !ok {
				violations = append(violations, fmt.Sprintf("%s: disallowed %s %q (allowed: %v)", pkgPath, kind, dep, rules[pkgPath]))
			}
		}
	}
	return violations
}

func checkForbiddenInternal(packages map[string]listedPackage, rules []forbiddenDepRule) []string {
	var violations []string
	for _, rule := range rules {
		for _, src := range rule.sources {
			pkg, ok := packages[src]
			if !ok {
				violations = append(violations, fmt.Sprintf("[%s] %s: package not found in production dependency graph", rule.name, src))
				continue
			}
			direct := make(map[string]struct{})
			for _, dep := range internalPackages(pkg.Imports) {
				direct[dep] = struct{}{}
				if matchesAnySubtree(dep, rule.forbidden) {
					violations = append(violations, fmt.Sprintf("[%s] %s: forbidden direct import %q", rule.name, src, dep))
				}
			}
			for _, dep := range internalPackages(pkg.Deps) {
				if _, alreadyReported := direct[dep]; alreadyReported {
					continue
				}
				if matchesAnySubtree(dep, rule.forbidden) {
					violations = append(violations, fmt.Sprintf("[%s] %s: forbidden transitive dep %q", rule.name, src, dep))
				}
			}
		}
	}
	return violations
}

func toInternalPackage(importPath string) (string, bool) {
	if importPath == modulePath {
		return ".", true
	}
	if strings.HasPrefix(importPath, modulePrefix) {
		return strings.TrimPrefix(importPath, modulePrefix), true
	}
	return "", false
}

func internalPackages(paths []string) []string {
	var out []string
	for _, p := range paths {
		if rel, ok := toInternalPackage(p); ok {
			out = append(out, rel)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func matchesAnySubtree(pkg string, forbidden []string) bool {
	for _, target := range forbidden {
		if pkg == target || strings.HasPrefix(pkg, target+"/") {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("resolve working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", dir)
		}
		dir = parent
	}
}

func resolveGoBinary() string {
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	if goroot := os.Getenv("GOROOT"); goroot != "" {
		candidate := filepath.Join(goroot, "bin", exe)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "go"
}
