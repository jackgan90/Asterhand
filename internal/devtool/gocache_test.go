package devtool

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func createTestZip(t *testing.T, zipPath string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	sum, _, err := hashFileSHA256(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestGoToolchainImportFindAndTamperRejection(t *testing.T) {
	tmp := t.TempDir()
	legacyRepo := filepath.Join(tmp, "legacy-repo")
	trustedZip := filepath.Join(legacyRepo, "out", "local-install", "go-trusted", "go.zip")
	trustedHash := createTestZip(t, trustedZip, map[string]string{
		"go/VERSION":                            "go1.27.3",
		"go/bin/go.exe":                         "verified-go-stub",
		"go/pkg/tool/windows_amd64/compile.exe": "verified-compile-tool",
	})
	// Corrupt go.json must not prevent scanning go-*/go.zip.
	writeTestFile(t, filepath.Join(legacyRepo, "out", "local-install", "go.json"), "{not valid json")

	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	// Unrunnable binary returns false cleanly without altering caller GOTOOLCHAIN.
	outsideGo := filepath.Join(tmp, "outside", "go.exe")
	writeTestFile(t, outsideGo, "not-a-real-binary")
	t.Setenv("GOTOOLCHAIN", "auto")
	if TestGoVersion(outsideGo, "1.27.3") {
		t.Fatal("unrunnable binary must return false")
	}
	if os.Getenv("GOTOOLCHAIN") != "auto" {
		t.Fatal("TestGoVersion mutated process GOTOOLCHAIN")
	}

	stubCheck := func(exe, ver string) bool {
		info, err := os.Stat(exe)
		return err == nil && !info.IsDir() && ver == "1.27.3"
	}

	// Wrong SHA-256 must be rejected.
	wrongRes, err := ImportLegacyGo(ws, "1.27.3", strings.Repeat("0", 64), []string{legacyRepo}, stubCheck)
	if err != nil || wrongRes.Imported {
		t.Fatalf("mismatched SHA-256 must be rejected: res=%+v err=%v", wrongRes, err)
	}

	// Trusted SHA-256 imports despite corrupt go.json.
	okRes, err := ImportLegacyGo(ws, "1.27.3", trustedHash, []string{legacyRepo}, stubCheck)
	if err != nil || !okRes.Imported {
		t.Fatalf("expected legacy Go import success, res=%+v err=%v", okRes, err)
	}
	expectedExe := filepath.Join(ws, "toolchains", "go", "1.27.3", "toolchain", "go", "bin", "go.exe")
	if !PathEqual(okRes.Executable, expectedExe) {
		t.Fatalf("unexpected imported exe path: %s", okRes.Executable)
	}
	if _, err := os.Stat(trustedZip); err != nil {
		t.Fatalf("legacy go.zip must be preserved: %v", err)
	}

	found := FindGoToolchain(ws, "1.27.3", trustedHash, stubCheck)
	if !found.Found || !PathEqual(found.Executable, expectedExe) {
		t.Fatalf("FindGoToolchain missed valid imported toolchain: %+v", found)
	}

	// Tampering with pkg/tool subtool must invalidate receipt.
	subTool := filepath.Join(ws, "toolchains", "go", "1.27.3", "toolchain", "go", "pkg", "tool", "windows_amd64", "compile.exe")
	writeTestFile(t, subTool, "tampered")
	if FindGoToolchain(ws, "1.27.3", trustedHash, stubCheck).Found {
		t.Fatal("tampered pkg/tool subtool must invalidate Go toolchain receipt")
	}

	// Existing damaged target directory must NOT be overwritten by legacy import.
	reimport, err := ImportLegacyGo(ws, "1.27.3", trustedHash, []string{legacyRepo}, stubCheck)
	if err != nil || reimport.Imported {
		t.Fatalf("legacy Go import must not overwrite existing version dir: res=%+v err=%v", reimport, err)
	}
}

func TestExpandSafeZipRejectsUnsafeEntries(t *testing.T) {
	tmp := t.TempDir()
	for name, entryPath := range map[string]string{
		"traversal": "../escape.txt",
		"rooted":    "/abs.txt",
		"drive":     "C:evil.txt",
	} {
		zipPath := filepath.Join(tmp, name+".zip")
		createTestZip(t, zipPath, map[string]string{entryPath: "bad"})
		if err := ExpandSafeZip(zipPath, filepath.Join(tmp, "out-"+name)); err == nil {
			t.Fatalf("expected ExpandSafeZip to reject %s (%q)", name, entryPath)
		}
	}
}

func TestImportLegacyGoCacheGuardsAndLocking(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	// Existing empty destination must not be overwritten.
	if err := os.MkdirAll(filepath.Join(ws, "go-build"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyRepo := filepath.Join(tmp, "legacy")
	writeTestFile(t, filepath.Join(legacyRepo, "out", "local-install", "marker.txt"), "x")
	writeTestFile(t, filepath.Join(legacyRepo, "out", "cache", "go-build", "00", "obj.a"), "build")
	writeTestFile(t, filepath.Join(legacyRepo, "out", "cache", "go-modules", "example.org", "mod.txt"), "module-bytes")

	resExist, err := ImportLegacyGoCache(ws, "go-build", "out/cache/go-build", []string{legacyRepo}, "Go build cache")
	if err != nil || resExist.Imported {
		t.Fatalf("existing empty destination must not be replaced: res=%+v err=%v", resExist, err)
	}

	// Absent or empty legacy cache source must not create out/local-install/.run.lock.
	noCacheRepo := filepath.Join(tmp, "no-cache")
	if err := os.MkdirAll(filepath.Join(noCacheRepo, "out", "local-install"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(noCacheRepo, "out", "cache", "go-modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	noCacheLock := filepath.Join(noCacheRepo, "out", "local-install", ".run.lock")
	if r, _ := ImportLegacyGoCache(ws, "go-modules", "out/cache/go-modules", []string{noCacheRepo}, "Go module cache"); r.Imported {
		t.Fatal("empty legacy source must skip import")
	}
	if _, err := os.Stat(noCacheLock); !os.IsNotExist(err) {
		t.Fatal("empty legacy source must not create .run.lock")
	}
	if r, _ := ImportLegacyGoCache(ws, "go-modules", "out/cache/missing", []string{noCacheRepo}, "Go module cache"); r.Imported {
		t.Fatal("missing legacy source must skip import")
	}
	if _, err := os.Stat(noCacheLock); !os.IsNotExist(err) {
		t.Fatal("missing legacy source must not create .run.lock")
	}

	// On Windows, active exclusive legacy .run.lock skips import cleanly.
	if runtime.GOOS == "windows" {
		lockPath := filepath.Join(legacyRepo, "out", "local-install", ".run.lock")
		held, err := openExclusiveLock(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		resLocked, _ := ImportLegacyGoCache(ws, "go-modules", "out/cache/go-modules", []string{legacyRepo}, "Go module cache")
		_ = held.Close()
		if resLocked.Imported {
			t.Fatal("active legacy .run.lock must skip Go cache import")
		}
	}

	// After lock release, import succeeds and preserves source.
	resOK, err := ImportLegacyGoCache(ws, "go-modules", "out/cache/go-modules", []string{legacyRepo}, "Go module cache")
	if err != nil || !resOK.Imported {
		t.Fatalf("expected legacy Go module import success: res=%+v err=%v", resOK, err)
	}
	importedData, err := os.ReadFile(filepath.Join(ws, "go-modules", "example.org", "mod.txt"))
	if err != nil || string(importedData) != "module-bytes" {
		t.Fatalf("imported module content mismatch: err=%v data=%q", err, string(importedData))
	}
	if _, err := os.Stat(filepath.Join(legacyRepo, "out", "cache", "go-modules", "example.org", "mod.txt")); err != nil {
		t.Fatalf("legacy source must be preserved: %v", err)
	}
}

func TestResolveLegacyRepoRootsWorktreesAndSeparateGitDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	tmp := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
	}

	// 3 worktrees: must include ONLY current + main (not sibling wt1).
	stdMain := filepath.Join(tmp, "std-main")
	stdWt1 := filepath.Join(tmp, "std-wt1")
	stdWt2 := filepath.Join(tmp, "std-wt2")
	if err := os.MkdirAll(stdMain, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(stdMain, "init", "-q")
	runGit(stdMain, "config", "user.email", "test@example.com")
	runGit(stdMain, "config", "user.name", "Test User")
	writeTestFile(t, filepath.Join(stdMain, "README.md"), "hello\n")
	runGit(stdMain, "add", "README.md")
	runGit(stdMain, "commit", "-q", "-m", "init")
	runGit(stdMain, "worktree", "add", "-q", "-b", "wt-1", stdWt1)
	runGit(stdMain, "worktree", "add", "-q", "-b", "wt-2", stdWt2)

	roots := ResolveLegacyRepoRoots(stdWt2)
	if len(roots) != 2 || !PathEqual(roots[0], stdWt2) || !PathEqual(roots[1], stdMain) {
		t.Fatalf("expected [wt2, main], got %v", roots)
	}

	// Separate git dir without core.worktree vs with core.worktree.
	sepMain := filepath.Join(tmp, "sep-main")
	sepGit := filepath.Join(tmp, "sep-git")
	sepWt := filepath.Join(tmp, "sep-wt")
	if err := os.MkdirAll(sepMain, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(sepMain, "init", "-q", "--separate-git-dir", sepGit)
	runGit(sepMain, "config", "user.email", "test@example.com")
	runGit(sepMain, "config", "user.name", "Test User")
	writeTestFile(t, filepath.Join(sepMain, "README.md"), "hello\n")
	runGit(sepMain, "add", "README.md")
	runGit(sepMain, "commit", "-q", "-m", "init")
	runGit(sepMain, "worktree", "add", "-q", "-b", "wt-sep", sepWt)

	rootsNoCore := ResolveLegacyRepoRoots(sepWt)
	if len(rootsNoCore) != 1 || !PathEqual(rootsNoCore[0], sepWt) {
		t.Fatalf("separate-git-dir without core.worktree should return only current worktree, got %v", rootsNoCore)
	}
	runGit(sepMain, "config", "core.worktree", sepMain)
	rootsWithCore := ResolveLegacyRepoRoots(sepWt)
	if len(rootsWithCore) != 2 || !PathEqual(rootsWithCore[0], sepWt) || !PathEqual(rootsWithCore[1], sepMain) {
		t.Fatalf("separate-git-dir with core.worktree should resolve [wt, main], got %v", rootsWithCore)
	}
}
