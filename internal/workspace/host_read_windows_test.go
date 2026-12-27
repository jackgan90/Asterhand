//go:build windows

package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/transport"
	"golang.org/x/sys/windows"
)

func writeHostFixture(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func hostJunction(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Mkdir(from, 0700); err != nil {
		t.Fatal(err)
	}
	if err := makeJunctionInPlace(from, to); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(from) })
}

func endHostCall(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, err := s.End(id, "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestHostReadRuntimeStoppedDrainsIO(t *testing.T) {
	for _, tool := range []string{"read_file", "list_dir", "search_files"} {
		t.Run(tool, func(t *testing.T) {
			exerciseHostReadRuntimeStop(t, tool)
		})
	}
}

func TestHostReadRuntimeStoppedStopsDetachedScriptBeforeDrain(t *testing.T) {
	s, scope := testTurnService(t)
	sessionID := startDetachedScriptForTest(t, s, scope, "background", "Start-Sleep -Seconds 30", 50)
	proc := s.exec.SessionProcess(sessionID)
	if proc == nil {
		t.Fatal("detached script did not start")
	}

	file := filepath.Join(t.TempDir(), "external.txt")
	writeHostFixture(t, file, []byte("outside read"))
	op := testBeginTurnCall(t, s, scope, "blocked-read", "read-batch", 0, "read_file", nil, file, 0)
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	s.SetIOHook(func(id, _ string, _ Effect, _ string) {
		if id == op.ID {
			close(entered)
			<-resume
		}
	})
	ioDone := make(chan error, 1)
	go func() {
		_, err := s.NativeRead(op.ID, file)
		ioDone <- err
	}()
	waitWebSignal(t, entered)
	select {
	case <-proc.Done():
		t.Fatal("detached script exited before runtime stop")
	default:
	}

	stopDone := make(chan error, 1)
	go func() { stopDone <- s.RuntimeStopped() }()
	select {
	case <-proc.Done():
		if info := proc.ExitInfo(); !info.Exited || info.Reason != "runtime_stopped" {
			t.Errorf("unexpected detached script exit: %+v", info)
		}
		assertRuntimeStopRetainsHostClaim(t, s, op.ID, stopDone)
	case <-time.After(5 * time.Second):
		t.Error("runtime stop did not stop detached script while the host read was blocked")
	}
	release()
	for _, pending := range []<-chan error{ioDone, stopDone} {
		select {
		case err := <-pending:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("runtime stop or Go read did not finish")
		}
	}
}

func exerciseHostReadRuntimeStop(t *testing.T, tool string) {
	t.Helper()
	s, scope := testTurnService(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "external.txt")
	writeHostFixture(t, file, []byte("outside read"))
	target := dir
	if tool == "read_file" {
		target = file
	}
	op, err := s.BeginContext(t.Context(), Begin{ID: "active-read", Scope: scope, Tool: tool, Path: target, Fingerprint: "read"})
	if err != nil {
		t.Fatal(err)
	}

	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	s.SetIOHook(func(id, _ string, _ Effect, path string) {
		if id == op.ID && path == filepath.ToSlash(target) {
			close(entered)
			<-resume
		}
	})
	ioDone := make(chan error, 1)
	go func() {
		switch tool {
		case "read_file":
			_, err := s.NativeRead(op.ID, target)
			ioDone <- err
		case "list_dir":
			_, err := s.ReadDirectoryWithCall(op.ID, target)
			ioDone <- err
		case "search_files":
			_, err := s.SearchWithCall(op.ID, target, "outside", "", true, true)
			ioDone <- err
		}
	}()
	waitWebSignal(t, entered)
	stopDone := make(chan error, 1)
	go func() { stopDone <- s.RuntimeStopped() }()
	assertRuntimeStopRetainsHostClaim(t, s, op.ID, stopDone)
	if err := s.AcquireTurn("too-early", scope.Policy); Code(err) != "busy" {
		t.Fatalf("turn admitted before drain: %v", err)
	}
	release()
	for _, pending := range []<-chan error{ioDone, stopDone} {
		select {
		case err := <-pending:
			if err != nil && (pending == stopDone || Code(err) != "cancelled") {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("runtime stop or Go read did not finish")
		}
	}
	if got, err := s.Operation(op.ID); err != nil || got.State != "cancelled" || got.Detail != "runtime_stopped" || got.Phase != PhaseTerminal {
		t.Fatalf("interrupted read receipt: %+v %v", got, err)
	}
	if status := s.Status(); !status.Ready || status.Busy {
		t.Fatalf("workspace not ready after drain: %+v", status)
	}
	if err := s.AcquireTurn("next-turn", scope.Policy); err != nil {
		t.Fatalf("next turn refused: %v", err)
	}
}

func assertRuntimeStopRetainsHostClaim(t *testing.T, s *Service, id string, stopDone <-chan error) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		s.sched.mu.Lock()
		e := s.sched.entries[id]
		changed := s.sched.notify
		if e != nil && e.admissionClosed {
			retained := e.granted && e.inflight == 1 &&
				slices.ContainsFunc(e.plan.Claims, func(c ResourceClaim) bool { return c.Root == HostReadRoot })
			s.sched.mu.Unlock()
			if !retained {
				t.Fatal("stopped without retaining the in-flight host read claim")
			}
			return
		}
		s.sched.mu.Unlock()
		select {
		case err := <-stopDone:
			t.Fatalf("RuntimeStopped returned before Go I/O drained: %v", err)
		case <-timeout:
			t.Fatal("runtime stop did not close read admission")
		case <-changed:
		}
	}
}

