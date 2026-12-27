//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/testutil/ntfsfixture"
)

func TestShortWorkspaceRootStillRejectsChildAliases(t *testing.T) {
	long, short := ntfsfixture.Directory(t, t.TempDir())
	s, err := Open(short, t.TempDir(), "short-root")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.RuntimeStopped() })
	if err := s.Configure(true, "policy"); err != nil {
		t.Fatal(err)
	}
	child, alias := ntfsfixture.Directory(t, long)
	path := filepath.Base(child) + "/new/note.txt"
	if _, err := s.Mutate("create", Scope{Policy: "policy"}, []Mutation{{
		Action: "write", Path: path, Expected: MissingRevision, Content: "inside",
	}}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(child, "new", "note.txt")); err != nil || string(got) != "inside" {
		t.Fatalf("read by long name: %q, %v", got, err)
	}
	if _, err := s.Read(filepath.Base(alias)+"/new/note.txt", "", 0); Code(err) != "invalid_path" {
		t.Fatalf("expected invalid_path for a child alias, got %v", err)
	}
}
