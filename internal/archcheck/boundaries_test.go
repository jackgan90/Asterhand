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
// Keys are module-relative package paths (without modulePrefix); values accept
// exact module-relative paths or "<prefix>/*" subtree wildcards.
var allowedInternalImports = map[string][]string{
	"cmd/asterhand-management-host": {"internal/managementhost"},
	"internal/activation":           {"internal/platform/winfs"},
	"internal/managementipc":        nil,
	"web/sharedassets":              nil,
	"web/sharedweb":                 nil,
	"internal/inputassets":          {"internal/quickinput/assets", "web/sharedassets"},
	"internal/platform/filedialog":  {"internal/platform/wincom", "internal/i18n"},

	// Pure leaf packages: zero internal dependencies.
	"internal/buildinfo":                nil,
	"internal/notifications/wire":       nil,
	"internal/quickinput/assets":        nil,
	"internal/operations":               nil,
	"internal/model":                    nil,
	"internal/i18n":                     nil,
	"internal/roleidentity":             nil,
	"internal/executor/workspaceplugin": nil,
	"internal/automation/core":          nil,
	"internal/mediadecoder":             nil,
	"internal/platform/privatedirs":     nil,
	"internal/platform/winfs":           nil,
	"internal/platform/winacl":          nil,
	"internal/platform/wincom":          nil,
	"internal/platform/commandtext":     nil,

	// Foundational packages: only internal/i18n allowed.
	"internal/hotkey":                {"internal/i18n"},
	"internal/platform/bundleverify": {"internal/i18n"},
	"internal/platform/userprocess":  {"internal/i18n"},
	"internal/platform/shellopen":    {"internal/i18n"},

	// Isolated media decoder subprocess entrypoint: only internal/mediadecoder allowed.
	"cmd/asterhand-media-decoder": {
		"internal/mediadecoder",
	},

	// Platform text codec: only i18n and embedded encoding tables.
	"internal/platform/textcodec": {
		"internal/i18n",
		"internal/platform/textcodec/encodingdata",
	},

	// Platform sandbox: only platform subpackages and i18n (zero domain/devnodes deps).
	"internal/platform/sandbox": {
		"internal/platform/*",
		"internal/i18n",
	},

	// Workspace shared contract: only platform sandbox types directly.
	"internal/workspace/contract": {
		"internal/platform/sandbox",
	},

	// Developer tooling: locked strictly to the exact packages hashed by scripts/local-dev-tool.ps1.
	"internal/devtool": {
		"internal/buildinfo",
		"internal/platform/bundleverify",
		"internal/platform/winfs",
		"internal/platform/wincom",
	},
	"cmd/asterhand-dev": {
		"internal/buildinfo",
		"internal/devtool",
		"internal/platform/winfs",
		"internal/platform/wincom",
	},
}

