package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestSameNodeDelegationOfflineRepliesAndHumanTakeover(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	// Explicitly disable PeerListen to prove same-node delegation replies never depend on peer networking.
	cfg := a.Config.Get()
	cfg.PeerListen = ""
	cfg.Name = "客厅PC"
	if err := a.Config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	toolsOn := false
	teacher, err := a.CreateRole(t.Context(), CreateRoleInput{
		Name:         "英语老师",
		Description:  "专注英语写作与口语",
		ToolsEnabled: &toolsOn,
	})
	if err != nil {
		t.Fatalf("CreateRole teacher: %v", err)
	}

	rt := &peerTestRuntime{turns: make(chan conversation.Submission, 16)}
	rt.segments = map[string]string{"native-message-000002": "英语老师已完成批改"}
	_ = a.Chat.Close()
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.Start()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.startPeerReplies(ctx)

	// Prepare source conversation on default role.
	srcPrep, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:    "prepare",
		Target:    a.Chat.Target(),
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatalf("prepare source: %v", err)
	}
	sourceConv := srcPrep.Conversation.ID
	sourceTurn := model.ID()

	// 1. Self-delegation (default -> default) MUST fail.
	if _, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Conversation: sourceConv,
		Turn:         sourceTurn,
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id": a.Chat.Target().Node,
			"role_id":        config.DefaultRoleID,
			"text":           "self ping",
		},
	}); err == nil {
		t.Fatal("expected self-delegation to be rejected")
	}

	// 2. 2-hop delegation (DelegationDepth == 1) MUST fail at chatNodeSend.
	if _, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:          config.DefaultRoleID,
		DelegationDepth: 1,
		Conversation:    sourceConv,
		Turn:            sourceTurn,
		OperationID:     model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id": a.Chat.Target().Node,
			"role_id":        teacher.ID,
			"text":           "two-hop attempt",
		},
	}); err == nil {
		t.Fatal("expected 2-hop delegation to be rejected")
	}

	// 3. Valid same-node delegation default -> teacher succeeds even with PeerListen == "".
	out, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Conversation: sourceConv,
		Turn:         sourceTurn,
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id": a.Chat.Target().Node,
			"role_id":        teacher.ID,
			"text":           "请帮我检查这段英文",
		},
	})
	if err != nil {
		t.Fatalf("same-node delegation failed: %v", err)
	}
	resMap := out.(map[string]any)
	destConv := resMap["conversation_id"].(string)
	if resMap["role_id"] != teacher.ID {
		t.Fatalf("unexpected role_id: %+v", resMap)
	}

	sub := readSubmission(t, rt)
	if sub.DelegationDepth != 1 || sub.SourceRole != config.DefaultRoleID || sub.OriginKind != "agent" {
		t.Fatalf("unexpected delegated submission: %+v", sub)
	}

	// 4. Mirrored reply arrives in source conversation with @角色名(节点名) prefix even when PeerListen == "".
	await(t, "local mirrored reply", func() bool {
		page, _ := a.Chat.Results(sourceConv, 0, 0)
		return len(page.Items) == 1 && strings.Contains(page.Items[0].Text, "@英语老师(客厅PC)") && strings.Contains(page.Items[0].Text, "英语老师已完成批改")
	})

	// 5. Destination conversation is projected as non-shared local delegation and has zero duplicate local unread on B.
	sel, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:       "select",
		Target:       wire.Target{Node: a.Chat.Target().Node, Role: teacher.ID},
		Conversation: destConv,
	})
	if err != nil {
		t.Fatalf("select dest conv: %v", err)
	}
	if sel.Conversation == nil || sel.Conversation.Shared || !sel.Conversation.Delegated || sel.Conversation.SourceRole != config.DefaultRoleID {
		t.Fatalf("unexpected local delegation projection: %+v", sel.Conversation)
	}
	teacherInbox, err := a.Chat.Call(t.Context(), conversation.Request{
		Action: "inbox",
		Target: wire.Target{Node: a.Chat.Target().Node, Role: teacher.ID},
	})
	if err != nil {
		t.Fatalf("teacher inbox: %v", err)
	}
	if teacherInbox.Inbox == nil || teacherInbox.Inbox.UnreadCount != 0 {
		t.Fatalf("expected 0 duplicate unread on teacher for local delegation, got %+v", teacherInbox.Inbox)
	}

	// 6. Local human directly replies on B WITHOUT join_shared -> succeeds and permanently closes model delegation continuation!
	humanReply, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:       "enqueue",
		Target:       wire.Target{Node: a.Chat.Target().Node, Role: teacher.ID},
		Conversation: destConv,
		Operation:    model.ID(),
		Text:         "我自己继续追问一个语法问题",
	})
	if err != nil || humanReply.Turn == nil {
		t.Fatalf("local human follow-up failed: %v", err)
	}
	sub2 := readSubmission(t, rt)
	if sub2.DelegationDepth != 0 || sub2.OriginKind != "human" {
		t.Fatalf("unexpected human follow-up submission: %+v", sub2)
	}

	// 7. Subsequent model delegation from A into destConv MUST now be permanently rejected!
	if _, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Conversation: sourceConv,
		Turn:         model.ID(),
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id":  a.Chat.Target().Node,
			"role_id":         teacher.ID,
			"conversation_id": destConv,
			"text":            "should be closed after human takeover",
		},
	}); err == nil {
		t.Fatal("expected model delegation continuation to be closed after human follow-up")
	} else if code := conversation.PublicError(err).Code; code != "forbidden" {
		t.Fatalf("expected forbidden after human takeover, got %q (%v)", code, err)
	}
}

