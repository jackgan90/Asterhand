// Package devtool implements the pure-Go local build cache, Go toolchain cache,
// and Windows detached-launch primitives backing cmd/asterhand-dev.
package devtool

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// SubpathKind restricts the leaf type accepted by AssertCacheSubpath.
type SubpathKind string

const (
	KindAny       SubpathKind = "Any"
	KindDirectory SubpathKind = "Directory"
	KindFile      SubpathKind = "File"
)

// ResolveCacheDirOptions controls ResolveCacheDir precedence.
type ResolveCacheDirOptions struct {
	Explicit          string
	ExplicitSpecified bool
	EnvDir            string
	EnvDirSpecified   bool
}

// ResolvedCacheDir is the JSON result returned by cache resolve-dir.
type ResolvedCacheDir struct {
	Path      string `json:"path"`
	IsDefault bool   `json:"is_default"`
}

// FileDigest records a verified relative file path, byte length, and lowercase SHA-256.
type FileDigest struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

var (
	invalidSubpathRe  = regexp.MustCompile(`(^[/\\]|^[A-Za-z]:|(^|[/\\])\.{1,2}([/\\]|$)|\\{2}|/{2})`)
	plainFileCharsRe  = regexp.MustCompile(`^[^:\\]+$`)
	plainFileBadRe    = regexp.MustCompile(`(^/|(^|/)\.{1,2}(/|$)|//|[. ](/|$))`)
	sha256HexRe       = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
	allowedRepoCaches = map[string]bool{
		"out":       true,
		"bin":       true,
		"dist":      true,
		"work":      true,
		"local":     true,
		"data":      true,
		"artifacts": true,
	}
	moveRetryDelays = []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
	}
)

// PathEqual compares two filesystem paths using platform case semantics.
func PathEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(winfs.ExpandShortPath(a), winfs.ExpandShortPath(b))
	}
	return a == b
}

// PathKey normalizes a path for map/set membership using platform case semantics.
func PathKey(p string) string {
	trimmed := TrimPathEnd(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(winfs.ExpandShortPath(trimmed))
	}
	return trimmed
}