// allowedInternalDeps locks transitive internal dependencies for foundational packages.
// Keys are module-relative package paths (without modulePrefix); values accept
// exact module-relative paths or "<prefix>/*" subtree wildcards.
var allowedInternalDeps = map[string][]string{
	"internal/activation":          {"internal/platform/winfs"},
	"internal/managementipc":       nil,
	"web/sharedassets":             nil,
	"web/sharedweb":                nil,
	"internal/inputassets":         {"internal/quickinput/assets", "web/sharedassets"},
	"internal/platform/filedialog": {"internal/platform/wincom", "internal/i18n"},

	// Pure leaf packages: zero internal dependencies.
	"internal/buildinfo":                nil,
	"internal/notifications/wire":       nil,
	"internal/quickinput/assets":        nil,
	"internal/operations":               nil,
	"internal/model":                    nil,
	"internal/i18n":                     nil,
	"internal/roleidentity":             nil,
	"internal/executor/workspaceplugin": nil,
	"internal/automation/core":          nil,
	"internal/mediadecoder":             nil,
	"internal/platform/privatedirs":     nil,
	"internal/platform/winfs":           nil,
	"internal/platform/winacl":          nil,
	"internal/platform/wincom":          nil,
	"internal/platform/commandtext":     nil,

	// Foundational packages: only internal/i18n allowed.
	"internal/hotkey":                {"internal/i18n"},
	"internal/platform/bundleverify": {"internal/i18n"},
	"internal/platform/userprocess":  {"internal/i18n"},
	"internal/platform/shellopen":    {"internal/i18n"},

	// Isolated media decoder subprocess entrypoint: only internal/mediadecoder allowed.
	"cmd/asterhand-media-decoder": {
		"internal/mediadecoder",
	},

	// Platform text codec: only i18n and embedded encoding tables.
	"internal/platform/textcodec": {
		"internal/i18n",
		"internal/platform/textcodec/encodingdata",
	},

	// Platform sandbox: only platform subpackages and i18n (zero domain/devnodes deps).
	"internal/platform/sandbox": {
		"internal/platform/*",
		"internal/i18n",
	},

	// Workspace shared contract: only platform subpackages and i18n transitively.
	"internal/workspace/contract": {
		"internal/platform/*",
		"internal/i18n",
	},

	// Developer tooling: locked transitively to the exact packages hashed by scripts/local-dev-tool.ps1.
	"internal/devtool": {
		"internal/buildinfo",
		"internal/i18n",
		"internal/platform/bundleverify",
		"internal/platform/winfs",
		"internal/platform/wincom",
	},
	"cmd/asterhand-dev": {
		"internal/buildinfo",
		"internal/devtool",
		"internal/i18n",
		"internal/platform/bundleverify",
		"internal/platform/winfs",
		"internal/platform/wincom",
	},
}

// windowsOnlyPackages only contain *_windows.go files, so go list omits them on
// non-Windows hosts while Windows builds must always include and verify them.
var windowsOnlyPackages = map[string]bool{
	"internal/platform/userprocess": true,
}

type forbiddenDepRule struct {
	name              string
	sources           []string
	forbiddenSubtrees []string
	forbiddenExact    []string
}

