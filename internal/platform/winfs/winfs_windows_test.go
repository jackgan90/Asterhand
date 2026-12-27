//go:build windows

package winfs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/jackgan90/Asterhand/internal/testutil/ntfsfixture"
)

func createTestJunction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v (%s)", link, target, err, string(out))
	}
}

func TestExpandShortPathPreservesJunctionAndMissingSuffix(t *testing.T) {
	long, short := ntfsfixture.Directory(t, t.TempDir())
	target := t.TempDir()
	createTestJunction(t, filepath.Join(long, "link"), target)
	for _, suffix := range []string{"", "link", "link/future/file.txt", "missing/subdir/file.txt"} {
		got := ExpandShortPath(filepath.Join(short, suffix))
		want := filepath.Join(long, suffix)
		if !strings.EqualFold(got, want) {
			t.Fatalf("expanded %q to %q, want %q", suffix, got, want)
		}
	}
}

func openRelativeFileForTest(t *testing.T, dir windows.Handle, name string, share uint32) (windows.Handle, FileIdentity) {
	t.Helper()
	h, err := OpenRelative(dir, name, RelativeOpenSpec{
		Access:      windows.GENERIC_READ | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     windows.FILE_NON_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT,
	})
	if err != nil {
		t.Fatalf("OpenRelative(%s) failed: %v", name, err)
	}
	id, err := InspectHandle(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		t.Fatalf("InspectHandle(%s) failed: %v", name, err)
	}
	return h, id
}

func TestPinDirChainAndOpenRelativeRejectsJunction(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	juncDir := filepath.Join(root, "junc")
	createTestJunction(t, juncDir, realDir)

	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	parents, err := PinDirChain(realDir, windows.FILE_READ_ATTRIBUTES|windows.GENERIC_READ, share)
	if err != nil {
		t.Fatalf("PinDirChain(realDir) failed: %v", err)
	}
	defer CloseFiles(parents)

	if _, err := PinDirChain(juncDir, windows.FILE_READ_ATTRIBUTES|windows.GENERIC_READ, share); !errors.Is(err, ErrReparsePoint) {
		t.Fatalf("PinDirChain(juncDir) err = %v, want ErrReparsePoint", err)
	}
	if _, _, err := SplitDrivePath(`\\server\share\dir`); !errors.Is(err, ErrUnsupportedVolume) {
		t.Fatalf("SplitDrivePath(UNC) err = %v, want ErrUnsupportedVolume", err)
	}
	if _, _, err := SplitDrivePath(`C:\foo\..\bar`); err != nil {
		t.Fatalf("unexpected error on cleanable path: %v", err)
	}

	rootParents, err := PinDirChain(root, windows.FILE_READ_ATTRIBUTES|windows.GENERIC_READ, share)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseFiles(rootParents)
	hJunc, err := OpenRelative(windows.Handle(rootParents[len(rootParents)-1].Fd()), "junc", RelativeOpenSpec{
		Access:      windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     windows.FILE_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_FOR_BACKUP_INTENT,
	})
	if err != nil {
		t.Fatalf("OpenRelative(junc) failed: %v", err)
	}
	juncID, err := InspectHandle(hJunc)
	_ = windows.CloseHandle(hJunc)
	if err != nil || !juncID.IsReparsePoint() {
		t.Fatalf("expected junction opened with FILE_OPEN_REPARSE_POINT to report IsReparsePoint=true: id=%+v err=%v", juncID, err)
	}
}