func TestHostReadOpenCancelsInterruptedReceipts(t *testing.T) {
	s, scope := testTurnService(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "external.txt")
	writeHostFixture(t, file, []byte("outside read"))
	for tool, target := range map[string]string{"read_file": file, "list_dir": dir, "search_files": dir} {
		testBeginTurnCall(t, s, scope, tool, tool, 0, tool, nil, target, 0)
	}
	reopened, err := Open(s.root, s.journal, s.id)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.RuntimeStopped()
	for _, tool := range []string{"read_file", "list_dir", "search_files"} {
		op, err := reopened.Operation(tool)
		if err != nil || op.State != "cancelled" || op.Detail != "runtime_stopped" || op.Phase != PhaseTerminal {
			t.Fatalf("%s recovery: %+v %v", tool, op, err)
		}
		data, err := os.ReadFile(filepath.Join(s.journal, tool+".json"))
		if err != nil || !containsJSONState(data, "cancelled") {
			t.Fatalf("%s recovery was not persisted: %v", tool, err)
		}
	}
	if err := reopened.Configure(true, scope.Policy); err != nil {
		t.Fatal(err)
	}
	if status := reopened.Status(); !status.Ready || status.Busy {
		t.Fatalf("interrupted reads blocked recovered workspace: %+v", status)
	}
}

