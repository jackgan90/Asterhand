package winfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripExtendedPrefix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`\\?\C:\Users\demo\file.txt`, `C:\Users\demo\file.txt`},
		{`\\?\UNC\server\share\dir\file.txt`, `\\server\share\dir\file.txt`},
		{`C:\Users\demo\file.txt`, `C:\Users\demo\file.txt`},
		{`\\.\pipe\asterhand`, `\\.\pipe\asterhand`},
		{"", ""},
	}
	for _, tc := range cases {
		if got := StripExtendedPrefix(tc.in); got != tc.want {
			t.Errorf("StripExtendedPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestToExtendedPath(t *testing.T) {
	shortDrive := `C:\` + strings.Repeat("a", LongPathThreshold-4)
	if len(shortDrive) != LongPathThreshold-1 {
		t.Fatalf("unexpected shortDrive len %d", len(shortDrive))
	}
	if got := ToExtendedPath(shortDrive); got != shortDrive {
		t.Fatalf("short path modified: got %q", got)
	}

	longDrive := `C:\` + strings.Repeat("a", LongPathThreshold-3)
	if len(longDrive) != LongPathThreshold {
		t.Fatalf("unexpected longDrive len %d", len(longDrive))
	}
	if got := ToExtendedPath(longDrive); got != `\\?\`+longDrive {
		t.Fatalf("long drive path = %q, want %q", got, `\\?\`+longDrive)
	}
	if got := ToExtendedPath(`\\?\` + longDrive); got != `\\?\`+longDrive {
		t.Fatalf("already-prefixed path double-prefixed: %q", got)
	}

	longUNC := `\\fileserver\share\` + strings.Repeat("b", LongPathThreshold)
	wantUNC := `\\?\UNC\fileserver\share\` + strings.Repeat("b", LongPathThreshold)
	if got := ToExtendedPath(longUNC); got != wantUNC {
		t.Fatalf("long UNC = %q, want %q", got, wantUNC)
	}

	longDevice := `\\.\` + strings.Repeat("c", LongPathThreshold)
	if got := ToExtendedPath(longDevice); got != longDevice {
		t.Fatalf("device path modified: %q", got)
	}

	longRel := strings.Repeat("d", LongPathThreshold+10)
	if got := ToExtendedPath(longRel); got != longRel {
		t.Fatalf("relative path modified: %q", got)
	}
}

func TestIsNotExist(t *testing.T) {
	if IsNotExist(nil) {
		t.Fatal("IsNotExist(nil) = true")
	}
	if !IsNotExist(os.ErrNotExist) {
		t.Fatal("IsNotExist(os.ErrNotExist) = false")
	}
	if IsNotExist(errors.New("other error")) {
		t.Fatal("IsNotExist(other) = true")
	}
}

func TestAtomicWriteFileModesAndTempDir(t *testing.T) {
	base := t.TempDir()
	targetDir := filepath.Join(base, "data")
	stageDir := filepath.Join(base, "stage")
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(targetDir, "state.json")
	if err := AtomicWriteFile(target, []byte(`{"v":1}`), 0600); err != nil {
		t.Fatalf("initial AtomicWriteFile rename failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != `{"v":1}` {
		t.Fatalf("read initial: got=%q err=%v", string(got), err)
	}

	// Overwrite with external staging directory and custom pattern.
	if err := AtomicWriteFile(
		target,
		[]byte(`{"v":2}`),
		0600,
		WithTempDir(stageDir),
		WithTempPattern(".custom-stage-*"),
	); err != nil {
		t.Fatalf("overwrite with custom temp dir failed: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != `{"v":2}` {
		t.Fatalf("read v2: got=%q err=%v", string(got), err)
	}
	if entries, err := os.ReadDir(stageDir); err != nil || len(entries) != 0 {
		t.Fatalf("expected stageDir empty after commit, entries=%v err=%v", entries, err)
	}

	// Overwrite using ReplaceWriteThrough mode.
	if err := AtomicWriteFile(
		target,
		[]byte(`{"v":3}`+"\n"),
		0600,
		WithTempPattern(".prefs-*"),
		WithReplaceMode(ReplaceWriteThrough),
	); err != nil {
		t.Fatalf("ReplaceWriteThrough failed: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "{\"v\":3}\n" {
		t.Fatalf("read v3: got=%q err=%v", string(got), err)
	}

	// Failed rename into missing destination directory cleans up staged temp file.
	missingTarget := filepath.Join(base, "does-not-exist", "out.json")
	if err := AtomicWriteFile(missingTarget, []byte("x"), 0600, WithTempDir(stageDir)); err == nil {
		t.Fatal("expected error writing into missing destination dir")
	}
	if entries, err := os.ReadDir(stageDir); err != nil || len(entries) != 0 {
		t.Fatalf("expected temp file cleaned up on error, entries=%v err=%v", entries, err)
	}
}