func TestOpenRelativeInspectAndMarkDelete(t *testing.T) {
	realDir := filepath.Join(t.TempDir(), "real")
	if err := os.MkdirAll(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(realDir, "a.txt")
	if err := os.WriteFile(fileA, []byte("hello-winfs"), 0600); err != nil {
		t.Fatal(err)
	}
	fileB := filepath.Join(realDir, "b.txt")
	if err := os.Link(fileA, fileB); err != nil {
		t.Fatal(err)
	}

	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	parents, err := PinDirChain(realDir, windows.FILE_READ_ATTRIBUTES|windows.GENERIC_READ, share)
	if err != nil {
		t.Fatalf("PinDirChain(realDir) failed: %v", err)
	}
	defer CloseFiles(parents)

	leafDir := windows.Handle(parents[len(parents)-1].Fd())
	if _, err := OpenRelative(leafDir, "missing.txt", RelativeOpenSpec{
		Access:      windows.GENERIC_READ | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     windows.FILE_NON_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT,
	}); !IsNotExist(err) {
		t.Fatalf("OpenRelative(missing) err = %v, want IsNotExist", err)
	}

	hA, idA := openRelativeFileForTest(t, leafDir, "a.txt", share)
	defer windows.CloseHandle(hA)
	hB, idB := openRelativeFileForTest(t, leafDir, "b.txt", share)
	if !idA.SameFile(idB) {
		_ = windows.CloseHandle(hB)
		t.Fatalf("expected hard-linked files to share identity: %+v vs %+v", idA, idB)
	}
	if idA.NumberOfLinks != 2 || idA.Size != int64(len("hello-winfs")) || idA.IsDir() || idA.IsReparsePoint() {
		_ = windows.CloseHandle(hB)
		t.Fatalf("unexpected FileIdentity for hard-linked file: %+v", idA)
	}
	_ = windows.CloseHandle(hB)

	hDel, err := OpenRelative(leafDir, "b.txt", RelativeOpenSpec{
		Access:      windows.DELETE | windows.SYNCHRONIZE,
		Share:       share,
		Disposition: windows.FILE_OPEN,
		Options:     windows.FILE_NON_DIRECTORY_FILE,
	})
	if err != nil {
		t.Fatalf("OpenRelative(b.txt DELETE) failed: %v", err)
	}
	if err := MarkDeleteByHandle(hDel); err != nil {
		_ = windows.CloseHandle(hDel)
		t.Fatalf("MarkDeleteByHandle failed: %v", err)
	}
	_ = windows.CloseHandle(hDel)
	if _, err := os.Stat(fileB); !os.IsNotExist(err) {
		t.Fatalf("expected b.txt deleted after MarkDeleteByHandle, stat err=%v", err)
	}
}

func TestResolveExistingPathJunctionAndLongPath(t *testing.T) {
	root := t.TempDir()
	targetDir := filepath.Join(root, "target-dir")
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	juncDir := filepath.Join(root, "link-dir")
	createTestJunction(t, juncDir, targetDir)

	resolvedTarget, err := ResolveExistingPath(targetDir)
	if err != nil {
		t.Fatalf("ResolveExistingPath(targetDir) failed: %v", err)
	}
	resolvedJunc, err := ResolveExistingPath(juncDir)
	if err != nil {
		t.Fatalf("ResolveExistingPath(juncDir) failed: %v", err)
	}
	if !strings.EqualFold(resolvedJunc, resolvedTarget) {
		t.Fatalf("junction resolved to %q, want %q", resolvedJunc, resolvedTarget)
	}
	if strings.HasPrefix(resolvedJunc, `\\?\`) {
		t.Fatalf("expected \\\\?\\ prefix stripped, got %q", resolvedJunc)
	}

	if _, err := ResolveExistingPath(filepath.Join(root, "no-such-path")); !IsNotExist(err) {
		t.Fatalf("expected IsNotExist for missing path, got %v", err)
	}

	// Build a real directory deeper than LongPathThreshold (248 chars) using extended-length APIs.
	deep := targetDir
	seg := strings.Repeat("segment1234567890", 3) // 51 chars
	for len(deep) < LongPathThreshold+30 {
		deep = filepath.Join(deep, seg)
		if err := os.MkdirAll(ToExtendedPath(deep), 0700); err != nil {
			t.Fatalf("MkdirAll(%q) len=%d failed: %v", deep, len(deep), err)
		}
	}
	deepFile := filepath.Join(deep, "leaf.txt")
	if err := os.WriteFile(ToExtendedPath(deepFile), []byte("deep"), 0600); err != nil {
		t.Fatalf("WriteFile long path failed: %v", err)
	}
	resolvedDeep, err := ResolveExistingPath(deepFile)
	if err != nil {
		t.Fatalf("ResolveExistingPath(long path len=%d) failed: %v", len(deepFile), err)
	}
	if strings.HasPrefix(resolvedDeep, `\\?\`) || !strings.HasSuffix(strings.ToLower(resolvedDeep), `\leaf.txt`) {
		t.Fatalf("unexpected resolved long path: %q", resolvedDeep)
	}
}
