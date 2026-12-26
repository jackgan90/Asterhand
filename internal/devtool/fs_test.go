package devtool

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestResolveCacheDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ASTERHAND_LOCAL_CACHE_DIR", "")
	_ = os.Unsetenv("ASTERHAND_LOCAL_CACHE_DIR")

	if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: "", ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("expected empty explicit error, got %v", err)
	}

	if _, err := ResolveCacheDir(ResolveCacheDirOptions{EnvDir: "   ", EnvDirSpecified: true}); err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("expected whitespace env-dir error, got %v", err)
	}

	t.Setenv("ASTERHAND_LOCAL_CACHE_DIR", "   ")
	if _, err := ResolveCacheDir(ResolveCacheDirOptions{}); err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("expected whitespace env var error, got %v", err)
	}

	_ = os.Unsetenv("ASTERHAND_LOCAL_CACHE_DIR")
	defRes, err := ResolveCacheDir(ResolveCacheDirOptions{})
	if err != nil {
		t.Fatalf("default resolve failed: %v", err)
	}
	if !defRes.IsDefault {
		t.Fatalf("expected default=true, got %+v", defRes)
	}

	envCache := filepath.Join(tmp, "env cache")
	t.Setenv("ASTERHAND_LOCAL_CACHE_DIR", envCache)
	envRes, err := ResolveCacheDir(ResolveCacheDirOptions{})
	if err != nil {
		t.Fatalf("env resolve failed: %v", err)
	}
	if envRes.IsDefault || !PathEqual(envRes.Path, envCache) {
		t.Fatalf("unexpected env resolve: %+v", envRes)
	}

	explicitCache := filepath.Join(tmp, "explicit cache")
	expRes, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: explicitCache, ExplicitSpecified: true})
	if err != nil {
		t.Fatalf("explicit resolve failed: %v", err)
	}
	if expRes.IsDefault || !PathEqual(expRes.Path, explicitCache) {
		t.Fatalf("explicit must take precedence over env: %+v", expRes)
	}

	for _, bad := range []string{"relative/cache", filepath.Join(tmp, "bad\"quote"), filepath.Join(tmp, "bad\nline")} {
		if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: bad, ExplicitSpecified: true}); err == nil {
			t.Fatalf("expected error for invalid cache path %q", bad)
		}
	}

	rootDir := PathRoot(tmp)
	if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: rootDir, ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "drive root or user home") {
		t.Fatalf("expected root rejection, got %v", err)
	}

	homeDir := os.Getenv("HOME")
	if runtime.GOOS == "windows" {
		homeDir = os.Getenv("USERPROFILE")
	}
	if homeDir != "" {
		if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: homeDir, ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "drive root or user home") {
			t.Fatalf("expected home rejection, got %v", err)
		}
	}

	regularFile := filepath.Join(tmp, "not-a-dir")
	writeTestFile(t, regularFile, "x")
	if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: regularFile, ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("expected file rejection, got %v", err)
	}
}

func TestAssertCacheSeparate(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	install := filepath.Join(tmp, "program")
	data := filepath.Join(tmp, "data")
	for _, d := range []string{repo, install, data} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := AssertCacheSeparate(filepath.Join(repo, "out", "test-cache"), repo, install, data); err != nil {
		t.Fatalf("out/ cache inside repo should be allowed: %v", err)
	}
	if err := AssertCacheSeparate(filepath.Join(repo, "internal", "cache"), repo, install, data); err == nil || !strings.Contains(err.Error(), "excluded output directory") {
		t.Fatalf("expected excluded output directory error, got %v", err)
	}
	if err := AssertCacheSeparate(repo, repo, install, data); err == nil || !strings.Contains(err.Error(), "must not equal or contain") {
		t.Fatalf("expected equal repo rejection, got %v", err)
	}
	if err := AssertCacheSeparate(tmp, repo, install, data); err == nil || !strings.Contains(err.Error(), "must not equal or contain") {
		t.Fatalf("expected enclosing repo rejection, got %v", err)
	}
	if err := AssertCacheSeparate(filepath.Join(install, "cache"), repo, install, data); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected install overlap rejection, got %v", err)
	}
	if err := AssertCacheSeparate(filepath.Join(data, "cache"), repo, install, data); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected data overlap rejection, got %v", err)
	}

	// Recorded data directory in installation.json must be rejected even when dataDir argument is omitted.
	recordedData := filepath.Join(tmp, "recorded-data")
	if err := os.MkdirAll(recordedData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteRecord(map[string]any{"schema": 1, "data": recordedData}, filepath.Join(install, "installation.json")); err != nil {
		t.Fatal(err)
	}
	if err := AssertCacheSeparate(filepath.Join(recordedData, "subcache"), repo, install, ""); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected recorded installation.json data overlap rejection, got %v", err)
	}

	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			freshInstall := filepath.Join(tmp, "fresh-prog")
			if err := AssertCacheSeparate(filepath.Join(appData, "Asterhand", "nested-cache"), repo, freshInstall, ""); err == nil || !strings.Contains(err.Error(), "must be separate") {
				t.Fatalf("expected default APPDATA overlap rejection, got %v", err)
			}
		}
	}
}

