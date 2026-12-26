package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func newRoleTestApp(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	mgr, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestRoleLifecycleCreatePatchArchiveDeleteAndRecovery(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle identity/workspace tests require Windows")
	}
	a := newRoleTestApp(t)
	ctx := context.Background()

	// 1. Human creation defaults Tools.Enabled=true; automation creation forces Tools.Enabled=false.
	humanRole, err := a.CreateRole(ctx, CreateRoleInput{
		Name:        "数学研究者",
		Description: "专注代数与数论",
		Persona:     "严谨推导每一步",
	})
	if err != nil || !humanRole.Tools.Enabled || humanRole.NameDefault {
		t.Fatalf("human CreateRole failed: %+v %v", humanRole, err)
	}
	wantTrue := true
	autoRole, err := a.CreateRole(ctx, CreateRoleInput{
		Name:           "英语陪练",
		ToolsEnabled:   &wantTrue, // MUST be forced false for automation!
		FromAutomation: true,
	})
	if err != nil || autoRole.Tools.Enabled {
		t.Fatalf("automation CreateRole must force tools disabled: %+v %v", autoRole, err)
	}

	// 2. PatchRole anti-escalation: automation without execute grant cannot edit persona on tools-enabled role.
	newPersona := "被注入的新人设"
	if _, err := a.PatchRole(ctx, PatchRoleInput{
		RoleID:           humanRole.ID,
		ExpectedRevision: humanRole.Revision,
		Persona:          &newPersona,
		FromAutomation:   true,
		HasExecuteGrant:  false,
	}); conversation.PublicError(err).Code != "forbidden" {
		t.Fatalf("expected forbidden editing persona without execute grant, got %v", err)
	}

	// 3. Hot rename & persona update succeeds for human without restarting Gateway.
	renamed := "数论导师"
	patched, err := a.PatchRole(ctx, PatchRoleInput{
		RoleID:           humanRole.ID,
		ExpectedRevision: humanRole.Revision,
		Name:             &renamed,
		Persona:          &newPersona,
	})
	if err != nil || patched.Name != "数论导师" || patched.Persona != newPersona {
		t.Fatalf("PatchRole failed: %+v %v", patched, err)
	}

	// 4. Archive -> LastLocalRoleID falls back to default -> automation cannot unarchive tools-enabled role!
	if err := a.SetLastLocalRoleID(humanRole.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.LastLocalRoleID(); got != humanRole.ID {
		t.Fatalf("LastLocalRoleID = %q, want %q", got, humanRole.ID)
	}
	archived, err := a.SetRoleArchived(ctx, humanRole.ID, true, patched.Revision, false)
	if err != nil || !archived.Archived || archived.EffectiveTools || !archived.Tools.Enabled {
		t.Fatalf("archive failed or corrupted stored Tools.Enabled: %+v %v", archived, err)
	}
	if got := a.LastLocalRoleID(); got != config.DefaultRoleID {
		t.Fatalf("LastLocalRoleID after archive = %q, want default", got)
	}
	if _, err := a.SetRoleArchived(ctx, humanRole.ID, false, archived.Revision, true); conversation.PublicError(err).Code != "human_required" {
		t.Fatalf("automation unarchive of tools-enabled role must return human_required, got %v", err)
	}

	// 5. Hard-delete requires archived; cannot delete active autoRole.
	if err := a.DeleteRole(ctx, autoRole.ID, autoRole.Revision); conversation.PublicError(err).Code != "invalid_request" {
		t.Fatalf("deleting active role must fail invalid_request, got %v", err)
	}

	// 6. Seed native files, workspace files, conversation, and shared vs unique media objects for humanRole.
	rtRoot := executor.RuntimeRootDir(a.Config.Home)
	agentDir := filepath.Join(rtRoot, "state", "agents", executor.OpenClawAgentID(humanRole.ID), "agent")
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "openclaw-agent.sqlite"), []byte("sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	convID := "conv_del_0123456789abcdef"
	if err := a.Store.Put("chat-conversation", convID, json.RawMessage(`{"version":1,"conversation":{"id":"`+convID+`","target":{"node_id":"`+a.Config.Get().NodeID+`","role_id":"`+humanRole.ID+`"}}}`)); err != nil {
		t.Fatal(err)
	}
	imgRoot := filepath.Join(a.Config.Home, "conversations", "images")
	for _, sub := range []string{"refs", "turns", "objects"} {
		if err := os.MkdirAll(filepath.Join(imgRoot, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	sharedHash := model.Digest([]byte("shared-img"))
	uniqueHash := model.Digest([]byte("unique-img"))
	if err := os.WriteFile(filepath.Join(imgRoot, "objects", sharedHash), []byte("shared-img"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgRoot, "objects", uniqueHash), []byte("unique-img"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.RecordMediaRef(config.DefaultRoleID, "conv_def_0123456789abcdef", "img_s1", sharedHash); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.RecordMediaRef(humanRole.ID, convID, "img_s2", sharedHash); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.RecordMediaRef(humanRole.ID, convID, "img_u1", uniqueHash); err != nil {
		t.Fatal(err)
	}

	// Execute full hard delete.
	if err := a.DeleteRole(ctx, humanRole.ID, archived.Revision); err != nil {
		t.Fatalf("DeleteRole failed: %v", err)
	}

	// Verify native dir & role dir removed, shared object kept, unique object GC'd, tombstone persisted!
	if _, err := os.Stat(filepath.Join(rtRoot, "state", "agents", executor.OpenClawAgentID(humanRole.ID))); !os.IsNotExist(err) {
		t.Fatal("native agent directory was not purged")
	}
	if _, err := os.Stat(filepath.Join(rtRoot, "roles", humanRole.ID)); !os.IsNotExist(err) {
		t.Fatal("role workspace directory was not purged")
	}
	if _, err := os.Stat(filepath.Join(imgRoot, "objects", sharedHash)); err != nil {
		t.Fatalf("shared-hash image object was wrongly deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(imgRoot, "objects", uniqueHash)); !os.IsNotExist(err) {
		t.Fatal("unique image object was not GC'd")
	}
	if _, exists := a.Config.Get().Role(humanRole.ID); exists {
		t.Fatal("deleted role still in config.json")
	}
	if st := a.LookupRoleState(humanRole.ID); !st.Deleted {
		t.Fatalf("expected permanent deleted tombstone, got %+v", st)
	}
	if _, err := a.GetRole(ctx, humanRole.ID, false); conversation.PublicError(err).Code != "role_deleted" {
		t.Fatalf("expected role_deleted on GetRole for tombstone, got %v", err)
	}

	// 7. Crash-recovery simulation: resume a delete interrupted at native_data_removed!
	archAuto, err := a.SetRoleArchived(ctx, autoRole.ID, true, autoRole.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Put("role-delete", autoRole.ID, RoleDeleteRecord{
		RoleID:    autoRole.ID,
		State:     RoleDeleteNativeDataRemoved,
		StartedAt: model.Now(),
		UpdatedAt: model.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	a.ResumePendingRoleDeletes(ctx)
	if st := a.LookupRoleState(autoRole.ID); !st.Deleted {
		t.Fatalf("ResumePendingRoleDeletes did not finish interrupted delete for %s (%s): %+v", autoRole.ID, archAuto.Revision, st)
	}
}

type remoteImageFixtureRuntime struct {
	automationChatRuntime
	raw []byte
}

func (r *remoteImageFixtureRuntime) ReadImage(_ context.Context, _ conversation.Binding, id string) ([]byte, error) {
	if id == "remote_0123456789abcdef" {
		return r.raw, nil
	}
	return nil, conversation.FailKey("not_found", "err.chatimage.missing")
}

func testTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeleteRolePreservesSharedRemoteImageMediaRef(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle tests require Windows")
	}
	node := newNode(t, &fakeExecutor{})
	a := node.app
	ctx := context.Background()
	pngBytes := testTinyPNG(t)
	rt := &remoteImageFixtureRuntime{raw: pngBytes}
	_ = a.Chat.Close()
	a.chatRuntime = nil
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.EnableImages(filepath.Join(a.Config.Home, "conversations", "images"))
	a.Chat.Start()

	other, err := a.CreateRole(ctx, CreateRoleInput{Name: "归档删图测试"})
	if err != nil {
		t.Fatal(err)
	}
	defConv, err := a.Chat.Call(ctx, conversation.Request{
		Action:    "create",
		Target:    wire.Target{Node: a.Config.Get().NodeID, Role: config.DefaultRoleID},
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Default role imports a runtime remote_ image -> persistRefHook MUST record chat_media_refs!
	readRes, err := a.Chat.Call(ctx, conversation.Request{
		Action:       "image_read",
		Target:       wire.Target{Node: a.Config.Get().NodeID, Role: config.DefaultRoleID},
		Conversation: defConv.Conversation.ID,
		Transfer:     &wire.ImageTransfer{ID: "remote_0123456789abcdef", Variant: "original"},
	})
	if err != nil || readRes.Media == nil || len(readRes.Media.Data) == 0 {
		t.Fatalf("remote_ image_read failed: %+v %v", readRes.Media, err)
	}

	// Sibling role references the identical object hash, then is archived and permanently deleted.
	objHash := model.Digest(pngBytes)
	rc, _, err := a.Store.MediaRefCount(objHash)
	if err != nil || rc < 1 {
		t.Fatalf("expected chat_media_refs count >= 1 after remote_ import, got %d (%v)", rc, err)
	}
	if err := a.Store.RecordMediaRef(other.ID, "conv_other_0123456789abcdef", "img_other_1", objHash); err != nil {
		t.Fatal(err)
	}
	arch, err := a.SetRoleArchived(ctx, other.ID, true, other.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteRole(ctx, other.ID, arch.Revision); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}

	// Shared object MUST survive GC and remain readable by default role.
	if _, err := os.Stat(filepath.Join(a.Config.Home, "conversations", "images", "objects", objHash)); err != nil {
		t.Fatalf("shared remote_ image object was wrongly GC'd: %v", err)
	}
	rt.raw = nil // Prove cached object is served from disk rather than re-fetched.
	readAgain, err := a.Chat.Call(ctx, conversation.Request{
		Action:       "image_read",
		Target:       wire.Target{Node: a.Config.Get().NodeID, Role: config.DefaultRoleID},
		Conversation: defConv.Conversation.ID,
		Transfer:     &wire.ImageTransfer{ID: "remote_0123456789abcdef", Variant: "original"},
	})
	if err != nil || readAgain.Media == nil || len(readAgain.Media.Data) == 0 {
		t.Fatalf("default role remote_ image broke after sibling delete: %+v %v", readAgain.Media, err)
	}
}

func TestDeleteRoleBusySiblingDoesNotPersistDeleting(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle tests require Windows")
	}
	a := newRoleTestApp(t)
	ctx := context.Background()
	other, err := a.CreateRole(ctx, CreateRoleInput{Name: "忙碌测试角色"})
	if err != nil {
		t.Fatal(err)
	}
	arch, err := a.SetRoleArchived(ctx, other.ID, true, other.Revision, false)
	if err != nil {
		t.Fatal(err)
	}

	// Hold the chat configuration barrier to simulate a busy sibling role.
	release, _, err := a.Chat.BeginConfigurationWithBusyRoles()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	err = a.DeleteRole(ctx, other.ID, arch.Revision)
	if conversation.PublicError(err).Code != "busy" {
		t.Fatalf("expected busy when sibling holds barrier, got %v", err)
	}
	if rec, ok := a.getRoleDeleteRecord(other.ID); ok {
		t.Fatalf("busy DeleteRole must NOT persist irreversible deleting state, got %+v", rec)
	}
	if _, exists := a.Config.Get().Role(other.ID); !exists {
		t.Fatal("busy DeleteRole must preserve role in config")
	}
}

func TestDeleteRoleCombinedIntegrityWatchDelegationPeerReplyAndDrafts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle tests require Windows")
	}
	node := newNode(t, &fakeExecutor{})
	a := node.app
	ctx := context.Background()
	rt := &automationChatRuntime{}
	_ = a.Chat.Close()
	a.chatRuntime = nil
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.EnableImages(filepath.Join(a.Config.Home, "conversations", "images"))
	a.Chat.Start()

	other, err := a.CreateRole(ctx, CreateRoleInput{Name: "组合清理测试"})
	if err != nil {
		t.Fatal(err)
	}
	target := wire.Target{Node: a.Config.Get().NodeID, Role: other.ID}
	convRes, err := a.Chat.Call(ctx, conversation.Request{
		CallContext:     conversation.CallContext{Source: "peerA.pair1"},
		Action:          "prepare",
		Target:          target,
		Operation:       model.ID(),
		DelegationDepth: 1,
		SourceRole:      config.DefaultRoleID,
		DelegationID:    model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	convID := convRes.Conversation.ID

	// Seed peer ownership, a chat-watch, and a staged composer image draft for other.
	if err := a.Store.Put("chat-peer-owner", convID, "peerA.pair1"); err != nil {
		t.Fatal(err)
	}
	watchID := model.ID()
	if err := a.Store.Put("chat-watch", watchID, chatWork{
		ID: watchID, RoleID: other.ID, Conversation: convID, Turn: model.ID(), Kind: "command", Target: "cmd_1",
	}); err != nil {
		t.Fatal(err)
	}
	pngBytes := testTinyPNG(t)
	upRes, err := a.Chat.Call(ctx, conversation.Request{
		CallContext: conversation.CallContext{ImageOwner: localImageOwner(other.ID)},
		Action:      "image_upload",
		Target:      target,
		Transfer:    &wire.ImageTransfer{Name: "draft.png", Data: base64.StdEncoding.EncodeToString(pngBytes), Final: true},
	})
	if err != nil || upRes.Media == nil || upRes.Media.ID == "" {
		t.Fatalf("image_upload draft failed: %+v %v", upRes.Media, err)
	}
	if _, err := a.Chat.Call(ctx, conversation.Request{
		CallContext: conversation.CallContext{ImageOwner: localImageOwner(other.ID)},
		Action:      "image_draft",
		Target:      target,
		ImageIDs:    []string{upRes.Media.ID},
	}); err != nil {
		t.Fatalf("image_draft failed: %v", err)
	}

	// Also stage an automation-owner image draft for this role (R3-P2-3) to verify permanent delete purges non-desktop drafts too.
	autoOwner := model.Hash([2]string{"auto-principal-1", convID})
	autoUp, err := a.Chat.Call(ctx, conversation.Request{
		CallContext: conversation.CallContext{ImageOwner: autoOwner},
		Action:      "image_upload",
		Target:      target,
		Transfer:    &wire.ImageTransfer{Name: "auto.png", Data: base64.StdEncoding.EncodeToString(pngBytes), Final: true},
	})
	if err != nil || autoUp.Media == nil || autoUp.Media.ID == "" {
		t.Fatalf("automation image_upload failed: %+v %v", autoUp, err)
	}

	// Archive keeps composer drafts intact; permanent delete cleans drafts, automation uploads, delegation, watch, and preserves peer tombstone.
	arch, err := a.SetRoleArchived(ctx, other.ID, true, other.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if imgs, _ := a.Chat.DraftForSlot(localImageOwner(other.ID), ""); len(imgs) != 1 {
		t.Fatalf("archive must preserve role composer draft, got %+v", imgs)
	}
	if err := a.DeleteRole(ctx, other.ID, arch.Revision); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}
	if imgs, _ := a.Chat.DraftForSlot(localImageOwner(other.ID), ""); len(imgs) != 0 {
		t.Fatalf("permanent delete must purge role composer draft (R2-P2-4), got %+v", imgs)
	}
	if _, err := a.Chat.OutboundImages(autoOwner, []string{autoUp.Media.ID}); err == nil {
		t.Fatal("permanent delete must purge automation staged image draft (R3-P2-3)")
	}

	// 1. chat-delegation MUST be removed (R2-P2-5).
	var delCheck map[string]any
	if err := a.Store.Get("chat-delegation", convID, &delCheck); err == nil {
		t.Fatalf("chat-delegation survived permanent role delete: %+v", delCheck)
	}

	// 2. Late background summary UpdateIfPresent MUST NOT resurrect deleted chat-watch (R2-P1-7).
	updated, err := a.Store.UpdateIfPresent("chat-watch", watchID, chatWork{ID: watchID, Text: "late summary"})
	if err != nil || updated {
		t.Fatalf("expected UpdateIfPresent=false on deleted watch, got updated=%v err=%v", updated, err)
	}

	// 3. Authenticated owner peerA.pair1 polling replies gets terminal Done=true + TerminalReason=role_deleted; non-owner gets forbidden (R2-P1-8, R3-P1-3).
	ownerPeer := model.Peer{ID: "peerA", PairID: "pair1", Chat: true}
	batch, err := a.peerReplies(ctx, ownerPeer, replyQuery{Conversation: convID, Operation: model.ID(), RoleID: other.ID})
	if err != nil || !batch.Done || batch.Answer == "" || batch.TerminalReason != "role_deleted" {
		t.Fatalf("expected terminal role_deleted reply batch for deleted role owner, got batch=%+v err=%v", batch, err)
	}
	strangerPeer := model.Peer{ID: "peerB", PairID: "pair2", Chat: true}
	if _, err := a.peerReplies(ctx, strangerPeer, replyQuery{Conversation: convID, Operation: model.ID(), RoleID: other.ID}); err == nil {
		t.Fatal("expected non-owner peer to remain rejected for deleted conversation")
	}
}

func TestCrossNodeDelegationDeleteNoticeAfterInitialAnswer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle tests require Windows")
	}
	left := newNode(t, &fakeExecutor{})
	right := newNode(t, &fakeExecutor{})
	for _, n := range []*testNode{left, right} {
		_ = n.app.Chat.Close()
		n.app.chatRuntime = nil
		rt := &automationChatRuntime{}
		n.app.Chat = conversation.New(n.app.Config.Get().NodeID, n.app.Store, rt)
		n.app.Chat.SetRoleLookup(n.app.LookupRoleState)
		n.app.Chat.Start()
	}
	pOnLeft := pairNodes(t, left, right)
	ctx := context.Background()
	pOnRight, err := right.app.Peers.Get(left.app.Config.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}

	// Create role on right (B) and a conversation owned by left (A).
	roleB, err := right.app.CreateRole(ctx, CreateRoleInput{Name: "算力专家"})
	if err != nil {
		t.Fatal(err)
	}
	targetB := conversation.Target{Node: right.app.Config.Get().NodeID, Role: roleB.ID}
	createdB, err := right.app.Chat.Call(ctx, conversation.Request{
		CallContext: conversation.CallContext{Source: pOnRight.ID + "." + pOnRight.PairID},
		Action:      "create",
		Target:      targetB,
		Operation:   model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := right.app.Store.Put("chat-peer-owner", createdB.Conversation.ID, pOnRight.ID+"."+pOnRight.PairID); err != nil {
		t.Fatal(err)
	}
	// Create source conversation on left (A) and seed a replyBookmark whose initial answer was ALREADY delivered (Answered=true).
	targetA := conversation.Target{Node: left.app.Config.Get().NodeID, Role: config.DefaultRoleID}
	createdA, err := left.app.Chat.Call(ctx, conversation.Request{
		Action:    "create",
		Target:    targetA,
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	linkID := model.ID()
	link := replyBookmark{
		ID:                  linkID,
		Conversation:        createdA.Conversation.ID,
		Turn:                model.ID(),
		Node:                pOnLeft.ID,
		Pair:                pOnLeft.PairID,
		DestinationNodeID:   pOnLeft.ID,
		DestinationRoleID:   roleB.ID,
		DestinationRoleName: roleB.Name,
		PairBinding:         pOnLeft.PairID,
		Query: replyQuery{
			Conversation: createdB.Conversation.ID,
			Operation:    model.ID(),
			RoleID:       roleB.ID,
			Answered:     true, // First reply already delivered before target role was deleted!
		},
	}
	// Archive and permanently delete roleB on right (B) first, then seed the bookmark on left (A)
	// so left's background reply poller cannot consume it with not_found prior to DeleteRole.
	archB, err := right.app.SetRoleArchived(ctx, roleB.ID, true, roleB.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := right.app.DeleteRole(ctx, roleB.ID, archB.Revision); err != nil {
		t.Fatal(err)
	}
	if err := left.app.Store.Put("chat-reply", link.ID, link); err != nil {
		t.Fatal(err)
	}

	// Left polls right -> MUST persist the role_deleted cancellation notice under independent ID even though Query.Answered was true, and remove bookmark!
	if outcome := left.app.fetchPeerReplies(ctx, link); outcome != replyOK {
		t.Fatalf("expected replyOK, got %v", outcome)
	}
	var stillThere replyBookmark
	if err := left.app.Store.Get("chat-reply", link.ID, &stillThere); err == nil {
		t.Fatalf("bookmark should be removed after role_deleted notice, still present: %+v", stillThere)
	}
	res, err := left.app.Chat.Results(createdA.Conversation.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	wantID := model.Hash([]string{link.ID, "role-deleted"})[:32]
	found := false
	for _, item := range res.Items {
		if item.ID == wantID && item.Kind == "peer" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("R3-P1-3: expected role_deleted notice %q committed to source conversation even after Answered=true, got items=%+v", wantID, res.Items)
	}
}

type countingImageGenerator struct {
	calls atomic.Int32
	png   []byte
}

func (g *countingImageGenerator) GeneratePNG(_ context.Context, _ string) ([]byte, error) {
	g.calls.Add(1)
	return g.png, nil
}

func TestDeletedRoleConversationRejectsAutomationImageUploadAndGenerate(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("role lifecycle tests require Windows")
	}
	node := newNode(t, &fakeExecutor{})
	a := node.app
	ctx := context.Background()
	rt := &automationChatRuntime{}
	_ = a.Chat.Close()
	a.chatRuntime = nil
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.EnableImages(filepath.Join(a.Config.Home, "conversations", "images"))
	gen := &countingImageGenerator{png: testTinyPNG(t)}
	a.Chat.EnableImageGeneration(gen)
	a.Chat.Start()

	other, err := a.CreateRole(ctx, CreateRoleInput{Name: "画师角色"})
	if err != nil {
		t.Fatal(err)
	}
	convRes, err := a.Chat.Call(ctx, conversation.Request{
		Action:    "create",
		Target:    wire.Target{Node: a.Config.Get().NodeID, Role: other.ID},
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	convID := convRes.Conversation.ID
	_, token := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"conversations": {convID}})

	// Archive and permanently delete the role so convID no longer exists.
	arch, err := a.SetRoleArchived(ctx, other.ID, true, other.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteRole(ctx, other.ID, arch.Revision); err != nil {
		t.Fatal(err)
	}

	// R4-P2-4: CLI/MCP upload & generate on deleted conversation MUST return not_found (never fall back to default) and call generator 0 times.
	upResp := testAutomationCall(a, token, "conversations_image_upload", operations.NewID(time.Now()), chatImageInput{
		Conversation: convID,
		Transfer:     conversation.ImageTransfer{Name: "pic.png", Data: base64.StdEncoding.EncodeToString(gen.png), Final: true},
	})
	if upResp.Error == nil || upResp.Error.Code != "not_found" {
		t.Fatalf("R4-P2-4: expected not_found for upload on deleted role conversation, got %+v", upResp)
	}
	genResp := testAutomationCall(a, token, "conversations_image_generate", operations.NewID(time.Now()), generateImageInput{
		Conversation: convID,
		Prompt:       "draw a cat",
	})
	if genResp.Error == nil || genResp.Error.Code != "not_found" {
		t.Fatalf("R4-P2-4: expected not_found for generate on deleted role conversation, got %+v", genResp)
	}
	if gen.calls.Load() != 0 {
		t.Fatalf("R4-P2-4: image generator must not be invoked for deleted conversation, calls=%d", gen.calls.Load())
	}
}
