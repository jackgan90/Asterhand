//go:build windows

// Package ntfsfixture builds real filesystem aliases for Windows integration tests.
package ntfsfixture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Directory returns the long name and the actual DOS name of the same
// directory. Volumes without short-name creation cannot supply this fixture.
func Directory(t *testing.T, parent string) (long, short string) {
	t.Helper()
	dir := filepath.Join(parent, "Asterhand alias fixture")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	long, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		t.Fatalf("GetShortPathName: %d, %v", n, err)
	}
	short = windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(short), filepath.Base(long)) {
		t.Skip("test volume did not assign an NTFS 8.3 alias")
	}
	return long, short
}
