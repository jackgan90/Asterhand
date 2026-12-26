package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/devtool"
)

func runCache(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return &usageError{msg: "usage: asterhand-dev cache <subcommand> [flags]"}
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "resolve-dir":
		return runCacheResolveDir(rest, stdout, stderr)
	case "assert-separate":
		return runCacheAssertSeparate(rest, stdout, stderr)
	case "assert-subpath":
		return runCacheAssertSubpath(rest, stdout, stderr)
	case "check-no-reparse":
		return runCacheCheckNoReparse(rest, stdout, stderr)
	case "remove-tree":
		return runCacheRemoveTree(rest, stdout, stderr)
	case "copy-tree":
		return runCacheCopyTree(rest, stdout, stderr)
	case "move-dir":
		return runCacheMoveDir(rest, stdout, stderr)
	case "write-record":
		return runCacheWriteRecord(rest, stdin, stdout, stderr)
	case "verify-digests":
		return runCacheVerifyDigests(rest, stdin, stdout, stderr)
	case "app-receipt":
		return runCacheAppReceipt(rest, stdout, stderr)
	case "app-find":
		return runCacheAppFind(rest, stdout, stderr)
	case "app-save":
		return runCacheAppSave(rest, stdout, stderr)
	case "app-index":
		return runCacheAppIndex(rest, stdout, stderr)
	case "legacy-roots":
		return runCacheLegacyRoots(rest, stdout, stderr)
	case "go-test-version":
		return runCacheGoTestVersion(rest, stdout, stderr)
	case "go-find":
		return runCacheGoFind(rest, stdout, stderr)
	case "go-write-receipt":
		return runCacheGoWriteReceipt(rest, stdout, stderr)
	case "go-import-legacy":
		return runCacheGoImportLegacy(rest, stdout, stderr)
	case "go-import-cache":
		return runCacheGoImportCache(rest, stdout, stderr)
	default:
		return &usageError{msg: fmt.Sprintf("unknown cache subcommand %q", sub)}
	}
}

func runCacheResolveDir(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache resolve-dir", stderr)
	explicit := fs.String("explicit", "", "explicit cache directory override")
	explicitSpec := fs.Bool("explicit-specified", false, "mark explicit cache dir as supplied even when empty")
	envDir := fs.String("env-dir", "", "environment cache directory override")
	visited, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	res, err := devtool.ResolveCacheDir(devtool.ResolveCacheDirOptions{
		Explicit:          *explicit,
		ExplicitSpecified: *explicitSpec || visited["explicit"],
		EnvDir:            *envDir,
		EnvDirSpecified:   visited["env-dir"],
	})
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}

func runCacheAssertSeparate(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache assert-separate", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	repo := fs.String("repo", "", "repository directory")
	installDir := fs.String("install", "", "installation directory")
	dataDir := fs.String("data", "", "optional data directory")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("repo", *repo); err != nil {
		return err
	}
	if err := requireNonEmpty("install", *installDir); err != nil {
		return err
	}
	if err := devtool.AssertCacheSeparate(*workspace, *repo, *installDir, *dataDir); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]bool{"ok": true})
}

func runCacheAssertSubpath(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache assert-subpath", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	rel := fs.String("rel", "", "relative subpath inside workspace")
	kind := fs.String("kind", string(devtool.KindAny), "expected leaf kind: Any, Directory, or File")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("rel", *rel); err != nil {
		return err
	}
	resolved, err := devtool.AssertCacheSubpath(*workspace, *rel, devtool.SubpathKind(*kind))
	if err != nil {
		return err
	}
	return writeJSON(stdout, map[string]string{"path": resolved})
}

func runCacheCheckNoReparse(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache check-no-reparse", stderr)
	path := fs.String("path", "", "path to inspect for reparse segments")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("path", *path); err != nil {
		return err
	}
	abs, err := filepath.Abs(*path)
	if err != nil {
		return err
	}
	clean := devtool.TrimPathEnd(filepath.Clean(abs))
	if err := devtool.AssertNoReparseSegments(clean); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{"ok": true, "path": clean})
}

func runCacheRemoveTree(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache remove-tree", stderr)
	path := fs.String("path", "", "directory path to remove")
	root := fs.String("root", "", "allowed parent root directory")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("path", *path); err != nil {
		return err
	}
	if err := devtool.RemoveCacheTree(*path, *root); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{"ok": true, "path": *path})
}