// forbiddenDeps enforces layer isolation by banning direct or transitive
// dependencies (both module-internal and third-party) from source packages onto
// forbidden package subtrees or exact package paths.
var forbiddenDeps = []forbiddenDepRule{
	{
		name:           "webview-core-no-static-assets",
		sources:        []string{"internal/webviewhost"},
		forbiddenExact: []string{"web"},
		forbiddenSubtrees: []string{
			"internal/quickinput/assets", "internal/inputassets",
			"web/sharedassets", "web/sharedweb", "web/panel",
		},
	},
	{
		name:    "management-host-no-input-or-panel",
		sources: []string{"cmd/asterhand-management-host", "internal/managementhost"},
		forbiddenSubtrees: []string{
			"internal/inputhost", "internal/inputassets", "internal/quickinput/hostipc",
			"internal/quickinput/assets", "internal/capture", "internal/recording",
			"internal/logwindow", "internal/noticehost", "web/panel", "internal/management",
		},
	},
	{
		name: "input-host-no-management-or-panel",
		sources: []string{
			"cmd/asterhand-input-host", "internal/inputhost", "internal/capture",
			"internal/logwindow", "internal/noticehost",
		},
		forbiddenExact: []string{"web"},
		forbiddenSubtrees: []string{
			"web/sharedweb", "web/panel", "internal/management",
			"internal/managementhost", "internal/managementipc",
		},
	},
	{
		name:           "non-ui-packages-no-ui-or-web-stack",
		forbiddenExact: []string{"web"},
		sources: []string{
			"internal/desktop",
			"internal/launch",
			"internal/config",
			"internal/automation",
			"internal/automation/workerblock",
			"internal/workers",
			"internal/harnesses",
			"internal/contexts",
			"internal/roles",
			"internal/workspace",
			"internal/workspace/contract",
			"internal/workspace/exec",
			"internal/workspace/media",
			"internal/workspace/platformbridge",
			"internal/workspace/transport",
			"internal/workspace/web",
			"cmd/asterhand-launcher",
			"cmd/asterhand-cli",
			"cmd/asterhand-mcp",
			"internal/devtool",
			"cmd/asterhand-dev",
			"internal/mediadecoder",
			"cmd/asterhand-media-decoder",
		},
		forbiddenSubtrees: []string{
			"internal/quickinput",
			"internal/quickinput/hdr",
			"internal/webviewhost",
			"internal/inputhost",
			"internal/capture",
			"internal/recording",
			"internal/logwindow",
			"internal/noticehost",
			"internal/filepicker",
			"web/sharedassets", "web/sharedweb", "web/panel", "internal/inputassets",
			"internal/management", "internal/managementhost", "internal/managementipc",
			"github.com/wailsapp/go-webview2",
		},
	},
	{
		name: "no-professional-texture-decoders-outside-media-decoder",
		sources: []string{
			"cmd/asterhand",
			"internal/chatmedia",
			"cmd/asterhand-cli",
			"cmd/asterhand-mcp",
			"cmd/asterhand-launcher",
			"cmd/asterhand-input-host",
			"cmd/asterhand-management-host",
			"cmd/asterhand-dev",
		},
		forbiddenSubtrees: []string{
			"github.com/kaiser-chris/dds-go",
			"github.com/mrjoshuak/go-openexr",
			"github.com/mrjoshuak/go-jpeg2000",
			"internal/mediadecoder",
		},
	},
	{
		name: "input-host-and-desktop-core-no-parent-business-layers",
		sources: []string{
			"cmd/asterhand-management-host",
			"internal/managementhost",
			"cmd/asterhand-input-host",
			"internal/inputhost",
			"internal/webviewhost",
			"internal/quickinput/hostipc",
			"internal/capture",
			"internal/recording",
			"internal/logwindow",
			"internal/noticehost",
		},
		forbiddenExact: []string{
			"internal/localcommands",
			"internal/notifications",
			"internal/quickinput",
			"internal/conversation",
		},
		forbiddenSubtrees: []string{
			"internal/config",
			"internal/devnodes",
			"internal/llm",
			"internal/roleidentity",
			"internal/hotkey",
			"internal/app",
			"internal/desktop",
			"internal/launch",
			"internal/store",
			"internal/peer",
			"internal/roles",
			"internal/executor",
			"internal/workspace",
			"internal/workers",
			"internal/harnesses",
			"internal/contexts",
			"internal/automation",
			"internal/automation/core",
			"internal/operations",
		},
	},
	{
		name: "thin-entrypoints-and-backend-domains-no-heavy-layers",
		sources: []string{
			"cmd/asterhand-cli",
			"cmd/asterhand-mcp",
			"cmd/asterhand-launcher",
			"internal/automation/workerblock",
			"internal/workers",
			"internal/harnesses",
			"internal/contexts",
		},
		forbiddenExact: []string{
			"internal/automation",
		},
		forbiddenSubtrees: []string{
			"internal/desktop",
			"internal/workspace",
			"internal/platform/sandbox",
			"internal/localcommands",
		},
	},
	{
		name: "automation-and-launch-no-desktop",
		sources: []string{
			"internal/automation",
			"internal/launch",
		},
		forbiddenSubtrees: []string{
			"internal/desktop",
		},
	},
	{
		name: "roles-domain-no-desktop-or-top-automation",
		sources: []string{
			"internal/roles",
		},
		forbiddenExact: []string{
			"internal/automation",
		},
		forbiddenSubtrees: []string{
			"internal/desktop",
		},
	},
	{
		name: "config-no-executor",
		sources: []string{
			"internal/config",
		},
		forbiddenSubtrees: []string{
			"internal/executor",
		},
	},
	{
		name: "workspace-subpackages-no-parent-or-upper-layers",
		sources: []string{
			"internal/workspace/contract",
			"internal/workspace/exec",
			"internal/workspace/media",
			"internal/workspace/platformbridge",
			"internal/workspace/transport",
			"internal/workspace/web",
		},
		forbiddenExact: []string{
			"internal/workspace",
			"internal/executor",
		},
		forbiddenSubtrees: []string{
			"internal/quickinput",
			"internal/quickinput/hdr",
			"internal/webviewhost",
			"internal/inputhost",
			"internal/capture",
			"internal/recording",
			"internal/logwindow",
			"internal/noticehost",
			"internal/filepicker",
			"web",
			"github.com/wailsapp/go-webview2",
			"internal/desktop",
			"internal/app",
		},
	},
	{
		name: "workspace-web-no-siblings",
		sources: []string{
			"internal/workspace/web",
		},
		forbiddenSubtrees: []string{
			"internal/workspace/exec",
			"internal/workspace/media",
			"internal/workspace/platformbridge",
			"internal/workspace/transport",
		},
	},
	{
		name: "workspace-exec-no-siblings",
		sources: []string{
			"internal/workspace/exec",
		},
		forbiddenSubtrees: []string{
			"internal/workspace/web",
			"internal/workspace/media",
			"internal/workspace/platformbridge",
			"internal/workspace/transport",
		},
	},
	{
		name: "workspace-media-no-siblings",
		sources: []string{
			"internal/workspace/media",
		},
		forbiddenSubtrees: []string{
			"internal/workspace/web",
			"internal/workspace/exec",
			"internal/workspace/platformbridge",
			"internal/workspace/transport",
		},
	},
	{
		name: "workspace-platformbridge-no-siblings",
		sources: []string{
			"internal/workspace/platformbridge",
		},
		forbiddenSubtrees: []string{
			"internal/workspace/web",
			"internal/workspace/exec",
			"internal/workspace/media",
			"internal/workspace/transport",
		},
	},
	{
		name: "workspace-transport-no-siblings",
		sources: []string{
			"internal/workspace/transport",
		},
		forbiddenSubtrees: []string{
			"internal/workspace/web",
			"internal/workspace/exec",
			"internal/workspace/media",
			"internal/workspace/platformbridge",
		},
	},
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

	if violations := checkForbiddenDeps(packages, forbiddenDeps); len(violations) > 0 {
		t.Errorf("forbidden dependency boundary violations:\n%s", strings.Join(violations, "\n"))
	}
}