// PathRoot returns the filesystem root prefix for a cleaned path.
func PathRoot(p string) string {
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(p)
		if vol != "" {
			if len(p) > len(vol) && (p[len(vol)] == '\\' || p[len(vol)] == '/') {
				return vol + `\`
			}
			return vol
		}
		if strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) {
			return `\`
		}
		return ""
	}
	if strings.HasPrefix(p, "/") {
		return "/"
	}
	return ""
}

// TrimPathEnd strips trailing path separators unless the path is a root.
func TrimPathEnd(p string) string {
	if p == "" {
		return ""
	}
	root := PathRoot(p)
	if runtime.GOOS == "windows" {
		if len(p) <= len(root) {
			return p
		}
		trimmed := strings.TrimRight(p, `\/`)
		if len(trimmed) < len(root) {
			return root
		}
		return trimmed
	}
	if p == "/" {
		return p
	}
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

// TestPathInsideUnix checks whether candidate equals or resides under parent using
// strict POSIX separator rules without stripping literal backslashes.
func TestPathInsideUnix(candidate, parent string) bool {
	candFull := candidate
	if candFull != "/" {
		candFull = strings.TrimRight(candFull, "/")
	}
	parentFull := parent
	if parentFull != "/" {
		parentFull = strings.TrimRight(parentFull, "/")
	}
	if candFull == parentFull {
		return true
	}
	prefix := "/"
	if parentFull != "/" {
		prefix = parentFull + "/"
	}
	return strings.HasPrefix(candFull, prefix)
}

// TestPathInside reports whether candidate equals or resides under parent.
func TestPathInside(candidate, parent string) bool {
	if runtime.GOOS != "windows" {
		return TestPathInsideUnix(candidate, parent)
	}
	candAbs, err := filepath.Abs(candidate)
	if err != nil {
		candAbs = candidate
	}
	parentAbs, err := filepath.Abs(parent)
	if err != nil {
		parentAbs = parent
	}
	candFull := winfs.ExpandShortPath(TrimPathEnd(candAbs))
	parentFull := winfs.ExpandShortPath(TrimPathEnd(parentAbs))
	if strings.EqualFold(candFull, parentFull) {
		return true
	}
	prefix := strings.TrimRight(parentFull, `\/`) + `\`
	return len(candFull) >= len(prefix) && strings.EqualFold(candFull[:len(prefix)], prefix)
}

// DefaultCacheDir returns the platform default shared local build cache directory.
func DefaultCacheDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			return "", errors.New("LOCALAPPDATA is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.")
		}
		return filepath.Join(localAppData, `Asterhand\Cache\local-build`), nil
	case "darwin":
		home := os.Getenv("HOME")
		if home == "" {
			return "", errors.New("HOME is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.")
		}
		return filepath.Join(home, "Library/Caches/Asterhand/local-build"), nil
	default:
		xdg := os.Getenv("XDG_CACHE_HOME")
		if !strings.HasPrefix(xdg, "/") {
			home := os.Getenv("HOME")
			if home == "" {
				return "", errors.New("XDG_CACHE_HOME/HOME is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.")
			}
			xdg = filepath.Join(home, ".cache")
		}
		return filepath.Join(xdg, "asterhand/local-build"), nil
	}
}

// ResolveCacheDir resolves and validates the shared local build cache directory.
func ResolveCacheDir(opts ResolveCacheDirOptions) (ResolvedCacheDir, error) {
	var raw string
	isDefault := false

	switch {
	case opts.ExplicitSpecified || opts.Explicit != "":
		if strings.TrimSpace(opts.Explicit) == "" {
			return ResolvedCacheDir{}, errors.New("Explicit -CacheDir must not be empty.")
		}
		raw = opts.Explicit
	case opts.EnvDirSpecified:
		if strings.TrimSpace(opts.EnvDir) == "" {
			return ResolvedCacheDir{}, errors.New("ASTERHAND_LOCAL_CACHE_DIR must not be empty when set.")
		}
		raw = opts.EnvDir
	default:
		if envVal, ok := os.LookupEnv("ASTERHAND_LOCAL_CACHE_DIR"); ok {
			if strings.TrimSpace(envVal) == "" {
				return ResolvedCacheDir{}, errors.New("ASTERHAND_LOCAL_CACHE_DIR must not be empty when set.")
			}
			raw = envVal
		} else {
			def, err := DefaultCacheDir()
			if err != nil {
				return ResolvedCacheDir{}, err
			}
			raw = def
			isDefault = true
		}
	}

	if strings.ContainsAny(raw, "\"\r\n\x00") {
		return ResolvedCacheDir{}, errors.New("Invalid local build cache directory.")
	}
	if !filepath.IsAbs(raw) {
		return ResolvedCacheDir{}, fmt.Errorf("Local build cache directory must be an absolute path: %s", raw)
	}

	full := TrimPathEnd(filepath.Clean(raw))
	root := TrimPathEnd(PathRoot(full))
	homeDir := os.Getenv("HOME")
	if runtime.GOOS == "windows" {
		homeDir = os.Getenv("USERPROFILE")
	}
	if PathEqual(full, root) {
		return ResolvedCacheDir{}, errors.New("Use a dedicated local build cache directory, not a drive root or user home.")
	}
	if homeDir != "" {
		homeFull := TrimPathEnd(filepath.Clean(homeDir))
		if PathEqual(full, homeFull) {
			return ResolvedCacheDir{}, errors.New("Use a dedicated local build cache directory, not a drive root or user home.")
		}
	}

	if err := AssertNoReparseSegments(full); err != nil {
		return ResolvedCacheDir{}, err
	}
	if info, err := lstatNoFollow(full); err == nil {
		if info.isReparse {
			return ResolvedCacheDir{}, fmt.Errorf("Local build cache directory must not be a reparse point: %s", full)
		}
		if !info.isDir {
			return ResolvedCacheDir{}, fmt.Errorf("Local build cache path is not a directory: %s", full)
		}
	} else if !winfs.IsNotExist(err) {
		return ResolvedCacheDir{}, err
	}

	return ResolvedCacheDir{Path: full, IsDefault: isDefault}, nil
}

// AssertCacheSeparate verifies the cache directory does not overlap repo, install, or data roots.
func AssertCacheSeparate(cacheDir, repoDir, installDir, dataDir string) error {
	if err := AssertNoReparseSegments(cacheDir); err != nil {
		return err
	}
	cacheCanon, err := CanonicalPath(cacheDir)
	if err != nil {
		return err
	}
	repoCanon, err := CanonicalPath(repoDir)
	if err != nil {
		return err
	}
	if PathEqual(cacheCanon, repoCanon) || TestPathInside(repoCanon, cacheCanon) {
		return errors.New("Local build cache directory must not equal or contain the source repository.")
	}
	if TestPathInside(cacheCanon, repoCanon) {
		rel, relErr := filepath.Rel(repoCanon, cacheCanon)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		firstSegment := strings.Split(relSlash, "/")[0]
		if runtime.GOOS == "windows" {
			firstSegment = strings.ToLower(firstSegment)
		}
		if !allowedRepoCaches[firstSegment] {
			return fmt.Errorf("Local build cache directory inside the repository must reside under an excluded output directory (such as out/), not '%s'.", relSlash)
		}
	}

	var others []string
	var recordedData string
	if installDir != "" {
		instCanon, err := CanonicalPath(installDir)
		if err != nil {
			return err
		}
		others = append(others, instCanon)
		recordPath := filepath.Join(instCanon, "installation.json")
		if raw, readErr := os.ReadFile(recordPath); readErr == nil {
			var rec struct {
				Data string `json:"data"`
			}
			if json.Unmarshal(stripUTF8BOM(raw), &rec) == nil && rec.Data != "" && filepath.IsAbs(rec.Data) {
				recordedData = rec.Data
				if dataCanon, cErr := CanonicalPath(recordedData); cErr == nil {
					others = append(others, dataCanon)
				}
			}
		}
	}

	effectiveData := dataDir
	if effectiveData == "" {
		effectiveData = recordedData
	}
	if effectiveData == "" && runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			effectiveData = filepath.Join(appData, "Asterhand")
		}
	}
	if effectiveData != "" {
		dataCanon, err := CanonicalPath(effectiveData)
		if err != nil {
			return err
		}
		others = append(others, dataCanon)
	}

	for _, other := range others {
		if TestPathInside(cacheCanon, other) || TestPathInside(other, cacheCanon) {
			return fmt.Errorf("Local build cache directory must be separate from installation and data directories: %s", other)
		}
	}
	return nil
}

// AssertCacheSubpath validates relative under cacheRoot without allowing traversal or reparse points.
func AssertCacheSubpath(cacheRoot, relative string, kind SubpathKind) (string, error) {
	if kind == "" {
		kind = KindAny
	}
	if kind != KindAny && kind != KindDirectory && kind != KindFile {
		return "", fmt.Errorf("Unsupported local cache subpath kind: %s", kind)
	}
	if relative == "" || strings.ContainsRune(relative, '\x00') || invalidSubpathRe.MatchString(relative) {
		return "", fmt.Errorf("Invalid local cache subpath: %s", relative)
	}
	rootAbs, err := filepath.Abs(cacheRoot)
	if err != nil {
		return "", err
	}
	rootClean := TrimPathEnd(filepath.Clean(rootAbs))
	if err := AssertNoReparseSegments(rootClean); err != nil {
		return "", err
	}
	if rootMeta, rootErr := lstatNoFollow(rootClean); rootErr == nil {
		if rootMeta.isReparse {
			return "", fmt.Errorf("Local build cache path contains a reparse point: %s", rootClean)
		}
		if !rootMeta.isDir {
			return "", fmt.Errorf("Local build cache ancestor is not a directory: %s", rootClean)
		}
	} else if !winfs.IsNotExist(rootErr) {
		return "", rootErr
	}

	parts := splitSlashOrBackslash(relative)
	if len(parts) == 0 {
		return "", fmt.Errorf("Invalid local cache subpath: %s", relative)
	}
	current := rootClean
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := lstatNoFollow(current)
		if statErr != nil {
			if winfs.IsNotExist(statErr) {
				continue
			}
			return "", statErr
		}
		if info.isReparse {
			return "", fmt.Errorf("Local build cache subpath contains a reparse point: %s", current)
		}
		isLeaf := i == len(parts)-1
		if !isLeaf && !info.isDir {
			return "", fmt.Errorf("Local build cache ancestor is not a directory: %s", current)
		}
		if isLeaf {
			if kind == KindDirectory && !info.isDir {
				return "", fmt.Errorf("Expected local cache directory: %s", current)
			}
			if kind == KindFile && info.isDir {
				return "", fmt.Errorf("Expected local cache file: %s", current)
			}
		}
	}
	return filepath.Clean(current), nil
}

// WriteRecord marshals record as UTF-8 JSON (no BOM) and atomically replaces path.
func WriteRecord(record any, path string) error {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(record); err != nil {
		return err
	}
	return WriteRawJSONRecord([]byte(buf.String()), path)
}

// WriteRawJSONRecord validates JSON bytes and atomically writes them to path.
func WriteRawJSONRecord(raw []byte, path string) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return errors.New("Invalid JSON record payload.")
	}
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	out := []byte(trimmed + "\n")
	return winfs.AtomicWriteFile(path, out, 0o644, winfs.WithReplaceMode(winfs.ReplaceWriteThrough))
}

// MoveDirectoryWithRetry renames src to dst, retrying transient Windows sharing/access errors.
func MoveDirectoryWithRetry(src, dst, label string) error {
	return moveDirectoryWithRetry(src, dst, label, time.Sleep)
}

func moveDirectoryWithRetry(src, dst, label string, sleepFn func(time.Duration)) error {
	if label == "" {
		label = "directory"
	}
	for attempt := 0; ; attempt++ {
		err := moveDirRaw(src, dst)
		if err == nil {
			return nil
		}
		if attempt >= len(moveRetryDelays) || !isRetryableMoveErr(err) {
			return fmt.Errorf("move %s %q -> %q: %w", label, src, dst, err)
		}
		if sleepFn != nil {
			sleepFn(moveRetryDelays[attempt])
		}
	}
}

// CopyCacheTree copies a directory tree without following reparse points and preserves ReadOnly attributes.
// If allowedDestRoot is non-empty, dst must strictly reside inside allowedDestRoot.
func CopyCacheTree(src, dst, allowedDestRoot string) (int, error) {
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return 0, err
	}
	srcClean := TrimPathEnd(filepath.Clean(srcAbs))
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return 0, err
	}
	dstClean := TrimPathEnd(filepath.Clean(dstAbs))

	if allowedDestRoot != "" {
		rootAbs, err := filepath.Abs(allowedDestRoot)
		if err != nil {
			return 0, err
		}
		rootClean := TrimPathEnd(filepath.Clean(rootAbs))
		if PathEqual(dstClean, rootClean) || !TestPathInside(dstClean, rootClean) {
			return 0, fmt.Errorf("Refusing to copy outside allowed destination root: %s", dstClean)
		}
		if err := AssertNoReparseSegments(rootClean); err != nil {
			return 0, err
		}
		if err := AssertNoReparseSegments(dstClean); err != nil {
			return 0, err
		}
	}

	if err := AssertNoReparseSegments(srcClean); err != nil {
		return 0, err
	}
	srcInfo, err := lstatNoFollow(srcClean)
	if err != nil {
		return 0, err
	}
	if srcInfo.isReparse {
		return 0, fmt.Errorf("Copy source is a reparse point: %s", src)
	}
	if !srcInfo.isDir {
		return 0, fmt.Errorf("Copy source must be a directory: %s", src)
	}

	count := 0
	stack := []string{srcClean}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		rel, err := filepath.Rel(srcClean, dir)
		if err != nil {
			return count, err
		}
		target := dstClean
		if rel != "." {
			target = filepath.Join(dstClean, rel)
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return count, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return count, err
		}
		for _, entry := range entries {
			entryPath := filepath.Join(dir, entry.Name())
			meta, err := lstatNoFollow(entryPath)
			if err != nil {
				return count, err
			}
			if meta.isReparse {
				return count, fmt.Errorf("Copy source contains a reparse point: %s", entryPath)
			}
			if meta.isDir {
				stack = append(stack, entryPath)
				continue
			}
			if err := copyFilePreserveAttrs(entryPath, filepath.Join(target, entry.Name())); err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}

// RemoveCacheTree deletes directory without following reparse points and enforcing allowedParent.
func RemoveCacheTree(directory, allowedParent string) error {
	return removeCacheTreeWithHook(directory, allowedParent, nil)
}

func removeCacheTreeWithHook(directory, allowedParent string, beforeChildren func(string)) error {
	fullAbs, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	full := TrimPathEnd(filepath.Clean(fullAbs))
	if allowedParent != "" {
		parentAbs, err := filepath.Abs(allowedParent)
		if err != nil {
			return err
		}
		parentFull := TrimPathEnd(filepath.Clean(parentAbs))
		if PathEqual(full, parentFull) || !TestPathInside(full, parentFull) {
			return fmt.Errorf("Refusing to remove path outside allowed parent: %s", full)
		}
	}
	if err := AssertNoReparseSegments(full); err != nil {
		return err
	}
	if _, err := lstatNoFollow(full); err != nil {
		if winfs.IsNotExist(err) {
			return nil
		}
		return err
	}
	return DeleteTreeNoFollow(full, allowedParent, beforeChildren)
}

// AssertPlainFile verifies relative under root has no traversal, invalid chars, or reparse segments
// and points to a regular file.
func AssertPlainFile(root, relative string) (string, int64, error) {
	if !plainFileCharsRe.MatchString(relative) || plainFileBadRe.MatchString(relative) || strings.ContainsRune(relative, '\x00') {
		return "", 0, fmt.Errorf("Invalid local receipt path: %s", relative)
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", 0, err
	}
	current := TrimPathEnd(filepath.Clean(rootAbs))
	rootMeta, err := lstatNoFollow(current)
	if err != nil {
		return "", 0, err
	}
	if rootMeta.isReparse {
		return "", 0, fmt.Errorf("Unexpected reparse point: %s", current)
	}
	var lastMeta entryMeta
	for _, part := range strings.Split(relative, "/") {
		current = filepath.Join(current, part)
		meta, err := lstatNoFollow(current)
		if err != nil {
			return "", 0, err
		}
		if meta.isReparse {
			return "", 0, fmt.Errorf("Unexpected reparse point: %s", current)
		}
		lastMeta = meta
	}
	if lastMeta.isDir {
		return "", 0, fmt.Errorf("Expected a regular file: %s", current)
	}
	return current, lastMeta.size, nil
}

// ComputeFileDigest computes the relative path (forward slashes), size, and lowercase SHA-256.
func ComputeFileDigest(root, filePath string) (FileDigest, error) {
	rel, err := filepath.Rel(root, filePath)
	if err != nil {
		return FileDigest{}, err
	}
	sum, size, err := hashFileSHA256(filePath)
	if err != nil {
		return FileDigest{}, err
	}
	return FileDigest{
		Path:   filepath.ToSlash(rel),
		Size:   size,
		SHA256: sum,
	}, nil
}

// AssertFileDigests verifies that every file entry is valid, unique, plain, and matches size + SHA-256.
func AssertFileDigests(root string, files []FileDigest) error {
	if len(files) == 0 {
		return errors.New("Empty local file receipt.")
	}
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		key := f.Path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if f.Path == "" || seen[key] || !sha256HexRe.MatchString(f.SHA256) || f.Size < 0 {
			return errors.New("Invalid or duplicate local file receipt.")
		}
		seen[key] = true
		fullPath, actualSize, err := AssertPlainFile(root, f.Path)
		if err != nil {
			return err
		}
		if actualSize != f.Size {
			return fmt.Errorf("Local file checksum mismatch: %s", f.Path)
		}
		actualHash, _, err := hashFileSHA256(fullPath)
		if err != nil {
			return err
		}
		if !strings.EqualFold(actualHash, f.SHA256) {
			return fmt.Errorf("Local file checksum mismatch: %s", f.Path)
		}
	}
	return nil
}

func hashFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func splitSlashOrBackslash(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	return parts
}

func stripUTF8BOM(raw []byte) []byte {
	return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
}

type entryMeta struct {
	isDir     bool
	isReparse bool
	size      int64
}
