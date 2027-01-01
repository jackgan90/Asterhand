//go:build windows

package managementhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
	"github.com/jackgan90/Asterhand/internal/testutil/ntfsfixture"
	"golang.org/x/sys/windows"
)

type inspectionDispatcher struct {
	queued  chan func()
	worker  uint32
	closing bool
}

func (d *inspectionDispatcher) Dispatch(_ context.Context, fn func()) error {
	d.worker = windows.GetCurrentThreadId()
	d.queued <- fn
	return nil
}

func (d *inspectionDispatcher) Done() <-chan struct{}   { return nil }
func (d *inspectionDispatcher) Closing() bool           { return d.closing }
func (d *inspectionDispatcher) NotifyFailure(err error) { panic(err) }

func TestManagementDropInspectionOffSTA(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	sta := windows.GetCurrentThreadId()
	root, public := t.TempDir(), t.TempDir()
	path := filepath.Join(public, "item.txt")
	if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		paths   []string
		closing bool
	}{
		{"metadata", []string{public, path}, false},
		{"protected", []string{path, root}, false},
		{"late", []string{path}, true},
	} {
		r := &role{files: selections{roots: privatedirs.SelectionRoots(root)}}
		d := &inspectionDispatcher{queued: make(chan func(), 1)}
		m := ipc.Message{Type: ipc.NativeDrag, ID: "drop"}
		var replied bool
		r.inspectAsync(d, m, tc.paths, func(msg ipc.Message, err error) {
			replied = true
			if tc.name == "protected" {
				if key, _, _ := i18n.ErrorDetails(err); key != "err.management.protected" {
					t.Fatalf("protected drop: %v", err)
				}
				return
			}
			var v ipc.Selection
			if err != nil || msg.Type != ipc.NativeDrag || json.Unmarshal(msg.Payload, &v) != nil ||
				len(v.Items) != 2 || !v.Items[0].Directory || v.Items[1].Size != 4 || len(r.files.pending[m.ID].paths) != 2 {
				t.Fatalf("wrong selection: %s, %v", msg.Payload, err)
			}
		})
		var busy string
		r.inspectAsync(d, m, tc.paths, func(_ ipc.Message, err error) { busy, _, _ = i18n.ErrorDetails(err) })
		if busy != "err.app.picker_busy" || replied || len(r.files.pending) != 0 {
			t.Fatalf("%s: second inspection not bounded or premature STA mutation", tc.name)
		}
		select {
		case finish := <-d.queued:
			if d.worker == sta {
				t.Fatal("inspection ran on the STA")
			}
			d.closing = tc.closing
			finish()
		case <-time.After(5 * time.Second):
			t.Fatal("no completion dispatched")
		}
		if r.inspecting || replied == tc.closing || (tc.name != "metadata" && len(r.files.pending) != 0) {
			t.Fatalf("%s: reply=%t, pending=%d", tc.name, replied, len(r.files.pending))
		}
	}
}

func TestManagementDropRootAliases(t *testing.T) {
	long, short := ntfsfixture.Directory(t, t.TempDir())
	for _, tc := range []struct{ root, dropped string }{{short, long}, {long, short}} {
		s := selections{roots: privatedirs.SelectionRoots(tc.root)}
		m, err := s.inspectAndStage(ipc.NativeDrag, "drop", []string{tc.dropped}, false, time.Now())
		key, _, _ := i18n.ErrorDetails(err)
		if key != "err.management.protected" || m.Payload != nil || len(s.pending) != 0 {
			t.Fatalf("protected root %q, dropped %q: %+v, %v", tc.root, tc.dropped, m, err)
		}
	}
}