func runCacheCopyTree(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache copy-tree", stderr)
	src := fs.String("src", "", "source directory")
	dst := fs.String("dst", "", "destination directory")
	root := fs.String("root", "", "allowed destination parent root")
	_ = fs.String("label", "", "optional label")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("src", *src); err != nil {
		return err
	}
	if err := requireNonEmpty("dst", *dst); err != nil {
		return err
	}
	copied, err := devtool.CopyCacheTree(*src, *dst, *root)
	if err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{
		"ok":           true,
		"copied_files": copied,
		"src":          *src,
		"dst":          *dst,
	})
}

func runCacheMoveDir(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache move-dir", stderr)
	src := fs.String("src", "", "source directory")
	dst := fs.String("dst", "", "destination directory")
	label := fs.String("label", "directory", "optional label for error reporting")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("src", *src); err != nil {
		return err
	}
	if err := requireNonEmpty("dst", *dst); err != nil {
		return err
	}
	if err := devtool.MoveDirectoryWithRetry(*src, *dst, *label); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{"ok": true, "src": *src, "dst": *dst})
}

func runCacheWriteRecord(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache write-record", stderr)
	path := fs.String("path", "", "destination JSON file path")
	jsonFile := fs.String("json-file", "", "optional input JSON file path (reads stdin when omitted)")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("path", *path); err != nil {
		return err
	}
	payload, err := readInputBytes(*jsonFile, stdin)
	if err != nil {
		return err
	}
	if err := devtool.WriteRawJSONRecord(payload, *path); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{"ok": true, "path": *path})
}

func runCacheVerifyDigests(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache verify-digests", stderr)
	root := fs.String("root", "", "root directory to verify files under")
	filesJSON := fs.String("files-json", "", "optional JSON file containing files array (reads stdin when omitted)")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("root", *root); err != nil {
		return err
	}
	payload, err := readInputBytes(*filesJSON, stdin)
	if err != nil {
		return err
	}
	files, err := parseFileDigestsJSON(payload)
	if err != nil {
		return err
	}
	if err := devtool.AssertFileDigests(*root, files); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{"ok": true, "verified_count": len(files)})
}

func runCacheAppReceipt(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache app-receipt", stderr)
	dir := fs.String("dir", "", "application directory")
	source := fs.String("source", "", "expected source SHA-256")
	depKey := fs.String("dep-key", "", "runtime dependency key")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("dir", *dir); err != nil {
		return err
	}
	if err := requireNonEmpty("source", *source); err != nil {
		return err
	}
	if err := requireNonEmpty("dep-key", *depKey); err != nil {
		return err
	}
	receipt, err := devtool.NewAppReceipt(*dir, *source, *depKey)
	if err != nil {
		return err
	}
	return writeJSON(stdout, receipt)
}

func runCacheAppFind(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache app-find", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	source := fs.String("source", "", "source SHA-256")
	depKey := fs.String("dep-key", "", "runtime dependency key")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("source", *source); err != nil {
		return err
	}
	if err := requireNonEmpty("dep-key", *depKey); err != nil {
		return err
	}
	res, err := devtool.FindApp(*workspace, *source, *depKey)
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}

func runCacheAppSave(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache app-save", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	dir := fs.String("dir", "", "built application directory containing local-build.json")
	maxEntries := fs.Int("max-entries", 5, "maximum cached application entries to retain")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("dir", *dir); err != nil {
		return err
	}
	res, err := devtool.SaveApp(*workspace, *dir, *maxEntries)
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}

func runCacheAppIndex(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache app-index", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	idx, err := devtool.ReadAppIndex(*workspace)
	if err != nil {
		return err
	}
	return writeJSON(stdout, idx)
}

func runCacheLegacyRoots(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache legacy-roots", stderr)
	repo := fs.String("repo", "", "repository root directory")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("repo", *repo); err != nil {
		return err
	}
	roots := devtool.ResolveLegacyRepoRoots(*repo)
	return writeJSON(stdout, map[string][]string{"roots": roots})
}

func runCacheGoTestVersion(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache go-test-version", stderr)
	goExe := fs.String("go", "", "path to go executable")
	version := fs.String("version", "", "expected Go version string")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("go", *goExe); err != nil {
		return err
	}
	if err := requireNonEmpty("version", *version); err != nil {
		return err
	}
	return writeJSON(stdout, map[string]bool{"ok": devtool.TestGoVersion(*goExe, *version)})
}

