//go:build windows

package devtool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestAppCacheWindowsHeldEvictionRetryAndJunctionVictim(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	dep := strings.Repeat("c", 64)
	sources := make([]string, 8)
	for i := range sources {
		sources[i] = strings.Repeat(string(rune('1'+i)), 64)
	}

	dirs := make([]string, 0, 8)
	for i := 0; i < 5; i++ {
		dirs = append(dirs, buildTestApp(t, ws, sources[i], dep, 5))
	}
	if hit, err := FindApp(ws, sources[0], dep); err != nil || !hit.Found {
		t.Fatalf("entry 0 should hit before eviction: %+v err=%v", hit, err)
	}

	// Hold a file inside entry 1 so eviction fails and keeps entry 1 tracked (last_used_seq=0) for retry.
	heldPtr, err := windows.UTF16PtrFromString(toAlwaysExtended(filepath.Join(dirs[1], "app.bin")))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(heldPtr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	dirs = append(dirs, buildTestApp(t, ws, sources[5], dep, 5))
	if _, err := os.Stat(dirs[1]); err != nil {
		_ = windows.CloseHandle(h)
		t.Fatalf("held victim unexpectedly disappeared: %v", err)
	}
	afterHeld, err := ReadAppIndex(ws)
	if err != nil {
		_ = windows.CloseHandle(h)
		t.Fatal(err)
	}
	k1 := sources[1] + "-" + dep
	if entry, ok := afterHeld.Entries[k1]; !ok || entry.LastUsedSeq != 0 {
		_ = windows.CloseHandle(h)
		t.Fatalf("expected held victim retained with seq=0, got ok=%v entry=%+v", ok, entry)
	}
	_ = windows.CloseHandle(h)

	// Releasing handle and saving entry 6 reclaims previously held entry 1 cleanly.
	dirs = append(dirs, buildTestApp(t, ws, sources[6], dep, 5))
	if _, err := os.Stat(dirs[1]); !os.IsNotExist(err) {
		t.Fatal("previously held victim was not retried and evicted after handle close")
	}

	// Stale victim replaced with a junction must not abort saving entry 7 or delete external sentinel.
	sentinelDir := filepath.Join(tmp, "junc-sentinel")
	sentinelFile := filepath.Join(sentinelDir, "keep.txt")
	writeTestFile(t, sentinelFile, "untouched")
	victim := dirs[3]
	if err := os.RemoveAll(victim); err != nil {
		t.Fatal(err)
	}
	createJunction(t, victim, sentinelDir)

	dir7 := buildTestApp(t, ws, sources[7], dep, 5)
	if _, err := os.Stat(dir7); err != nil {
		t.Fatalf("junction victim aborted saving healthy candidate 7: %v", err)
	}
	if data, err := os.ReadFile(sentinelFile); err != nil || string(data) != "untouched" {
		t.Fatalf("eviction followed junction into sentinel: err=%v data=%q", err, string(data))
	}
}
