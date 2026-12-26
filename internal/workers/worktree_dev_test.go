package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type devWorkerRequest struct{ Action, Value string }
type devWorkerReply struct{ ID, Code, Error, MessageKey, Owner string }

// Use the real per-process development profile, policy, store and Send path.
// Only the native adapter is replaced, so a turn can stay live until the
// parent explicitly finishes it or terminates the child.
func runDevWorkerChild(t *testing.T, manifest string) {
	self, err := devnodes.Activate(manifest, os.Getenv("ASTERHAND_TEST_WORKER_NODE"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(self.Home, 0700); err != nil {
		t.Fatal(err)
	}
	fakeExe := filepath.Join(self.Home, "codex.exe")
	if err := os.WriteFile(fakeExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	hs, err := harnesses.Open(self.Home, "")
	if err != nil {
		t.Fatal(err)
	}
	hs.DisableVersionProbe = true
	enabled := true
	if _, err = hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessCodex, ManualPath: &fakeExe,
		CollabWorkerEnabled: &enabled, AllowWorkspaceWrite: &enabled,
		ConfirmedNodes: []string{devnodes.Candidates()[0].Name},
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan chan TurnOutcome)
	adapter := &fakeAdapter{startFn: func(_ context.Context, _ ThreadHandle, spec TurnStartSpec, _ func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
		outcome := make(chan TurnOutcome, 1)
		started <- outcome
		return "native_" + spec.ClientCorrelationID, outcome, nil
	}}
	svc, err := NewService(self.Home, hs, adapter)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close(context.Background())
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	active := map[string]chan TurnOutcome{}
	if err := out.Encode(devWorkerReply{ID: self.Name}); err != nil {
		t.Fatal(err)
	}
	for seq := 1; ; seq++ {
		var req devWorkerRequest
		if err := in.Decode(&req); errors.Is(err, io.EOF) {
			return
		} else if err != nil {
			t.Fatal(err)
		}
		var turn Turn
		switch req.Action {
		case "finish":
			svc.mu.Lock()
			rt := svc.activeTurns[req.Value]
			svc.mu.Unlock()
			active[req.Value] <- TurnOutcome{State: TurnCompleted, Items: []NativeItem{{Type: "agentMessage", Phase: "final_answer", Text: "ok"}}}
			<-rt.doneCh
			delete(active, req.Value)
			turn, err = svc.GetTurn(req.Value, "")
			if err == nil && turn.State != TurnCompleted {
				t.Fatalf("finish: %+v", turn)
			}
		case "resolve":
			turn, err = svc.ResolveTurn(req.Value, "human:test", "Test process exited")
		case "maintenance":
			svc.reapIdleResidents()
			turn.ID, err = "ok", nil
		case "close":
			turn.ID, err = "closed", closeWithPendingDevWrite(t, svc, req.Value)
		default:
			turn, err = sendDevWorkerTurn(svc, req, seq)
			if err == nil {
				active[turn.ID] = <-started
			}
		}
		reply := devWorkerReply{ID: turn.ID}
		if err != nil {
			reply.Error = err.Error()
			var ae *core.Error
			if errors.As(err, &ae) {
				reply.Code = ae.Code
				reply.MessageKey = ae.MessageKey
				reply.Owner = ae.Args["node"]
			}
		}
		if err := out.Encode(reply); err != nil {
			t.Fatal(err)
		}
	}
}

func sendDevWorkerTurn(svc *Service, req devWorkerRequest, seq int) (Turn, error) {
	mode := harnesses.AccessWorkspaceWrite
	if req.Action == "read" {
		mode = harnesses.AccessReadOnly
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := svc.Create(ctx, CreateInput{
		HarnessID: harnesses.HarnessCodex, AccessMode: mode, WorkspaceRoot: req.Value,
		Alias: fmt.Sprintf("test-%d", seq),
	})
	if err != nil {
		return Turn{}, err
	}
	if req.Action == "cancel-before-commit" {
		cancel()
	}
	return svc.Send(ctx, SendInput{WorkerID: w.ID, Prompt: "hold"})
}

type devWorkerChild struct {
	name string
	cmd  *exec.Cmd
	in   *json.Encoder
	out  *json.Decoder
}

func startDevWorkerChild(t *testing.T, manifest, name string) *devWorkerChild {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDevGroupWorkerWriteLocks$")
	cmd.Env = append(os.Environ(), "ASTERHAND_TEST_WORKER_MANIFEST="+manifest, "ASTERHAND_TEST_WORKER_NODE="+name)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &devWorkerChild{name, cmd, json.NewEncoder(stdin), json.NewDecoder(stdout)}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	})
	if reply := c.receive(t); reply.ID != name {
		t.Fatalf("node %s startup: %+v", name, reply)
	}
	return c
}

func (c *devWorkerChild) send(t *testing.T, action, value string) {
	t.Helper()
	if err := c.in.Encode(devWorkerRequest{action, value}); err != nil {
		t.Fatalf("node %s sending %s: %v", c.name, action, err)
	}
}

func (c *devWorkerChild) receive(t *testing.T) devWorkerReply {
	t.Helper()
	var reply devWorkerReply
	if err := c.out.Decode(&reply); err != nil {
		t.Fatalf("node %s receive: %v", c.name, err)
	}
	return reply
}

func (c *devWorkerChild) requireOK(t *testing.T, action, value string) string {
	t.Helper()
	c.send(t, action, value)
	reply := c.receive(t)
	if reply.ID == "" || reply.Error != "" {
		t.Fatalf("node %s %s %s: %+v", c.name, action, value, reply)
	}
	return reply.ID
}

func requireDevBusy(t *testing.T, reply devWorkerReply, owner string) {
	t.Helper()
	if reply.ID != "" || reply.Code != "worktree_busy" || !strings.Contains(reply.Error, "node "+owner) ||
		reply.MessageKey != "err.devnodes.worktree_busy" || reply.Owner != owner {
		t.Fatalf("expected busy on %s, got %+v", owner, reply)
	}
}

func TestDevGroupWorkerWriteLocks(t *testing.T) {
	if manifest := os.Getenv("ASTERHAND_TEST_WORKER_MANIFEST"); manifest != "" {
		runDevWorkerChild(t, manifest)
		return
	}
	root := t.TempDir()
	group := filepath.Join(root, "dev-nodes", "group")
	main := filepath.Join(root, "main")
	left, right := filepath.Join(main, "left"), filepath.Join(main, "right")
	other := filepath.Join(root, "other")
	nested := filepath.Join(left, "child")
	for _, path := range []string{group, filepath.Join(nested, ".git"), right, other, filepath.Join(main, ".git")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, ".git"), []byte("gitdir: ../main/.git/worktrees/other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(group, "nodes.json")
	if err := os.WriteFile(manifest, []byte(`{"schema":1,"count":2,"base_port":27432}`), 0600); err != nil {
		t.Fatal(err)
	}
	a, b := startDevWorkerChild(t, manifest, "A"), startDevWorkerChild(t, manifest, "B")
	a.send(t, "write", left)
	b.send(t, "write", right)
	first, second := a.receive(t), b.receive(t)
	if first.ID == "" {
		a, b, first, second = b, a, second, first
	}
	if first.ID == "" {
		t.Fatalf("neither node acquired the lock: %+v / %+v", first, second)
	}
	requireDevBusy(t, second, a.name)
	reader := b.requireOK(t, "read", left)
	writer := b.requireOK(t, "write", other)
	b.requireOK(t, "finish", reader)
	b.requireOK(t, "finish", writer)
	testDevWriteLockRetry(t, group, a, b, first.ID, left)
	testDevGroupContention(t, group, a, b, left)
	a.send(t, "cancel-before-commit", left)
	if reply := a.receive(t); !strings.Contains(reply.Error, context.Canceled.Error()) {
		t.Fatalf("expected cancelled reservation: %+v", reply)
	}
	next := b.requireOK(t, "write", left)
	// The nested repository has a different Git identity, but it is still
	// inside the active writer's directory.
	a.send(t, "write", nested)
	requireDevBusy(t, a.receive(t), b.name)

	// A crash keeps the previous publication visible while the node is down.
	// Recovery must retain the original scope even after a nested git init.
	if err := b.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = b.cmd.Wait()
	if err := os.Mkdir(filepath.Join(left, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	a.send(t, "write", right)
	requireDevBusy(t, a.receive(t), b.name)
	b = startDevWorkerChild(t, manifest, b.name)
	a.send(t, "write", right)
	requireDevBusy(t, a.receive(t), b.name)
	b.requireOK(t, "resolve", next)
	after := a.requireOK(t, "write", right)
	a.requireOK(t, "finish", after)
}

func closeWithPendingDevWrite(t *testing.T, svc *Service, mode string) error {
	t.Helper()
	svc.mu.Lock()
	svc.devWriteLocksDirty = true
	if mode == "invalid" {
		svc.writeLocks["bad"] = worktreeLock{turnID: "bad"}
	}
	svc.mu.Unlock()
	if mode == "invalid" {
		return svc.Close(t.Context())
	}
	unlock, err := devnodes.TryLockGroup()
	if err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(80*time.Millisecond, unlock)
	defer func() {
		if timer.Stop() {
			unlock()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := svc.Close(ctx); err != nil {
		return err
	}
	if svc.devWriteLocksDirty {
		return errors.New("dirty lock snapshot was not published")
	}
	return nil
}

func TestDevGroupWorkerCloseSync(t *testing.T) {
	group := filepath.Join(t.TempDir(), "dev-nodes", "group")
	if err := os.MkdirAll(group, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(group, "nodes.json")
	if err := os.WriteFile(manifest, []byte(`{"schema":1,"count":2,"base_port":27432}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := startDevWorkerChild(t, manifest, "A")
	a.send(t, "close", "invalid")
	if reply := a.receive(t); !strings.Contains(reply.Error, "Incomplete workspace write lock") {
		t.Fatalf("close did not report failed sync: %+v", reply)
	}
	b := startDevWorkerChild(t, manifest, "B")
	b.requireOK(t, "close", "cancelled")
}

func testDevGroupContention(t *testing.T, group string, owner, peer *devWorkerChild, root string) {
	t.Helper()
	id := owner.requireOK(t, "write", root)
	unlock, err := config.Lock(group)
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(unlock)
	defer release()
	start := time.Now()
	owner.requireOK(t, "finish", id)
	if time.Since(start) >= 2500*time.Millisecond {
		t.Fatal("terminal commit waited for the development group lock")
	}
	// Keep the group busy beyond the first publication retry. Readers
	// continue to see the old lock until the owner can publish atomically.
	path := devWritePath(filepath.Join(group, owner.name, "home"))
	time.Sleep(150 * time.Millisecond)
	if data, err := os.ReadFile(path); err != nil || string(data) == "[]" {
		t.Fatalf("early release: %s, %v", data, err)
	}
	release()
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && string(data) == "[]" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale worktree lock after retry: %s, %v", data, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	next := peer.requireOK(t, "write", root)
	peer.requireOK(t, "finish", next)
}

func testDevWriteLockRetry(t *testing.T, group string, owner, peer *devWorkerChild, turnID, root string) {
	t.Helper()
	// Make atomic replacement fail once and preserve the old snapshot.
	path := devWritePath(filepath.Join(group, owner.name, "home"))
	if err := os.Rename(path, path+".before-release"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	owner.requireOK(t, "finish", turnID)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".before-release", path); err != nil {
		t.Fatal(err)
	}
	peer.send(t, "write", root)
	requireDevBusy(t, peer.receive(t), owner.name)
	owner.requireOK(t, "maintenance", "")
	retry := peer.requireOK(t, "write", root)
	peer.requireOK(t, "finish", retry)
}

func TestDevWriteLocksUnreadableAndChangedTopology(t *testing.T) {
	peer := devnodes.Instance{Home: t.TempDir(), Name: "B"}
	path := devWritePath(peer.Home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	left, right := filepath.Join(root, "left"), filepath.Join(root, "right")
	for _, dir := range []string{left, right} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	w := &Worker{WorkspaceRoot: right}
	w.WorktreeKey, _ = harnesses.WorktreeKey(right)
	for _, corrupt := range []string{"[", "null", "[{}]"} {
		if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkDevWriteLocks(w, peer); testErrCode(err) != "unavailable" {
			t.Fatalf("invalid peer snapshot %q: %v", corrupt, err)
		}
	}
	key, _ := harnesses.WorktreeKey(left)
	data, err := json.Marshal([]devWriteScope{{Root: left, Key: key}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkDevWriteLocks(w, peer); err != nil {
		t.Fatalf("independent directories: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	w.WorktreeKey, _ = harnesses.WorktreeKey(right)
	if err := checkDevWriteLocks(w, peer); testErrCode(err) != "worktree_busy" {
		t.Fatalf("same new parent worktree: %v", err)
	}
}