func TestBoundaryEvaluators(t *testing.T) {
	graph := map[string]listedPackage{
		"internal/leaf": {
			ImportPath: modulePrefix + "internal/leaf",
			Imports:    []string{"fmt", modulePrefix + "internal/allowed", modulePrefix + "internal/disallowed"},
			Deps:       []string{"fmt", modulePrefix + "internal/allowed", modulePrefix + "internal/disallowed", modulePrefix + "internal/transitive"},
		},
		"internal/platform/sandbox": {
			ImportPath: modulePrefix + "internal/platform/sandbox",
			Imports:    []string{modulePrefix + "internal/platform/privatedirs", modulePrefix + "internal/devnodes"},
			Deps:       []string{modulePrefix + "internal/i18n", modulePrefix + "internal/platform/privatedirs", modulePrefix + "internal/platform/textcodec/encodingdata", modulePrefix + "internal/devnodes"},
		},
		"cmd/tool": {
			ImportPath: modulePrefix + "cmd/tool",
			Imports:    []string{modulePrefix + "internal/automation/core", modulePrefix + "internal/mid"},
			Deps: []string{
				modulePrefix + "internal/automation/core",
				modulePrefix + "internal/automation/workerblock",
				modulePrefix + "internal/mid",
				modulePrefix + "internal/quickinput/hostipc",
				modulePrefix + "web",
				"github.com/wailsapp/go-webview2/webviewloader",
			},
		},
		"cmd/bad": {
			ImportPath: modulePrefix + "cmd/bad",
			Imports:    []string{modulePrefix + "internal/automation"},
			Deps:       []string{modulePrefix + "internal/automation", modulePrefix + "internal/automation/core"},
		},
	}

	importViolations := checkAllowedInternal(
		graph,
		map[string][]string{
			"internal/leaf":             {"internal/allowed"},
			"internal/platform/sandbox": {"internal/platform/*", "internal/i18n"},
			"internal/missing":          nil,
		},
		func(p listedPackage) []string { return p.Imports },
		"direct import",
	)
	if len(importViolations) != 3 {
		t.Fatalf("expected 3 direct import violations (leaf disallowed + sandbox devnodes + missing), got %d: %v", len(importViolations), importViolations)
	}

	depViolations := checkAllowedInternal(
		graph,
		map[string][]string{
			"internal/leaf":             {"internal/allowed"},
			"internal/platform/sandbox": {"internal/platform/*", "internal/i18n"},
		},
		func(p listedPackage) []string { return p.Deps },
		"transitive dep",
	)
	if len(depViolations) != 3 {
		t.Fatalf("expected 3 transitive dep violations (2 leaf + 1 sandbox devnodes), got %d: %v", len(depViolations), depViolations)
	}

	forbiddenViolations := checkForbiddenDeps(graph, []forbiddenDepRule{
		{
			name:              "no-ui",
			sources:           []string{"cmd/tool"},
			forbiddenSubtrees: []string{"internal/quickinput", "web", "github.com/wailsapp/go-webview2"},
		},
		{
			name:           "no-top-automation",
			sources:        []string{"cmd/tool", "cmd/bad"},
			forbiddenExact: []string{"internal/automation"},
		},
	})
	if len(forbiddenViolations) != 4 {
		t.Fatalf("expected 4 forbidden dep violations (quickinput subtree + web + go-webview2 + cmd/bad exact automation), got %d: %v", len(forbiddenViolations), forbiddenViolations)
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
			if windowsOnlyPackages[pkgPath] && runtime.GOOS != "windows" {
				continue
			}
			violations = append(violations, fmt.Sprintf("%s: package not found in production dependency graph", pkgPath))
			continue
		}
		for _, dep := range internalPackages(extract(pkg)) {
			if !matchesAnyAllowed(dep, rules[pkgPath]) {
				violations = append(violations, fmt.Sprintf("%s: disallowed %s %q (allowed: %v)", pkgPath, kind, dep, rules[pkgPath]))
			}
		}
	}
	return violations
}

