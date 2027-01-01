package managementhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

func (s *selections) inspectAndStage(kind, id string, paths []string, script bool, now time.Time) (ipc.Message, error) {
	m := ipc.Message{Type: kind, ID: id}
	if script {
		m.Op = "commands.pick_script"
	}
	v, err := inspectSelection(s.roots, paths, m, nil)
	if err != nil {
		return ipc.Message{}, err
	}
	return s.stage(v, now)
}

func TestManagementProtectedRootsCoverScriptsFilesAndDrops(t *testing.T) {
	dir := t.TempDir()
	group := filepath.Join(dir, "dev")
	self, sibling := filepath.Join(group, "A"), filepath.Join(group, "B")
	production := filepath.Join(dir, "production")
	public := filepath.Join(dir, "dev-public")
	for _, root := range []string{self, sibling, production, public} {
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "run.ps1"), []byte("exit 0"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := selections{roots: privatedirs.SelectionRoots(self, group, production)}
	now := time.Unix(100, 0)
	for _, root := range []string{self, sibling, production} {
		pwsh := filepath.Join(root, "run.ps1")
		for _, tc := range []struct {
			kind   string
			script bool
			paths  []string
		}{
			{ipc.FilePick, true, []string{pwsh}},
			{ipc.FilePick, false, []string{root}},
			{ipc.FilePick, false, []string{pwsh}},
			{ipc.NativeDrag, false, []string{filepath.Join(public, "run.ps1"), pwsh}},
			{ipc.NativeDrag, false, []string{dir}},
		} {
			m, err := s.inspectAndStage(tc.kind, "rejected", tc.paths, tc.script, now)
			key, _, _ := i18n.ErrorDetails(err)
			if key != "err.management.protected" || m.Payload != nil || len(s.pending) != 0 {
				t.Fatalf("unexpected %s result: %+v, %v", tc.kind, m, err)
			}
		}
	}
	path := filepath.Join(public, "run.ps1")
	wantPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.inspectAndStage(ipc.FilePick, "allowed", []string{path}, true, now)
	var v ipc.Selection
	if err != nil || json.Unmarshal(m.Payload, &v) != nil || !strings.EqualFold(v.Path, wantPath) || !v.Script {
		t.Fatalf("want script %q, got %+v, %v", wantPath, v, err)
	}
}

func TestManagementNativeReferencesStayLocalAndExpire(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "project.txt")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	wantPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	s := selections{roots: privatedirs.SelectionRoots(t.TempDir())}
	now := time.Unix(100, 0)
	for _, kind := range []string{ipc.NativeDrag, ipc.FilePick} {
		m, err := s.inspectAndStage(kind, kind, []string{dir, path}, false, now)
		if err != nil {
			t.Fatal(err)
		}
		var v ipc.Selection
		if json.Unmarshal(m.Payload, &v) != nil || len(v.Items) != 2 || !v.Items[0].Directory || v.Items[1].Size != 4 ||
			v.Items[1].Name != "project.txt" || v.Items[1].RefID != "" || v.Path != "" || strings.Contains(string(m.Payload), filepath.Base(filepath.Dir(dir))) {
			t.Fatalf("unexpected native metadata: %s", m.Payload)
		}
		v.Items[0].RefID = "one"
		v.Items[1].RefID = "two"
		if kind == ipc.NativeDrag {
			v.DropRefID = "drop"
		}
		m.Payload = ipc.Body(v)
		if _, err = s.bind(m, now); err != nil {
			t.Fatal(err)
		}
		if got := s.refs["two"].paths; len(got) != 1 || !strings.EqualFold(got[0], wantPath) {
			t.Fatalf("want file reference to %q, got %q", wantPath, got)
		}
		if _, err = s.bind(m, now); err == nil {
			t.Fatal("duplicate grant accepted")
		}
		s.prune(now.Add(referenceLifetime))
		if len(s.refs) != 0 {
			t.Fatal("stale reference survived")
		}
	}
}