func TestHostReadToolsInBothModes(t *testing.T) {
	for _, mode := range []string{config.ExecutionModeStandard, config.ExecutionModeTurbo} {
		t.Run(mode, func(t *testing.T) {
			s, scope := testTurnService(t)
			s.ConfigureTrust(mode, "host-fixture", nil)
			dir := filepath.Join(filepath.Dir(s.root), "Host Documents")
			t.Setenv("USERPROFILE", dir)
			exerciseHostTextReads(t, s, scope, dir)
			exerciseHostMediaReads(t, s, scope, dir)
			if err := s.ReleaseTurn(scope.Turn, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func exerciseHostTextReads(t *testing.T, s *Service, scope Scope, dir string) {
	t.Helper()
	note := filepath.Join(dir, "report.doccodex")
	writeHostFixture(t, note, []byte("host quartz text"))
	alias := filepath.Join(dir, "hardlink.txt")
	if err := os.Link(note, alias); err != nil {
		t.Fatal(err)
	}
	open, err := os.Open(note)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	const homePath = `~\hardlink.txt`
	read := testBeginTurnCall(t, s, scope, "read", "read-batch", 0, "read_file", nil, homePath, 0)
	data, err := s.NativeRead(read.ID, homePath)
	if err != nil || string(data) != "host quartz text" {
		t.Fatalf("host hard link read: %q %v", data, err)
	}
	stat, err := s.StatWithCall(read.ID, alias)
	if err != nil || stat.Path != filepath.ToSlash(alias) || stat.Type != "file" {
		t.Fatalf("host stat: %+v %v", stat, err)
	}
	endHostCall(t, s, read.ID)
	link := filepath.Join(filepath.Dir(dir), "ordinary-junction")
	hostJunction(t, link, dir)
	list := testBeginTurnCall(t, s, scope, "list", "list-batch", 0, "list_dir", nil, link, 0)
	entries, err := s.ReadDirectoryWithCall(list.ID, link)
	if err != nil || len(entries) != 2 || entries[1].Path != filepath.ToSlash(filepath.Join(link, "report.doccodex")) {
		t.Fatalf("host list via junction: %+v %v", entries, err)
	}
	endHostCall(t, s, list.ID)
	base := "../Host Documents"
	search := testBeginTurnCall(t, s, scope, "search", "search-batch", 0, "search_files", nil, base, 0)
	page, err := s.SearchWithCall(search.ID, base, "quartz", "", true, true)
	if err != nil || len(page.Items) != 2 || page.Items[1].Path != filepath.ToSlash(note) {
		t.Fatalf("host content search: %+v %v", page, err)
	}
	endHostCall(t, s, search.ID)
}

func exerciseHostMediaReads(t *testing.T, s *Service, scope Scope, dir string) {
	t.Helper()
	image := filepath.Join(dir, "image.png")
	pdf := filepath.Join(dir, "report.pdf")
	writeHostFixture(t, image, pngMagic)
	writeHostFixture(t, pdf, []byte("%PDF-1.5\nexternal fixture"))
	writeMediaFixture(t, s, "inside.png", pngMagic, 0)
	s.runPDF = func(_ context.Context, _ pdfRuntime, _ pdfOptions, data []byte) (json.RawMessage, error) {
		if string(data) != "%PDF-1.5\nexternal fixture" {
			return nil, fmt.Errorf("unexpected PDF fixture data")
		}
		return json.RawMessage("{\"pages\":1}"), nil
	}
	tr := transport.NewDirectTransport(wrapBridgeService(s))
	pdfReq := registerMediaFixture(t, s, scope, "pdf", readPDFTool, pdf)
	acquireWebFixture(t, s, pdfReq, pdfReq.Fingerprint)
	if value, err := tr.Call(t.Context(), pdfReq); err != nil || string(value.(json.RawMessage)) != "{\"pages\":1}" {
		t.Fatalf("external PDF: %+v %v", value, err)
	}
	endHostCall(t, s, pdfReq.ID)
	imageReq := registerMediaFixture(t, s, scope, "image", readImageTool, image, "inside.png")
	acquireWebFixture(t, s, imageReq, imageReq.Fingerprint)
	for _, source := range []string{"~/image.png", filepath.Join(s.root, "inside.png")} {
		imageReq.Path = source
		if result, err := tr.Call(t.Context(), imageReq); err != nil || result.(mediaReadResult).MIMEType != "image/png" {
			t.Fatalf("mixed images: %+v %v", result, err)
		}
	}
	endHostCall(t, s, imageReq.ID)
}

func TestHostReadRejectsInvalidAndSensitivePaths(t *testing.T) {
	s, scope := testTurnService(t)
	base := t.TempDir()
	t.Setenv("USERPROFILE", base)
	private := filepath.Join(base, "node-private")
	s.SetHomeRoot(private)
	secret := filepath.Join(base, ".ssh", "fixture")
	writeHostFixture(t, secret, []byte("fake key"))
	writeHostFixture(t, filepath.Join(private, "private.txt"), []byte("fake state"))
	protectLink := filepath.Join(base, "protected-link")
	hostJunction(t, protectLink, filepath.Dir(secret))
	wsLink := filepath.Join(base, "workspace-link")
	hostJunction(t, wsLink, s.root)
	for name, code := range map[string]string{
		`\\example\share\x.txt`: "invalid_path", "//example/share/x.txt": "invalid_path",
		`\\.\C:\device.txt`: "invalid_path", `\\?\C:\device.txt`: "invalid_path",
		"C:relative": "invalid_path", "C:/x:ads": "invalid_path", "file:///C:/x": "invalid_path",
		"http://example/x": "invalid_path", "C:/NUL/../ordinary": "invalid_path",
		"C:/COM¹.txt": "invalid_path", "a\x7f.txt": "invalid_path", string([]byte{255}): "invalid_path",
		strings.Repeat("x", 1025): "invalid_path", "/drive-relative": "invalid_path",
		secret: "sensitive_path_denied", "~/node-private/private.txt": "sensitive_path_denied",
		filepath.Join(protectLink, "fixture"): "sensitive_path_denied",
		filepath.Join(wsLink, "note.txt"):     "unsafe_link",
	} {
		if _, err := resolveReadTarget(s.root, private, name, false); Code(err) != code {
			t.Errorf("resolve %q: %v, want %s", name, err, code)
		}
	}
	for _, tool := range []string{"read_file", "list_dir", "search_files", "read_pdf", "read_image"} {
		item := SealItem{ID: tool, Tool: tool, Fingerprint: tool, Path: secret}
		if tool == "read_image" {
			item.Path, item.Targets = "", []Target{{Path: secret}}
		}
		req := registerHostSeal(t, s, scope, item)
		if _, err := s.Acquire(t.Context(), req.ID, req.Fingerprint); Code(err) != "sensitive_path_denied" {
			t.Errorf("%s proceeded with protected path: %v", tool, err)
		}
	}
}

func TestHostReadHandleRechecksFinalPathAndSubtree(t *testing.T) {
	s, _ := testService(t)
	base := t.TempDir()
	private := filepath.Join(base, "private")
	outside := filepath.Join(base, "outside")
	link := filepath.Join(base, "link")
	for _, dir := range []string{private, outside, link} {
		writeHostFixture(t, filepath.Join(dir, "note.txt"), []byte("fixture"))
	}
	t.Run("file symlink to protected path", func(t *testing.T) {
		alias := filepath.Join(base, "alias.txt")
		if err := os.Symlink(filepath.Join(private, "note.txt"), alias); err != nil {
			t.Skipf("Windows symbolic-link creation unavailable: %v", err)
		}
		if _, err := resolveReadTarget(s.root, private, alias, false); Code(err) != "sensitive_path_denied" {
			t.Fatalf("protected symbolic link accepted: %v", err)
		}
	})
	sealed, err := resolveReadTarget(s.root, private, filepath.Join(link, "note.txt"), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(link, "note.txt")); err != nil {
		t.Fatal(err)
	}
	if err := makeJunctionInPlace(link, private); err != nil {
		t.Fatal(err)
	}
	if f, err := openHostReadFile(s.root, private, sealed.Abs, sealed.Key, ""); Code(err) != "sensitive_path_denied" {
		if f != nil {
			f.Close()
		}
		t.Fatalf("protected target escaped handle check: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	hostJunction(t, link, outside)
	for _, keys := range [][2]string{{sealed.Key, ""}, {"", hostPathKey(link)}} {
		if f, err := openHostReadFile(s.root, private, sealed.Abs, keys[0], keys[1]); Code(err) != "unsafe_link" {
			if f != nil {
				f.Close()
			}
			t.Errorf("changed identity or escaped subtree: %v", err)
		}
	}
	if f, err := openHostReadDir(s.root, private, filepath.Join(outside, "note.txt"), "", ""); Code(err) != "invalid_directory" {
		if f != nil {
			f.Close()
		}
		t.Fatalf("file opened as directory: %v", err)
	}
}

func TestHostReadJunctionBackIntoWorkspaceInsideHomeRoot(t *testing.T) {
	s, _ := testService(t)
	homeRoot := filepath.Dir(s.root)
	s.SetHomeRoot(homeRoot)
	writeMediaFixture(t, s, "note.txt", []byte("workspace fixture"), 0)
	outside := t.TempDir()
	alias := filepath.Join(outside, "workspace-link")
	hostJunction(t, alias, s.root)
	name := filepath.Join(alias, "note.txt")
	if _, err := resolveReadTarget(s.root, homeRoot, name, false); Code(err) != "unsafe_link" {
		t.Fatalf("resolve external link back into protected workspace: %v", err)
	}
	f, err := openHostReadFile(s.root, homeRoot, name, "", "")
	if f != nil {
		f.Close()
	}
	if Code(err) != "unsafe_link" {
		t.Fatalf("final handle back into protected workspace: %v", err)
	}
}

func TestHostNativeReadReportsMissingFilesDirectoriesAndSizeLimit(t *testing.T) {
	s, scope := testTurnService(t)
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	writeHostFixture(t, big, nil)
	if err := os.Truncate(big, MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	for i, test := range []struct{ path, code string }{
		{path: filepath.Join(dir, "missing.txt"), code: "not_found"},
		{path: dir, code: "not_file"},
		{path: big, code: "file_too_large"},
	} {
		id := fmt.Sprintf("read-%d", i)
		call := testBeginTurnCall(t, s, scope, id, id, 0, "read_file", nil, test.path, 0)
		if _, err := s.NativeRead(call.ID, test.path); Code(err) != test.code {
			t.Errorf("%s: %v", test.code, err)
		}
		endHostCall(t, s, call.ID)
	}
}

func TestHostAliasesDeduplicateMediaTargets(t *testing.T) {
	s, scope := testTurnService(t)
	dir := t.TempDir()
	long := filepath.Join(dir, "long image name.png")
	writeHostFixture(t, long, pngMagic)
	assertDuplicate := func(id, alias string) {
		t.Helper()
		req := registerHostSeal(t, s, scope, SealItem{
			ID: id, Tool: readImageTool, Fingerprint: id, Targets: []Target{{Path: long}, {Path: alias}},
		})
		if _, err := s.Acquire(t.Context(), req.ID, req.Fingerprint); Code(err) != "duplicate_target" {
			t.Fatalf("read_image accepted two aliases: %v", err)
		}
	}
	assertDuplicate("case-alias", strings.ToUpper(long))
	t.Run("NTFS short name", func(t *testing.T) {
		p, err := windows.UTF16PtrFromString(long)
		if err != nil {
			t.Fatal(err)
		}
		var short [windows.MAX_PATH]uint16
		n, err := windows.GetShortPathName(p, &short[0], uint32(len(short)))
		if err != nil || n == 0 || n >= uint32(len(short)) {
			t.Fatalf("GetShortPathName: %d %v", n, err)
		}
		alias := windows.UTF16ToString(short[:n])
		if strings.EqualFold(filepath.Base(long), filepath.Base(alias)) {
			t.Skip("test volume did not create an 8.3 alias for the fixture")
		}
		assertDuplicate("short-alias", alias)
	})
}

func TestHostReadIsolationAndScheduling(t *testing.T) {
	s, scope := testTurnService(t)
	outside := filepath.Join(t.TempDir(), "note.txt")
	writeHostFixture(t, outside, []byte("outside read"))
	writeMediaFixture(t, s, "note.txt", []byte("workspace read"), 0)
	for _, tool := range []string{"write_file", "edit_file", "apply_file_patch", "memory_get", "memory_search",
		"workspace_files.read", "workspace_files.list", "workspace_files.search", "workspace_files.mutate", "artifacts.read", "workspace.bootstrap"} {
		in := DescriptorInput{WorkspaceRoot: s.root, Path: outside}
		if tool == "write_file" || tool == "edit_file" || tool == "apply_file_patch" || tool == "workspace_files.mutate" {
			in.Path, in.Targets = "", []Target{{Path: outside}}
		}
		plan, err := PrepareTool(tool, in)
		// memory_search has no path parameter and always uses its fixed workspace sources.
		if err == nil && (tool != "memory_search" || slices.ContainsFunc(plan.Claims, func(c ResourceClaim) bool { return c.Root == HostReadRoot })) {
			t.Errorf("%s unexpectedly accepted outside scope: %+v", tool, plan)
		}
	}
	host := registerHostSeal(t, s, scope, SealItem{ID: "host", Tool: "read_file", Fingerprint: "host-fp", Path: outside})
	writer := registerHostSeal(t, s, scope, SealItem{ID: "writer", Tool: "write_file", Fingerprint: "write-fp", Targets: []Target{{Path: "note.txt"}}, NewBytes: 1})
	acquireWebFixture(t, s, host, host.Fingerprint)
	acquireWebFixture(t, s, writer, writer.Fingerprint)
	inside := registerHostSeal(t, s, scope, SealItem{ID: "inside", Tool: "read_file", Fingerprint: "in-fp", Path: filepath.Join(s.root, "note.txt")})
	wantWaitReason(t, s, inside, "resource_conflict")
	if data, err := s.NativeRead(host.ID, outside); err != nil || string(data) != "outside read" {
		t.Fatalf("workspace writer blocked host read: %q %v", data, err)
	}
	endHostCall(t, s, writer.ID)
	acquireWebFixture(t, s, inside, inside.Fingerprint)
	endHostCall(t, s, inside.ID)
	exec := registerHostSeal(t, s, scope, SealItem{ID: "exec", Tool: "exec_command", Fingerprint: "exec-fp", Path: "fixture"})
	wantWaitReason(t, s, exec, "resource_conflict")
	endHostCall(t, s, host.ID)
	acquireWebFixture(t, s, exec, exec.Fingerprint)
	next := registerHostSeal(t, s, scope, SealItem{ID: "next", Tool: "read_file", Fingerprint: "next-fp", Path: outside})
	wantWaitReason(t, s, next, "resource_conflict")
	endHostCall(t, s, exec.ID)
	acquireWebFixture(t, s, next, next.Fingerprint)
	endHostCall(t, s, next.ID)
}

func registerHostSeal(t *testing.T, s *Service, scope Scope, item SealItem) bridgeRequest {
	t.Helper()
	if _, err := s.Register(Register{ID: item.ID, Batch: item.ID, Tool: item.Tool, Scope: scope, InputFingerprint: item.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{Batch: item.ID, Scope: scope, Items: []SealItem{item}}); err != nil {
		t.Fatal(err)
	}
	return bridgeRequest{ID: item.ID, Fingerprint: item.Fingerprint}
}

func TestHostReadListAndSearchFilterAndPage(t *testing.T) {
	s, scope := testTurnService(t)
	dir := t.TempDir()
	private := filepath.Join(dir, "00-private")
	s.SetHomeRoot(private)
	writeHostFixture(t, filepath.Join(private, "needle.txt"), []byte("needle"))
	blocked := filepath.Join(dir, "01-locked.txt")
	writeHostFixture(t, blocked, []byte("needle"))
	holdHostFixtureExclusive(t, blocked)
	blockedDir := filepath.Join(dir, "01-locked-dir")
	writeHostFixture(t, filepath.Join(blockedDir, "needle.txt"), []byte("needle"))
	holdHostFixtureExclusive(t, blockedDir)
	hostJunction(t, filepath.Join(dir, "02-loop"), dir)
	for i := range PageItems + 2 {
		writeHostFixture(t, filepath.Join(dir, fmt.Sprintf("open-%03d", i)), []byte("needle"))
	}
	list := testBeginTurnCall(t, s, scope, "list", "list-batch", 0, "list_dir", nil, dir, 0)
	items, err := s.ReadDirectoryWithCall(list.ID, dir)
	if err != nil || len(items) != PageItems+4 || !slices.IsSortedFunc(items, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) }) {
		t.Fatalf("filtered list: %d entries, %v", len(items), err)
	}
	for _, path := range []string{blocked, blockedDir} {
		if !slices.ContainsFunc(items, func(e Entry) bool { return e.Path == filepath.ToSlash(path) }) {
			t.Errorf("missing metadata for exclusively opened item %s", filepath.Base(path))
		}
	}
	endHostCall(t, s, list.ID)
	search := testBeginTurnCall(t, s, scope, "search", "search-batch", 0, "search_files", nil, dir, 0)
	first, err := s.SearchWithCall(search.ID, dir, "needle", "", true, true)
	if err != nil || !first.Truncated || len(first.Items) != PageItems || first.Next == "" {
		t.Fatalf("first page: %d entries, next %q, error %v", len(first.Items), first.Next, err)
	}
	second, err := s.SearchWithCall(search.ID, dir, "needle", first.Next, true, true)
	if err != nil || second.Truncated || second.Next != "" || len(second.Items) != 2 || second.Items[0].Path <= first.Items[PageItems-1].Path {
		t.Fatalf("second page: %+v %v", second, err)
	}
	endHostCall(t, s, search.ID)
}

func TestHostSearchCursorRejectsRetargetedJunction(t *testing.T) {
	s, scope := testTurnService(t)
	base := t.TempDir()
	firstDir, secondDir := filepath.Join(base, "first"), filepath.Join(base, "second")
	for i := range PageItems + 1 {
		writeHostFixture(t, filepath.Join(firstDir, fmt.Sprintf("entry-%03d", i)), nil)
	}
	writeHostFixture(t, filepath.Join(secondDir, "entry-other"), nil)
	alias := filepath.Join(base, "alias")
	hostJunction(t, alias, firstDir)
	start := testBeginTurnCall(t, s, scope, "first-page", "first-batch", 0, "search_files", nil, alias, 0)
	page, err := s.SearchWithCall(start.ID, alias, "entry", "", false, true)
	if err != nil || !page.Truncated || page.Next == "" || len(page.Items) != PageItems {
		t.Fatalf("first page: items=%d truncated=%v next=%q err=%v", len(page.Items), page.Truncated, page.Next, err)
	}
	endHostCall(t, s, start.ID)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	hostJunction(t, alias, secondDir)
	resume := testBeginTurnCall(t, s, scope, "next-page", "next-batch", 0, "search_files", nil, alias, 0)
	if _, err := s.SearchWithCall(resume.ID, alias, "entry", page.Next, false, true); Code(err) != "invalid_cursor" {
		t.Fatalf("cursor reached a different directory: %v", err)
	}
	fresh, err := s.SearchWithCall(resume.ID, alias, "entry", "", false, true)
	if err != nil || len(fresh.Items) != 1 || filepath.Base(fresh.Items[0].Path) != "entry-other" {
		t.Fatalf("fresh search of retargeted junction: %+v %v", fresh, err)
	}
	endHostCall(t, s, resume.ID)
}

func TestHostSearchKeepsMatchThatFillsContentBudget(t *testing.T) {
	s, _ := testService(t)
	dir := t.TempDir()
	first := filepath.Join(dir, "a.txt")
	data := []byte("match")
	writeHostFixture(t, first, data)
	writeHostFixture(t, filepath.Join(dir, "b.txt"), data)
	target, err := resolveReadTarget(s.root, "", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	search := hostSearch{
		boundary: newHostReadBoundary(sandbox.ResolveRealishPath(s.root), ""),
		rootKey:  target.Key, checkpoint: hostSearchCursor{Base: target.Abs, RootKey: target.Key, Content: true, Recursive: true},
		checkCancelled: func() error { return nil }, deadline: time.Now().Add(5 * time.Second),
		needle: "match", bytesRead: hostSearchBytes - int64(len(data)),
	}
	if err := search.visit(target.Abs, target.Key); err != nil {
		t.Fatal(err)
	}
	page, err := search.result()
	if err != nil || !page.Truncated || len(page.Items) != 1 ||
		page.Items[0].Path != filepath.ToSlash(first) || search.checkpoint.After != page.Items[0].Path {
		t.Fatalf("result at content limit: %+v, checkpoint=%+v, err=%v", page, search.checkpoint, err)
	}
}

func holdHostFixtureExclusive(t *testing.T, name string) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
}

func TestHostReadDirectoryLimit(t *testing.T) {
	s, _ := testService(t)
	dir := t.TempDir()
	for i := range MaxWorkspaceFiles + 1 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%05d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	target, err := resolveReadTarget(s.root, "", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.directoryEntriesHost(readAccess{ReadTarget: target}); Code(err) != "directory_limit" {
		t.Fatalf("large directory: %v", err)
	}
}

func TestHostSearchFilteredProgressAndZeroProgressTimeout(t *testing.T) {
	s, _ := testService(t)
	dir := t.TempDir()
	private := filepath.Join(dir, "a-private")
	writeHostFixture(t, filepath.Join(private, "fixture"), nil)
	writeHostFixture(t, filepath.Join(dir, "b-visible"), nil)
	target, err := resolveReadTarget(s.root, private, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	check := hostSearch{
		boundary: newHostReadBoundary(sandbox.ResolveRealishPath(s.root), private),
		rootKey:  target.Key, deadline: time.Now().Add(time.Second), checkpoint: hostSearchCursor{Base: target.Abs},
	}
	calls := 0
	check.checkCancelled = func() error {
		calls++
		if calls == 3 {
			check.deadline = time.Now().Add(-time.Second)
		}
		return nil
	}
	if err := check.visit(target.Abs, target.Key); err != nil {
		t.Fatal(err)
	}
	page, err := check.result()
	if err != nil || !page.Truncated || len(page.Items) != 0 || check.checkpoint.After != filepath.ToSlash(private)+"/" {
		t.Fatalf("filtered entry was not checkpointed: %+v %+v %v", check.checkpoint, page, err)
	}
	check.page = Page{}
	if err := check.visit(target.Abs, target.Key); err != nil {
		t.Fatal(err)
	}
	if _, err := check.result(); Code(err) != "timeout" {
		t.Fatalf("zero progress must time out: %v", err)
	}
}

type offlineHostFixture struct {
	os.FileInfo
	attrs uint32
}

func (f offlineHostFixture) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: f.attrs}
}

func TestHostContentSearchSkipsOfflinePlaceholderAttributes(t *testing.T) {
	name := filepath.Join(t.TempDir(), "cloud.txt")
	writeHostFixture(t, name, []byte("needle"))
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		t.Fatal(err)
	}
	search := hostSearch{rootKey: hostPathKey(filepath.Dir(resolved)), needle: "needle", checkpoint: hostSearchCursor{Content: true}}
	if !search.matchContent(entry(name, info), hostPathKey(resolved), info) {
		t.Fatal("local fixture contents were not searched")
	}
	for _, flag := range []uint32{0x1000, 0x400000} {
		before := search.bytesRead
		if !search.consume(name, name, hostPathKey(resolved), offlineHostFixture{info, flag}, true) || search.bytesRead != before || len(search.page.Items) != 0 || search.last != name {
			t.Fatalf("cloud placeholder %#x was read or not checkpointed: %+v", flag, search)
		}
	}
	if !hostCloudTag(0x9000f01a) || hostCloudTag(windows.IO_REPARSE_TAG_MOUNT_POINT) || hostCloudTag(windows.IO_REPARSE_TAG_SYMLINK) {
		t.Fatal("cloud tags were confused with name surrogate reparse tags")
	}
}
