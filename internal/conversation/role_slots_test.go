package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type multiRoleFixtureRuntime struct {
	mu           sync.Mutex
	descriptors  map[string]Descriptor
	observations map[string]Observation // keyed by runID
	submitOrder  []string
	activeCount  int
	maxObserved  int
	submitGates  map[string]chan struct{}
	submittedCh  chan string
}

func newMultiRoleFixtureRuntime() *multiRoleFixtureRuntime {
	return &multiRoleFixtureRuntime{
		descriptors:  map[string]Descriptor{},
		observations: map[string]Observation{},
		submitGates:  map[string]chan struct{}{},
		submittedCh:  make(chan string, 32),
	}
}

func (r *multiRoleFixtureRuntime) defaultDesc() Descriptor {
	return Descriptor{
		ID: "fixture", Binding: "gen-1", Provider: "deepseek", Model: "deepseek-chat", CanSend: true,
		Capabilities: Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true},
	}
}

func (r *multiRoleFixtureRuntime) Describe() (Descriptor, error) {
	return r.DescribeRole(DefaultRole)
}

func (r *multiRoleFixtureRuntime) DescribeRole(roleID string) (Descriptor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.descriptors[roleID]; ok {
		return d, nil
	}
	return r.defaultDesc(), nil
}

func (r *multiRoleFixtureRuntime) Create(_ context.Context, b Binding) (Binding, error) {
	b.Session = "sess-" + b.Key
	b.Lifecycle = "lc-" + b.Key
	return b, nil
}

func (r *multiRoleFixtureRuntime) Submit(_ context.Context, b Binding, sub Submission) (Receipt, error) {
	r.mu.Lock()
	r.submitOrder = append(r.submitOrder, b.Role)
	r.activeCount++
	if r.activeCount > r.maxObserved {
		r.maxObserved = r.activeCount
	}
	r.observations[sub.ID] = Observation{Accepted: true, Run: "running", UserMessage: "u-" + sub.ID}
	gate := r.submitGates[b.Role]
	r.mu.Unlock()
	select {
	case r.submittedCh <- b.Role + ":" + sub.ID:
	default:
	}
	if gate != nil {
		<-gate
	}
	return Receipt{Accepted: true, UserMessage: "u-" + sub.ID}, nil
}

func (r *multiRoleFixtureRuntime) completeRun(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.observations[runID]; ok && !cur.Stopped {
		r.activeCount--
	}
	r.observations[runID] = Observation{
		Accepted: true, Stopped: true, Saved: true, Run: "completed",
		UserMessage: "u-" + runID, AssistantMessage: "a-" + runID,
	}
}

func (r *multiRoleFixtureRuntime) Observe(_ context.Context, _ Binding, runID string, _ time.Time) (Observation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if obs, ok := r.observations[runID]; ok {
		return obs, nil
	}
	return Observation{Accepted: true, Stopped: true, Saved: true, Run: "completed", AssistantMessage: "a-" + runID}, nil
}

func (r *multiRoleFixtureRuntime) History(_ context.Context, b Binding, _ int, _ string) (Page, error) {
	return Page{Messages: []Message{{ID: "m1", Role: "assistant", Blocks: []Block{{Type: "text", Text: "hi from " + b.Role}}}}}, nil
}

func (r *multiRoleFixtureRuntime) Message(_ context.Context, _ Binding, id string, _ int) (Fragment, error) {
	return Fragment{Message: id, Text: "ok"}, nil
}

func (r *multiRoleFixtureRuntime) Cancel(_ context.Context, _ Binding, _ string) error { return nil }
func (r *multiRoleFixtureRuntime) Close() error                                        { return nil }

