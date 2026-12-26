//go:build windows

package devtool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func createJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", linkPath, targetPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v\n%s", linkPath, targetPath, err, string(out))
	}
	t.Cleanup(func() {
		_ = os.Remove(linkPath)
	})
}

func TestWindowsReparsePointGuards(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "link target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "cache junction")
	createJunction(t, link, target)

	if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: link, ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("expected junction ResolveCacheDir rejection, got %v", err)
	}
	if _, err := ResolveCacheDir(ResolveCacheDirOptions{Explicit: filepath.Join(link, "nested", "child"), ExplicitSpecified: true}); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("expected nested junction ResolveCacheDir rejection, got %v", err)
	}
	if err := RemoveCacheTree(filepath.Join(link, "nested"), ""); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("expected junction RemoveCacheTree rejection, got %v", err)
	}

	// Physical alias overlap: installDir is a junction pointing to cacheDir.
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AssertCacheSeparate(target, repo, link, ""); err == nil || !strings.Contains(err.Error(), "must be separate") {
		t.Fatalf("expected physical junction alias overlap rejection, got %v", err)
	}

	// Subpath reparse guard.
	subRoot := filepath.Join(tmp, "subpath-guard")
	if err := os.MkdirAll(subRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	subLink := filepath.Join(subRoot, "runs")
	createJunction(t, subLink, target)
	if _, err := AssertCacheSubpath(subRoot, "runs/test-run", KindDirectory); err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("expected subpath reparse rejection, got %v", err)
	}
}

func TestWindowsDeleteTreeNoFollowMidTraversalSwapAndReadOnly(t *testing.T) {
	tmp := t.TempDir()
	swapParent := filepath.Join(tmp, "swap-parent")
	swapTarget := filepath.Join(swapParent, "victim")
	swapChild := filepath.Join(swapTarget, "sub")
	outsideDir := filepath.Join(tmp, "outside-sentinel")
	outsideFile := filepath.Join(outsideDir, "keep.txt")

	writeTestFile(t, filepath.Join(swapChild, "a.txt"), "inside")
	writeTestFile(t, outsideFile, "must-survive")

	swapHook := func(dirPath string) {
		if PathEqual(dirPath, swapTarget) {
			if err := os.RemoveAll(swapChild); err == nil {
				cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", swapChild, outsideDir)
				_ = cmd.Run()
			}
		}
	}
	t.Cleanup(func() {
		_ = os.Remove(swapChild)
	})

	err := removeCacheTreeWithHook(swapTarget, swapParent, swapHook)
	if err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("expected reparse point abort during mid-traversal swap, got %v", err)
	}
	data, readErr := os.ReadFile(outsideFile)
	if readErr != nil || string(data) != "must-survive" {
		t.Fatalf("mid-traversal junction swap touched outside sentinel: err=%v data=%q", readErr, string(data))
	}

	// Verify CopyCacheTree preserves ReadOnly attribute and RemoveCacheTree deletes ReadOnly files.
	roSrc := filepath.Join(tmp, "ro-src")
	roFile := filepath.Join(roSrc, "mod.txt")
	writeTestFile(t, roFile, "module-bytes")
	roPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(roFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(roPtr, windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.SetFileAttributes(roPtr, windows.FILE_ATTRIBUTE_NORMAL)
	})

	roDst := filepath.Join(tmp, "ro-dst")
	if _, err := CopyCacheTree(roSrc, roDst, tmp); err != nil {
		t.Fatalf("CopyCacheTree failed on ReadOnly file: %v", err)
	}
	copiedFile := filepath.Join(roDst, "mod.txt")
	copiedPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(copiedFile))
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(copiedPtr)
	if err != nil {
		t.Fatal(err)
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
		t.Fatal("CopyCacheTree did not preserve FILE_ATTRIBUTE_READONLY")
	}
	if err := RemoveCacheTree(roDst, tmp); err != nil {
		t.Fatalf("RemoveCacheTree failed on ReadOnly file: %v", err)
	}
	if _, err := os.Stat(roDst); !os.IsNotExist(err) {
		t.Fatalf("expected roDst removed, err=%v", err)
	}
}

func TestWindowsMoveDirectoryContentionRetry(t *testing.T) {
	tmp := t.TempDir()
	staging := filepath.Join(tmp, "staging")
	published := filepath.Join(tmp, "published")
	heldFile := filepath.Join(staging, "application.exe")
	writeTestFile(t, heldFile, "fixture")

	heldPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(heldFile))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(heldPtr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeHandle := func() {
		if !closed {
			_ = windows.CloseHandle(h)
			closed = true
		}
	}
	defer closeHandle()

	var waits []time.Duration
	err = moveDirectoryWithRetry(staging, published, "application cache", func(d time.Duration) {
		waits = append(waits, d)
	})
	if err == nil || !isRetryableMoveErr(err) {
		t.Fatalf("expected retryable move error under persistent contention, got %v", err)
	}
	if len(waits) != 4 || waits[0] != 100*time.Millisecond || waits[1] != 200*time.Millisecond || waits[2] != 400*time.Millisecond || waits[3] != 800*time.Millisecond {
		t.Fatalf("unexpected retry schedule: %v", waits)
	}
	if _, statErr := os.Stat(published); !os.IsNotExist(statErr) {
		t.Fatal("failed rename must not publish destination")
	}

	waits = nil
	err = moveDirectoryWithRetry(staging, published, "application cache", func(d time.Duration) {
		waits = append(waits, d)
		closeHandle()
	})
	if err != nil {
		t.Fatalf("expected move to recover on handle release, got %v", err)
	}
	if len(waits) != 1 {
		t.Fatalf("expected exactly 1 retry before recovery, got %v", waits)
	}
}
