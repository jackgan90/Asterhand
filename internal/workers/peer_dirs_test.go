package workers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestWorkerNodeDataWithinRepo(t *testing.T) {
	root := t.TempDir()
	private := filepath.Join(root, "data", "node")
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := harnesses.ValidateWorkspacePath(root, private); err != nil {
		t.Fatal(err)
	}
	if _, err := harnesses.ValidateWorkspacePath(private, private); err == nil {
		t.Fatal("private directory selected")
	}
	for _, sample := range []struct {
		dir, path string
		denied    bool
	}{
		{"", "data/node/notes.md", true},
		{"data", "node/notes.md", true},
		{"data", "project/notes.md", false},
		{"data/node", "", true},
	} {
		got := EvaluateInteractionRisk(private, root, harnesses.AccessWorkspaceWrite, InteractionRequest{Workdir: sample.dir, Command: "inspect " + sample.path})
		if got.HardRedline != sample.denied {
			t.Errorf("%+v: %+v", sample, got)
		}
	}
}