func TestAssertCacheSubpathAndUnixContainment(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "../escape", "a/../b", "/abs", `\abs`, "C:drive", "a//b", `a\\b`, "."} {
		if _, err := AssertCacheSubpath(ws, bad, KindAny); err == nil || !strings.Contains(err.Error(), "Invalid local cache subpath") {
			t.Fatalf("expected invalid subpath error for %q, got %v", bad, err)
		}
	}

	fileLeaf := filepath.Join(ws, "some-file")
	writeTestFile(t, fileLeaf, "hello")
	if _, err := AssertCacheSubpath(ws, "some-file", KindDirectory); err == nil || !strings.Contains(err.Error(), "Expected local cache directory") {
		t.Fatalf("expected directory kind mismatch, got %v", err)
	}
	if _, err := AssertCacheSubpath(ws, "some-file/child", KindFile); err == nil || !strings.Contains(err.Error(), "ancestor is not a directory") {
		t.Fatalf("expected non-directory ancestor error, got %v", err)
	}
	dirLeaf := filepath.Join(ws, "some-dir")
	if err := os.MkdirAll(dirLeaf, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := AssertCacheSubpath(ws, "some-dir", KindFile); err == nil || !strings.Contains(err.Error(), "Expected local cache file") {
		t.Fatalf("expected file kind mismatch, got %v", err)
	}
	got, err := AssertCacheSubpath(ws, "some-dir/new-child.json", KindFile)
	if err != nil {
		t.Fatalf("expected valid subpath, got %v", err)
	}
	if !PathEqual(got, filepath.Join(dirLeaf, "new-child.json")) {
		t.Fatalf("unexpected resolved subpath: %s", got)
	}

	// Unix literal trailing backslash containment check.
	if !TestPathInsideUnix(`/tmp/dir\/sub`, `/tmp/dir\`) {
		t.Fatal("Unix path with literal trailing backslash should match child")
	}
	if TestPathInsideUnix(`/tmp/dir/sub`, `/tmp/dir\`) {
		t.Fatal("Unix path comparison must not strip literal trailing backslash")
	}
}

func TestWriteRecordAndFileDigests(t *testing.T) {
	tmp := t.TempDir()
	recPath := filepath.Join(tmp, "nested", "record.json")
	if err := WriteRecord(map[string]any{"schema": 1, "note": "a&b<c>"}, recPath); err != nil {
		t.Fatalf("WriteRecord failed: %v", err)
	}
	raw, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("WriteRecord must write UTF-8 without BOM")
	}
	if !strings.Contains(string(raw), "a&b<c>") {
		t.Fatalf("WriteRecord should not HTML-escape JSON: %s", string(raw))
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON written: %v", err)
	}
	if err := WriteRawJSONRecord([]byte("{not json"), filepath.Join(tmp, "bad.json")); err == nil {
		t.Fatal("expected invalid JSON payload rejection")
	}

	root := filepath.Join(tmp, "root")
	f1 := filepath.Join(root, "bin", "app.exe")
	writeTestFile(t, f1, "binary-bytes")
	d1, err := ComputeFileDigest(root, f1)
	if err != nil {
		t.Fatal(err)
	}
	if err := AssertFileDigests(root, []FileDigest{d1}); err != nil {
		t.Fatalf("valid digest failed: %v", err)
	}
	if err := AssertFileDigests(root, nil); err == nil || !strings.Contains(err.Error(), "Empty local file receipt") {
		t.Fatalf("expected empty receipt error, got %v", err)
	}
	if err := AssertFileDigests(root, []FileDigest{d1, d1}); err == nil || !strings.Contains(err.Error(), "Invalid or duplicate") {
		t.Fatalf("expected duplicate error, got %v", err)
	}

	for _, fault := range []string{"../escape", "/absolute", "packaging/../escape", "bad:stream", `bad\path`, "packaging./file"} {
		bad := d1
		bad.Path = fault
		if err := AssertFileDigests(root, []FileDigest{bad}); err == nil || !strings.Contains(err.Error(), "Invalid local receipt path") {
			t.Fatalf("expected Invalid local receipt path for %q, got %v", fault, err)
		}
	}

	writeTestFile(t, f1, "tampered-bytes")
	if err := AssertFileDigests(root, []FileDigest{d1}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch after tamper, got %v", err)
	}
}

func TestCopyAndRemoveTreeBoundaries(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dstRoot := filepath.Join(tmp, "dstroot")
	writeTestFile(t, filepath.Join(src, "a", "one.txt"), "one")
	writeTestFile(t, filepath.Join(src, "two.txt"), "two")

	// Refuses copying outside allowed destination root.
	if _, err := CopyCacheTree(src, filepath.Join(tmp, "escape"), dstRoot); err == nil {
		t.Fatal("expected outside-root copy rejection")
	}
	dst := filepath.Join(dstRoot, "copied")
	n, err := CopyCacheTree(src, dst, dstRoot)
	if err != nil {
		t.Fatalf("CopyCacheTree failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 copied files, got %d", n)
	}

	// RemoveCacheTree refuses deleting allowed parent itself or sibling outside it.
	if err := RemoveCacheTree(dstRoot, dstRoot); err == nil || !strings.Contains(err.Error(), "outside allowed parent") {
		t.Fatalf("expected refusal removing root itself, got %v", err)
	}
	if err := RemoveCacheTree(src, dstRoot); err == nil || !strings.Contains(err.Error(), "outside allowed parent") {
		t.Fatalf("expected refusal removing outside parent, got %v", err)
	}
	if err := RemoveCacheTree(dst, dstRoot); err != nil {
		t.Fatalf("RemoveCacheTree failed: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("expected dst removed, stat err=%v", err)
	}
	// Removing missing path is a safe no-op.
	if err := RemoveCacheTree(dst, dstRoot); err != nil {
		t.Fatalf("RemoveCacheTree missing path should no-op: %v", err)
	}
}

func TestMoveDirectoryWithRetryBasic(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	writeTestFile(t, filepath.Join(src, "file.txt"), "hello")

	var sleeps []time.Duration
	if err := moveDirectoryWithRetry(src, dst, "test", func(d time.Duration) { sleeps = append(sleeps, d) }); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if len(sleeps) != 0 {
		t.Fatalf("expected zero retries on clean move, got %v", sleeps)
	}
	data, err := os.ReadFile(filepath.Join(dst, "file.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("moved file mismatch: err=%v data=%q", err, string(data))
	}
	if err := MoveDirectoryWithRetry(filepath.Join(tmp, "missing"), filepath.Join(tmp, "dst2"), "test"); err == nil || errors.Is(err, nil) {
		t.Fatal("expected error moving missing source")
	}
}

func TestAssertCacheSeparateBOMInstallationRecordAndWindowsCase(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	installBOM := filepath.Join(tmp, "install-bom")
	installNoBOM := filepath.Join(tmp, "install-nobom")
	customData := filepath.Join(tmp, "custom-data")
	for _, d := range []string{repo, installBOM, installNoBOM, customData} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	payload, err := json.Marshal(map[string]any{"schema": 1, "data": customData})
	if err != nil {
		t.Fatal(err)
	}
	bomPayload := append([]byte{0xEF, 0xBB, 0xBF}, payload...)
	if err := os.WriteFile(filepath.Join(installBOM, "installation.json"), bomPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installNoBOM, "installation.json"), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	overlapCache := filepath.Join(customData, "nested-cache")
	if err := AssertCacheSeparate(overlapCache, repo, installBOM, ""); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected BOM installation.json data overlap rejection, got %v", err)
	}
	if err := AssertCacheSeparate(overlapCache, repo, installNoBOM, ""); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected no-BOM installation.json data overlap rejection, got %v", err)
	}

	// Non-existent uppercase OUT/local build inside repo must be accepted on Windows (case-insensitive excluded allowlist).
	upperOutCache := filepath.Join(repo, "OUT", "local build")
	if runtime.GOOS == "windows" {
		if err := AssertCacheSeparate(upperOutCache, repo, installNoBOM, ""); err != nil {
			t.Fatalf("expected Windows uppercase OUT/local build accepted, got %v", err)
		}
	}
}