func TestNodesList32RolesFitsPlatformBudgetWithPagination(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	toolsOff := false
	longDesc := strings.Repeat("数学与计算机科学前沿研究专家简介", 10)
	for i := 0; i < 31; i++ {
		if _, err := a.CreateRole(t.Context(), CreateRoleInput{
			Name:         fmt.Sprintf("研究员_%02d", i+1),
			Description:  longDesc,
			ToolsEnabled: &toolsOff,
		}); err != nil {
			t.Fatalf("create role %d: %v", i+1, err)
		}
	}
	seenRoles := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		args := workspace.PlatformArgs{"limit": float64(25), "refresh": false}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err := a.chatNodesList(t.Context(), args)
		if err != nil {
			t.Fatalf("chatNodesList page %d failed: %v", page, err)
		}
		if !workspace.PlatformJSONFits(res) {
			t.Fatalf("chatNodesList page %d exceeded 32 KiB platform budget", page)
		}
		m := res.(map[string]any)
		items := m["items"].([]map[string]any)
		for _, item := range items {
			if item["node_id"] == a.Config.Get().NodeID {
				for _, r := range item["roles"].(wire.Roles) {
					seenRoles[r.Role] = true
				}
			}
		}
		next, _ := m["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seenRoles) != 32 {
		t.Fatalf("expected all 32 active roles across paginated nodes_list, got %d", len(seenRoles))
	}
	_ = time.Second
}

type gatedDelegationRuntime struct {
	*peerTestRuntime
	release chan struct{}
}

func (rt *gatedDelegationRuntime) Submit(ctx context.Context, b conversation.Binding, s conversation.Submission) (conversation.Receipt, error) {
	receipt, err := rt.peerTestRuntime.Submit(ctx, b, s)
	select {
	case <-rt.release:
		return receipt, err
	case <-ctx.Done():
		return conversation.Receipt{}, ctx.Err()
	}
}

func (rt *gatedDelegationRuntime) releaseAndCheckWithdrawal(t *testing.T, chat *conversation.Service, target wire.Target, operation string) {
	t.Helper()
	close(rt.release)
	await(t, "withdrawn local delegation leaves the queue", func() bool {
		resp, err := chat.Call(t.Context(), conversation.Request{Action: "queue", Target: target})
		return err == nil && resp.Queue != nil && len(resp.Queue.Entries) == 0 &&
			len(resp.Queue.Failures) == 1 && resp.Queue.Failures[0].Operation == operation
	})
	if rt.sends.Load() != 1 || len(rt.turns) != 0 {
		t.Fatal("withdrawn local delegation reached the runtime")
	}
}