func TestMultiRoleConcurrentSlotsAndCrossRoleIsolation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "multi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	roleA := "r_0123456789abcdef"
	roleB := "r_fedcba9876543210"
	rt.descriptors[roleA] = Descriptor{
		ID: "fixture", Binding: "gen-1", Provider: "deepseek", Model: "deepseek-reasoner", CanSend: true,
		Capabilities: Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true},
	}
	rt.descriptors[roleB] = Descriptor{
		ID: "fixture", Binding: "gen-1", Provider: "deepseek", Model: "deepseek-chat", CanSend: true,
		Capabilities: Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true, ImageInput: true},
	}

	svc := New(nodeID, db, rt)
	defer svc.Close()
	svc.SetRoleLookup(func(id string) RoleState {
		switch id {
		case DefaultRole:
			return RoleState{Exists: true, Revision: "rev-def"}
		case roleA:
			return RoleState{Exists: true, Revision: "rev-a"}
		case roleB:
			return RoleState{Exists: true, Revision: "rev-b"}
		default:
			return RoleState{}
		}
	})

	ctx := context.Background()
	targetA := Target{Node: nodeID, Role: roleA}
	targetB := Target{Node: nodeID, Role: roleB}

	// Create conversations for Role A and Role B.
	cA, err := svc.Call(ctx, Request{Action: "create", Target: targetA, Operation: model.ID()})
	if err != nil || cA.Conversation.Target != targetA || cA.Conversation.RoleRevision != "rev-a" {
		t.Fatalf("create roleA failed: %+v %v", cA, err)
	}
	cB, err := svc.Call(ctx, Request{Action: "create", Target: targetB, Operation: model.ID()})
	if err != nil || cB.Conversation.Target != targetB || cB.Conversation.RoleRevision != "rev-b" {
		t.Fatalf("create roleB failed: %+v %v", cB, err)
	}

	// Cross-role conversation access must fail closed.
	if _, err := svc.Call(ctx, Request{Action: "history", Target: targetB, Conversation: cA.Conversation.ID}); PublicError(err).Code != "not_found" {
		t.Fatalf("expected cross-role history denial, got %v", err)
	}
	if _, err := svc.Call(ctx, Request{Action: "submit", Target: targetB, Conversation: cA.Conversation.ID, Operation: model.ID(), Text: "hi"}); PublicError(err).Code != "not_found" {
		t.Fatalf("expected cross-role submit denial, got %v", err)
	}

	// Both roles can have active turns concurrently with their own effective model.
	opA, opB := model.ID(), model.ID()
	resA, err := svc.Call(ctx, Request{Action: "submit", Target: targetA, Conversation: cA.Conversation.ID, Operation: opA, Text: "math"})
	if err != nil || resA.Turn.Model != "deepseek-reasoner" {
		t.Fatalf("submit roleA failed: %+v %v", resA, err)
	}
	resB, err := svc.Call(ctx, Request{Action: "submit", Target: targetB, Conversation: cB.Conversation.ID, Operation: opB, Text: "english"})
	if err != nil || resB.Turn.Model != "deepseek-chat" {
		t.Fatalf("submit roleB concurrently failed: %+v %v", resB, err)
	}
	if got := svc.ActiveTurnCount(); got != 2 {
		t.Fatalf("ActiveTurnCount = %d, want 2", got)
	}

	// BeginConfigurationWithBusyRoles must report both busy roles.
	if _, busy, err := svc.BeginConfigurationWithBusyRoles(); err == nil || len(busy) != 2 {
		t.Fatalf("expected busy with 2 roles, got busy=%v err=%v", busy, err)
	}

	// Assistant history messages must carry the conversation's own role_id.
	histA, err := svc.Call(ctx, Request{Action: "history", Target: targetA, Conversation: cA.Conversation.ID})
	if err != nil || len(histA.Page.Messages) == 0 || histA.Page.Messages[0].AuthorRole != roleA {
		t.Fatalf("unexpected history annotation for roleA: %+v %v", histA.Page, err)
	}

	// Complete both turns and verify list isolation.
	rt.completeRun(resA.Turn.ID)
	rt.completeRun(resB.Turn.ID)
	if _, err := svc.Call(ctx, Request{Action: "reconcile", Target: targetA, Conversation: cA.Conversation.ID, Operation: opA}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Call(ctx, Request{Action: "reconcile", Target: targetB, Conversation: cB.Conversation.ID, Operation: opB}); err != nil {
		t.Fatal(err)
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("ActiveTurnCount after reconcile = %d, want 0", got)
	}
	listA, err := svc.Call(ctx, Request{Action: "list", Target: targetA})
	if err != nil || len(listA.Conversations) != 1 || listA.Conversations[0].ID != cA.Conversation.ID {
		t.Fatalf("list roleA leaked or missing: %+v %v", listA.Conversations, err)
	}
}

