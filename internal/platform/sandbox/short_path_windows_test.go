//go:build windows

package sandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/testutil/ntfsfixture"
)

func TestShortPathProtectedRootsAndWorkspaceGrants(t *testing.T) {
	long, short := ntfsfixture.Directory(t, t.TempDir())
	for _, dir := range []string{"workspace", "workspace-other"} {
		if err := os.Mkdir(filepath.Join(long, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, root := range []string{short, long} {
		protected := []ProtectedDir{{Label: "node", Path: root}}
		ws := filepath.Join(root, "workspace")
		for _, base := range []string{short, long} {
			for _, tc := range []struct {
				name string
				deny bool
			}{
				{"workspace/new/note.txt", false},
				{"workspace-other/note.txt", true},
				{"config.json", true},
			} {
				path := filepath.Join(base, tc.name)
				if _, bad := PathTargetsProtected(path, ws, "", protected); bad != tc.deny {
					t.Fatalf("root %q, target %q: denied=%t", root, path, bad)
				}
				if _, bad := CheckSensitiveReferences("type \""+path+"\"", ws, "", protected); bad != tc.deny {
					t.Fatalf("root %q, command target %q: denied=%t", root, path, bad)
				}
			}
			if _, err := ResolveEscalatedWorkdir(ws, filepath.Join(base, "workspace-other"), nil, true, protected); Code(err) != "sensitive_path_denied" {
				t.Fatalf("accepted sibling under %q: %v", base, err)
			}
		}
	}
}