func checkForbiddenDeps(packages map[string]listedPackage, rules []forbiddenDepRule) []string {
	var violations []string
	for _, rule := range rules {
		for _, src := range rule.sources {
			pkg, ok := packages[src]
			if !ok {
				if windowsOnlyPackages[src] && runtime.GOOS != "windows" {
					continue
				}
				violations = append(violations, fmt.Sprintf("[%s] %s: package not found in production dependency graph", rule.name, src))
				continue
			}
			direct := make(map[string]struct{})
			for _, dep := range normalizedPackages(pkg.Imports) {
				direct[dep] = struct{}{}
				if matchesForbidden(dep, rule) {
					violations = append(violations, fmt.Sprintf("[%s] %s: forbidden direct import %q", rule.name, src, dep))
				}
			}
			for _, dep := range normalizedPackages(pkg.Deps) {
				if _, alreadyReported := direct[dep]; alreadyReported {
					continue
				}
				if matchesForbidden(dep, rule) {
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

func normalizedPackages(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if rel, ok := toInternalPackage(p); ok {
			out = append(out, rel)
		} else {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func matchesAnyAllowed(dep string, allowed []string) bool {
	for _, pattern := range allowed {
		if prefix, ok := strings.CutSuffix(pattern, "/*"); ok {
			if strings.HasPrefix(dep, prefix+"/") {
				return true
			}
			continue
		}
		if dep == pattern {
			return true
		}
	}
	return false
}

func matchesForbidden(pkg string, rule forbiddenDepRule) bool {
	if slices.Contains(rule.forbiddenExact, pkg) {
		return true
	}
	return matchesAnySubtree(pkg, rule.forbiddenSubtrees)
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