func TestMultiRoleConcurrencyCapAndFairDispatch(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	roleA := "r_aaaaaaaaaaaaaaaa"
	roleB := "r_bbbbbbbbbbbbbbbb"
	roleC := "r_cccccccccccccccc"
	svc := New(nodeID, db, rt)
	defer svc.Close()
	svc.SetMaxConcurrentTurns(2)
	svc.SetRoleLookup(func(id string) RoleState {
		if id == DefaultRole || id == roleA || id == roleB || id == roleC {
			return RoleState{Exists: true, Revision: "v1"}
		}
		return RoleState{}
	})

	ctx := context.Background()
	makeConv := func(role string) string {
		res, err := svc.Call(ctx, Request{Action: "create", Target: Target{Node: nodeID, Role: role}, Operation: model.ID()})
		if err != nil {
			t.Fatal(err)
		}
		return res.Conversation.ID
	}
	cA, cB, cC := makeConv(roleA), makeConv(roleB), makeConv(roleC)

	// Start active turns on Role A and Role B (hits node cap = 2).
	opA, opB := model.ID(), model.ID()
	resA, err := svc.Call(ctx, Request{Action: "submit", Target: Target{Node: nodeID, Role: roleA}, Conversation: cA, Operation: opA, Text: "a"})
	if err != nil {
		t.Fatal(err)
	}
	resB, err := svc.Call(ctx, Request{Action: "submit", Target: Target{Node: nodeID, Role: roleB}, Conversation: cB, Operation: opB, Text: "b"})
	if err != nil {
		t.Fatal(err)
	}

	// Direct submit on Role C must be rejected as busy because cap = 2 is full.
	if _, err := svc.Call(ctx, Request{Action: "submit", Target: Target{Node: nodeID, Role: roleC}, Conversation: cC, Operation: model.ID(), Text: "c"}); PublicError(err).Code != "busy" {
		t.Fatalf("expected busy at node concurrency cap, got %v", err)
	}

	// Enqueue on Role C — it must wait without blocking Role A/B until a slot frees.
	opC := model.ID()
	qC, err := svc.Call(ctx, Request{Action: "enqueue", Target: Target{Node: nodeID, Role: roleC}, Conversation: cC, Operation: opC, Text: "c queued"})
	if err != nil || qC.Turn.Delivery != "queued" {
		t.Fatalf("enqueue roleC failed: %+v %v", qC, err)
	}

	// Free Role A's slot -> Role C must automatically wake and dispatch!
	rt.completeRun(resA.Turn.ID)
	if _, err := svc.Call(ctx, Request{Action: "reconcile", Target: Target{Node: nodeID, Role: roleA}, Conversation: cA, Operation: opA}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := svc.Call(ctx, Request{Action: "reconcile", Target: Target{Node: nodeID, Role: roleC}, Conversation: cC, Operation: opC})
		if err == nil && st.Turn != nil && st.Turn.Delivery == "accepted" {
			rt.completeRun(st.Turn.ID)
			rt.completeRun(resB.Turn.ID)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("roleC queued turn did not dispatch after slot freed")
}

func TestMultiRoleFaultIsolationAndGlobalOperationUniqueness(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "fault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	roleA := "r_1111111111111111"
	roleB := "r_2222222222222222"

	// Seed 1 unsettled turn on roleA and 2 unsettled turns on roleB (corrupt roleB only).
	convA := ConversationID(Target{Node: nodeID, Role: roleA}, model.ID())
	convB := ConversationID(Target{Node: nodeID, Role: roleB}, model.ID())
	if err := db.Put("chat-conversation", convA, conversationRecord{
		Version: catalogVersion, Conversation: Conversation{ID: convA, Target: Target{Node: nodeID, Role: roleA}, State: "ready"},
		Binding: Binding{Role: roleA, Runtime: "fixture", Generation: "gen-1", Key: convA},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Put("chat-conversation", convB, conversationRecord{
		Version: catalogVersion, Conversation: Conversation{ID: convB, Target: Target{Node: nodeID, Role: roleB}, State: "ready"},
		Binding: Binding{Role: roleB, Runtime: "fixture", Generation: "gen-1", Key: convB},
	}); err != nil {
		t.Fatal(err)
	}
	opA := model.ID()
	opB1, opB2 := model.ID(), model.ID()
	for _, rec := range []turnRecord{
		{Version: catalogVersion, Target: Target{Node: nodeID, Role: roleA}, Binding: Binding{Role: roleA}, RuntimeRequest: "run-a", Unsettled: true, Turn: Turn{ID: "run-a", Operation: opA, Conversation: convA, Delivery: "accepted", Run: "running"}},
		{Version: catalogVersion, Target: Target{Node: nodeID, Role: roleB}, Binding: Binding{Role: roleB}, RuntimeRequest: "run-b1", Unsettled: true, Turn: Turn{ID: "run-b1", Operation: opB1, Conversation: convB, Delivery: "accepted", Run: "running"}},
		{Version: catalogVersion, Target: Target{Node: nodeID, Role: roleB}, Binding: Binding{Role: roleB}, RuntimeRequest: "run-b2", Unsettled: true, Turn: Turn{ID: "run-b2", Operation: opB2, Conversation: convB, Delivery: "accepted", Run: "running"}},
	} {
		if err := db.Put("chat-turn", rec.Turn.Operation, rec); err != nil {
			t.Fatal(err)
		}
	}

	svc := New(nodeID, db, rt)
	defer svc.Close()
	svc.SetRoleLookup(func(id string) RoleState {
		if id == DefaultRole || id == roleA || id == roleB {
			return RoleState{Exists: true, Revision: "v1"}
		}
		return RoleState{}
	})

	ctx := context.Background()
	// Role B must fail closed with recovery_required.
	if _, err := svc.Call(ctx, Request{Action: "list", Target: Target{Node: nodeID, Role: roleB}}); PublicError(err).Code != "recovery_required" {
		t.Fatalf("expected recovery_required for roleB, got %v", err)
	}
	// Role A and default must stay completely unaffected and able to reconcile!
	recA, err := svc.Call(ctx, Request{Action: "reconcile", Target: Target{Node: nodeID, Role: roleA}, Conversation: convA, Operation: opA})
	if err != nil || recA.Turn.Run != "completed" {
		t.Fatalf("roleA should have recovered cleanly despite roleB fault: %+v %v", recA, err)
	}

	// Node-wide operation_id uniqueness: reusing an operation_id across roles must fail with conflict.
	sharedOp := model.ID()
	if _, err := svc.Call(ctx, Request{Action: "create", Target: Target{Node: nodeID, Role: DefaultRole}, Operation: sharedOp}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Call(ctx, Request{Action: "create", Target: Target{Node: nodeID, Role: roleA}, Operation: sharedOp}); PublicError(err).Code != "conflict" {
		t.Fatalf("expected conflict reusing create operation_id across roles, got %v", err)
	}
	sharedTurnOp := model.ID()
	if _, err := svc.Call(ctx, Request{Action: "submit", Target: Target{Node: nodeID, Role: roleA}, Conversation: convA, Operation: sharedTurnOp, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	defConv, err := svc.Call(ctx, Request{Action: "create", Target: Target{Node: nodeID, Role: DefaultRole}, Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Call(ctx, Request{Action: "submit", Target: Target{Node: nodeID, Role: DefaultRole}, Conversation: defConv.Conversation.ID, Operation: sharedTurnOp, Text: "first"}); PublicError(err).Code != "conflict" {
		t.Fatalf("expected conflict reusing turn operation_id across roles, got %v", err)
	}
}

func TestArchivedRoleReadOnlyAndProjectedIndependently(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "archived.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	roleArch := "r_3333333333333333"
	archived := false

	svc := New(nodeID, db, rt)
	defer svc.Close()
	svc.SetRoleLookup(func(id string) RoleState {
		switch id {
		case DefaultRole:
			return RoleState{Exists: true, Revision: "v1"}
		case roleArch:
			return RoleState{Exists: true, Archived: archived, Revision: "v1"}
		default:
			return RoleState{}
		}
	})

	ctx := context.Background()
	target := Target{Node: nodeID, Role: roleArch}
	c, err := svc.Call(ctx, Request{Action: "create", Target: target, Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	op := model.ID()
	res, err := svc.Call(ctx, Request{Action: "submit", Target: target, Conversation: c.Conversation.ID, Operation: op, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	rt.completeRun(res.Turn.ID)
	if _, err := svc.Call(ctx, Request{Action: "reconcile", Target: target, Conversation: c.Conversation.ID, Operation: op}); err != nil {
		t.Fatal(err)
	}

	// Now archive the role.
	archived = true
	if _, err := svc.Call(ctx, Request{Action: "submit", Target: target, Conversation: c.Conversation.ID, Operation: model.ID(), Text: "blocked"}); PublicError(err).Code != "role_archived" {
		t.Fatalf("expected role_archived on submit, got %v", err)
	}
	if _, err := svc.Call(ctx, Request{Action: "create", Target: target, Operation: model.ID()}); PublicError(err).Code != "role_archived" {
		t.Fatalf("expected role_archived on create, got %v", err)
	}

	// Read-only history & list remain accessible with RoleArchived=true and AccessClosed=false.
	hist, err := svc.Call(ctx, Request{Action: "history", Target: target, Conversation: c.Conversation.ID})
	if err != nil || !hist.Conversation.RoleArchived || hist.Conversation.AccessClosed {
		t.Fatalf("unexpected archived history projection: conv=%+v err=%v", hist.Conversation, err)
	}
	list, err := svc.Call(ctx, Request{Action: "list", Target: target})
	if err != nil || len(list.Conversations) != 1 || !list.Conversations[0].RoleArchived {
		t.Fatalf("unexpected archived list projection: %+v %v", list.Conversations, err)
	}

	// R3-P2-1: Remote results poll MUST observe ConversationVersion changes on archive/unarchive.
	remoteSource := "peerA.pair1"
	if err := db.Put("chat-peer-owner", c.Conversation.ID, remoteSource); err != nil {
		t.Fatal(err)
	}
	resArch, err := svc.Call(ctx, Request{CallContext: CallContext{Source: remoteSource}, Action: "results", Target: target, Conversation: c.Conversation.ID})
	if err != nil {
		t.Fatalf("remote results while archived: %v", err)
	}
	// R3-P2-2: ReceivePeerImage MUST reject archived roles before staging bytes.
	svc.mediaDrafts.store = chatmedia.Open(t.TempDir())
	if _, err := svc.ReceivePeerImage(ctx, remoteSource, c.Conversation.ID, model.ID(), "pic.png", "deadbeef", 4, bytes.NewReader([]byte{1, 2, 3, 4})); PublicError(err).Code != "role_archived" {
		t.Fatalf("expected role_archived rejecting peer image before staging, got %v", err)
	}
	archived = false
	resActive, err := svc.Call(ctx, Request{CallContext: CallContext{Source: remoteSource}, Action: "results", Target: target, Conversation: c.Conversation.ID})
	if err != nil {
		t.Fatalf("remote results after unarchive: %v", err)
	}
	if resArch.Results == nil || resActive.Results == nil || resArch.Results.ConversationVersion == "" || resArch.Results.ConversationVersion == resActive.Results.ConversationVersion {
		t.Fatalf("R3-P2-1: remote conversation_version did not change across archive/unarchive (%+v vs %+v)", resArch.Results, resActive.Results)
	}
}

type blockingReader struct {
	data    []byte
	offset  int
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingReader) Read(p []byte) (int, error) {
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	// Deliver first byte then block so the test deterministically deletes the role mid-stream.
	if r.offset == 0 {
		p[0] = r.data[0]
		r.offset = 1
		r.once.Do(func() { close(r.started) })
		return 1, nil
	}
	<-r.release
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func TestReceivePeerImageRevokedMidStreamDropsTempFile(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "midstream.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	roleB := "r_4444444444444444"
	var mu sync.Mutex
	roleState := RoleState{Exists: true, Revision: "v1"}

	svc := New(nodeID, db, rt)
	defer svc.Close()
	mediaRoot := t.TempDir()
	svc.mediaDrafts.store = chatmedia.Open(mediaRoot)
	svc.SetRoleLookup(func(id string) RoleState {
		if id == DefaultRole {
			return RoleState{Exists: true, Revision: "v1"}
		}
		if id == roleB {
			mu.Lock()
			defer mu.Unlock()
			return roleState
		}
		return RoleState{}
	})
	rt.mu.Lock()
	rt.descriptors[roleB] = Descriptor{
		ID: "fixture", Binding: "b1", Provider: "p", Model: "m", CanSend: true,
		Capabilities: Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true, ImageInput: true},
	}
	rt.mu.Unlock()

	ctx := context.Background()
	target := Target{Node: nodeID, Role: roleB}
	created, err := svc.Call(ctx, Request{Action: "create", Target: target, Operation: model.ID()})
	if err != nil {
		t.Fatal(err)
	}
	// Build a valid 1x1 PNG payload.
	var buf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()
	sum := sha256.Sum256(pngBytes)
	digest := hex.EncodeToString(sum[:])

	reader := &blockingReader{data: pngBytes, started: make(chan struct{}), release: make(chan struct{})}
	sourceID := model.ID()
	owner := "peerA.pair1:" + created.Conversation.ID
	done := make(chan error, 1)
	go func() {
		_, rErr := svc.ReceivePeerImage(ctx, owner, created.Conversation.ID, sourceID, "big.png", digest, len(pngBytes), reader)
		done <- rErr
	}()

	// Wait until streaming has started and reserved the upload slot, then delete the role mid-stream!
	<-reader.started
	mu.Lock()
	roleState = RoleState{Deleted: true}
	mu.Unlock()
	svc.PurgeRoleDrafts(roleB)
	close(reader.release)

	rErr := <-done
	if PublicError(rErr).Code != "role_deleted" {
		t.Fatalf("R4-P2-3: expected role_deleted when role deleted mid-stream, got %v", rErr)
	}
	if staged := svc.StagedPeerImage(owner, sourceID, "big.png", digest, len(pngBytes)); staged.ID != "" {
		t.Fatalf("R4-P2-3: revoked mid-stream upload remained staged: %+v", staged)
	}
	entries, err := os.ReadDir(filepath.Join(mediaRoot, "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("R4-P2-3: expected pending dir empty after mid-stream revocation, found %d files", len(entries))
	}
}

func TestOperationStatusDoesNotDeadlockOnPreparedCreate(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "opstatus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rt := newMultiRoleFixtureRuntime()
	nodeID := model.ID()
	svc := New(nodeID, db, rt)
	defer svc.Close()
	svc.SetRoleLookup(func(id string) RoleState {
		if id == DefaultRole {
			return RoleState{Exists: true, Revision: "rev-1"}
		}
		return RoleState{}
	})

	opID := model.ID()
	prep, err := svc.Call(context.Background(), Request{
		Action:    "prepare",
		Target:    Target{Node: nodeID, Role: DefaultRole},
		Operation: opID,
	})
	if err != nil || prep.Conversation == nil {
		t.Fatalf("prepare failed: %+v %v", prep, err)
	}

	done := make(chan struct{})
	var gotConv *Conversation
	var opErr error
	go func() {
		defer close(done)
		gotConv, _, opErr = svc.OperationStatus(opID)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("OperationStatus deadlocked re-entering s.mu")
	}
	if opErr != nil || gotConv == nil || gotConv.ID != prep.Conversation.ID {
		t.Fatalf("unexpected OperationStatus result: conv=%+v err=%v", gotConv, opErr)
	}
}