func runCacheGoFind(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache go-find", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	version := fs.String("version", "", "expected Go version")
	sha := fs.String("sha256", "", "expected Go archive SHA-256")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("version", *version); err != nil {
		return err
	}
	if err := requireNonEmpty("sha256", *sha); err != nil {
		return err
	}
	return writeJSON(stdout, devtool.FindGoToolchain(*workspace, *version, *sha, nil))
}

func runCacheGoWriteReceipt(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache go-write-receipt", stderr)
	dir := fs.String("dir", "", "Go toolchain staging/version directory")
	version := fs.String("version", "", "Go version")
	sha := fs.String("sha256", "", "Go archive SHA-256")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("dir", *dir); err != nil {
		return err
	}
	if err := requireNonEmpty("version", *version); err != nil {
		return err
	}
	if err := requireNonEmpty("sha256", *sha); err != nil {
		return err
	}
	receipt, err := devtool.WriteGoToolchainReceipt(*dir, *version, *sha)
	if err != nil {
		return err
	}
	return writeJSON(stdout, receipt)
}

func runCacheGoImportLegacy(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache go-import-legacy", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	version := fs.String("version", "", "expected Go version")
	sha := fs.String("sha256", "", "expected Go archive SHA-256")
	legacyJSON := fs.String("legacy-roots-json", "", "JSON array of legacy repository roots")
	legacyFile := fs.String("legacy-roots-file", "", "optional JSON file containing legacy repository roots")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("version", *version); err != nil {
		return err
	}
	if err := requireNonEmpty("sha256", *sha); err != nil {
		return err
	}
	roots, err := parseLegacyRootsArg(*legacyJSON, *legacyFile)
	if err != nil {
		return err
	}
	res, err := devtool.ImportLegacyGo(*workspace, *version, *sha, roots, nil)
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}

func runCacheGoImportCache(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("cache go-import-cache", stderr)
	workspace := fs.String("workspace", "", "cache workspace directory")
	targetSub := fs.String("target-sub", "", "target relative subpath inside workspace")
	legacyRel := fs.String("legacy-rel", "", "legacy relative path inside each repo root")
	legacyJSON := fs.String("legacy-roots-json", "", "JSON array of legacy repository roots")
	legacyFile := fs.String("legacy-roots-file", "", "optional JSON file containing legacy repository roots")
	label := fs.String("label", "Go cache", "label for warnings")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("workspace", *workspace); err != nil {
		return err
	}
	if err := requireNonEmpty("target-sub", *targetSub); err != nil {
		return err
	}
	if err := requireNonEmpty("legacy-rel", *legacyRel); err != nil {
		return err
	}
	roots, err := parseLegacyRootsArg(*legacyJSON, *legacyFile)
	if err != nil {
		return err
	}
	res, err := devtool.ImportLegacyGoCache(*workspace, *targetSub, *legacyRel, roots, *label)
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}

func readInputBytes(filePath string, stdin io.Reader) ([]byte, error) {
	if filePath != "" {
		return os.ReadFile(filePath)
	}
	if stdin == nil {
		return nil, errors.New("no JSON input provided")
	}
	return io.ReadAll(stdin)
}

func parseFileDigestsJSON(raw []byte) ([]devtool.FileDigest, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, errors.New("Empty local file receipt.")
	}
	if strings.HasPrefix(trimmed, "[") {
		var files []devtool.FileDigest
		if err := json.Unmarshal([]byte(trimmed), &files); err != nil {
			return nil, err
		}
		return files, nil
	}
	var wrapper struct {
		Files []devtool.FileDigest `json:"files"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Files, nil
}

func parseLegacyRootsArg(jsonText, jsonFile string) ([]string, error) {
	var raw []byte
	if jsonFile != "" {
		var err error
		raw, err = os.ReadFile(jsonFile)
		if err != nil {
			return nil, err
		}
	} else {
		raw = []byte(jsonText)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	switch trimmed[0] {
	case '[':
		var roots []string
		if err := json.Unmarshal([]byte(trimmed), &roots); err != nil {
			return nil, err
		}
		return roots, nil
	case '{':
		var wrapper struct {
			Roots []string `json:"roots"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, err
		}
		return wrapper.Roots, nil
	case '"':
		var single string
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return nil, err
		}
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	default:
		return nil, fmt.Errorf("invalid legacy roots JSON payload")
	}
}