func TestLocalDelegationPropagatesPeerAuthAndRevokes(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	toolsOff := false
	teacher, err := a.CreateRole(t.Context(), CreateRoleInput{
		Name:         "英语助教",
		ToolsEnabled: &toolsOff,
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	rt := &peerTestRuntime{turns: make(chan conversation.Submission, 8)}
	// Keep the first dispatch in flight until the second turn has been
	// reconciled. The queue worker cannot publish a failure on our behalf.
	gated := &gatedDelegationRuntime{peerTestRuntime: rt, release: make(chan struct{})}
	_ = a.Chat.Close()
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, gated)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.Start()

	srcPrep, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:    "prepare",
		Target:    a.Chat.Target(),
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatalf("prepare source: %v", err)
	}

	// Simulate peer A -> B1 -> same-node local delegation to B2 carrying peer Source & Grant.
	out, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Source:       "peer-node-A",
		Grant:        "grant-peer-A-1",
		Conversation: srcPrep.Conversation.ID,
		Turn:         model.ID(),
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id": a.Chat.Target().Node,
			"role_id":        teacher.ID,
			"text":           "forwarded from peer A",
		},
	})
	if err != nil {
		t.Fatalf("chatNodeSend: %v", err)
	}
	destConv := out.(map[string]any)["conversation_id"].(string)

	sub := readSubmission(t, rt)
	if sub.Source != "peer-node-A" || sub.Grant != "grant-peer-A-1" || sub.DelegationDepth != 1 || sub.SourceRole != config.DefaultRoleID {
		t.Fatalf("peer auth context not propagated to local delegation: %+v", sub)
	}

	// Destination conversation remains local (Shared=false) while carrying derived peer auth.
	target := wire.Target{Node: a.Chat.Target().Node, Role: teacher.ID}
	sel, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:       "select",
		Target:       target,
		Conversation: destConv,
	})
	if err != nil || sel.Conversation == nil || sel.Conversation.Shared || !sel.Conversation.Delegated {
		t.Fatalf("unexpected local delegation projection: %+v (%v)", sel.Conversation, err)
	}

	// Enqueue a second delegated turn into the same conversation via chatNodeSend and verify RevokePeer cancels it.
	out2, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Source:       "peer-node-A",
		Grant:        "grant-peer-A-1",
		Conversation: srcPrep.Conversation.ID,
		Turn:         model.ID(),
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id":  a.Chat.Target().Node,
			"role_id":         teacher.ID,
			"conversation_id": destConv,
			"text":            "queued peer derived work",
		},
	})
	if err != nil {
		t.Fatalf("second chatNodeSend: %v", err)
	}
	op2Out := out2.(map[string]any)["operation_id"].(string)
	a.Chat.RevokePeer("peer-node-A")
	st, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:       "reconcile",
		Target:       target,
		Conversation: destConv,
		Operation:    op2Out,
	})
	if err != nil {
		t.Fatalf("reconcile after RevokePeer: %v", err)
	}
	if st.Turn == nil || st.Turn.Operation != op2Out || st.Turn.Delivery != "rejected" || st.Turn.Run != "failed" {
		t.Fatalf("expected peer-derived local delegation turn to be withdrawn on RevokePeer, got %+v", st.Turn)
	}
	gated.releaseAndCheckWithdrawal(t, a.Chat, target, op2Out)
}

func TestDelegationCannotHijackBlankPrivateConversation(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	toolsOff := false
	teacher, err := a.CreateRole(t.Context(), CreateRoleInput{Name: "私人目标角色", ToolsEnabled: &toolsOff})
	if err != nil {
		t.Fatal(err)
	}
	rt := &peerTestRuntime{turns: make(chan conversation.Submission, 8)}
	_ = a.Chat.Close()
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.Start()

	srcPrep, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:    "prepare",
		Target:    a.Chat.Target(),
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Create a blank private conversation on teacher (0 messages sent).
	blankPrivate, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:    "create",
		Target:    wire.Target{Node: a.Chat.Target().Node, Role: teacher.ID},
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Model delegation targeting that blank private conversation_id MUST be rejected.
	if _, err := a.chatNodeSend(t.Context(), workspace.PlatformRequest{
		RoleID:       config.DefaultRoleID,
		Conversation: srcPrep.Conversation.ID,
		Turn:         model.ID(),
		OperationID:  model.ID(),
		Args: workspace.PlatformArgs{
			"target_node_id":  a.Chat.Target().Node,
			"role_id":         teacher.ID,
			"conversation_id": blankPrivate.Conversation.ID,
			"text":            "hijack blank private conversation",
		},
	}); err == nil {
		t.Fatal("expected delegation into blank private conversation to be rejected")
	} else if code := conversation.PublicError(err).Code; code != "forbidden" {
		t.Fatalf("expected forbidden, got %q (%v)", code, err)
	}
}
