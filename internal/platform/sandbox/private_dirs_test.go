package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNestedPrivateRootAndLocalWorkspace(t *testing.T) {
	repo := t.TempDir()
	private := filepath.Join(repo, "data", "node")
	work := filepath.Join(private, "workspace")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	roots := []ProtectedDir{{Label: "node", Path: private}}
	for _, sample := range []struct {
		root, dir, relative string
		denied              bool
	}{
		{repo, "", "data/node/note.md", true},
		{repo, "data", "./node/note.md", true},
		{repo, "data", "./other/note.md", false},
		{repo, "", filepath.Join(private, "note.md"), true},
		{work, "", "docs/note.md", false},
		{work, "", "../note.md", true},
	} {
		_, bad := CheckSensitiveReferencesAt(sample.relative, sample.root, "", sample.dir, roots)
		if bad != sample.denied {
			t.Errorf("%+v: got denied=%v", sample, bad)
		}
	}
	if _, err := ResolveEscalatedWorkdir(repo, "data/node", nil, true, roots); Code(err) != "sensitive_path_denied" {
		t.Fatalf("nested home allowed as working directory: %v", err)
	}
}

func TestPrivateLocationsFollowProfile(t *testing.T) {
	root := t.TempDir()
	for _, env := range []string{"APPDATA", "LOCALAPPDATA", "ProgramData", "USERPROFILE", "HOME"} {
		t.Setenv(env, root)
	}
	dirs := DefaultProtectedDirs(t.TempDir())
	for _, child := range []string{"Asterhand", "Microsoft/Protect", "Microsoft/Credentials", "Tailscale", ".codex", ".claude"} {
		if _, bad := PathTargetsProtected(filepath.Join(root, child), root, "", dirs); !bad {
			t.Error("missing private location", child)
		}
	}
}

func TestProgramDataTokensMatchProtectedRoots(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PROGRAMDATA", root)
	t.Setenv("ProgramData", root)
	dirs := DefaultProtectedDirs(t.TempDir())
	for _, token := range []string{"%ProgramData%", "$env:ProgramData"} {
		expanded := expandKnownPathTokens(token)
		if expanded != root {
			t.Errorf("%s did not resolve to the configured directory", token)
		}
		if _, denied := CheckSensitiveReferencesAt(token+"/Tailscale", t.TempDir(), "", "", dirs); !denied {
			t.Errorf("protected subdirectory not recognized for %s", token)
		}
	}
}

func TestDefaultProtectedDirsIncludesExtraHomes(t *testing.T) {
	home := t.TempDir()
	extra := t.TempDir()
	dirs := DefaultProtectedDirs(home, extra)
	if _, bad := PathTargetsProtected(filepath.Join(extra, "peer", "asterhand.db"), t.TempDir(), "", dirs); !bad {
		t.Fatal("extra protected home was not blocked by PathTargetsProtected")
	}
	if _, denied := CheckSensitiveReferencesAt(filepath.Join(extra, "config.json"), t.TempDir(), "", "", dirs); !denied {
		t.Fatal("extra protected home was not blocked by CheckSensitiveReferencesAt")
	}
}
