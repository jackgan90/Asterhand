package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func TestAutomationRolesLifecycleAntiEscalationAndReceipts(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	nodeID := a.Config.Get().NodeID

	// Caller 1: read + edit ONLY (no execute).
	_, editToken := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"node": {nodeID}})
	// Caller 2: read + edit + execute.
	_, execToken := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"node": {nodeID}})

	// 1. roles_create always forces Tools.Enabled = false.
	createOp := operations.NewID(time.Now())
	createdResp := testAutomationCall(a, editToken, "roles_create", createOp, map[string]any{
		"name":        "数学研究员",
		"description": "跟踪最新数学论文",
		"persona":     "专注证明与直觉",
	})
	if createdResp.Error != nil {
		t.Fatalf("roles_create failed: %+v", createdResp.Error)
	}
	var created RoleView
	if err := json.Unmarshal(compactResult(createdResp.Data), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.EffectiveTools || created.Tools.Enabled || created.WorkspaceID == "" {
		t.Fatalf("expected tools disabled and non-empty workspace_id, got %+v", created)
	}

	// Verify operations_get authorizes roles_create receipt cleanly.
	recResp := testAutomationCall(a, editToken, "operations_get", "", map[string]any{"operation_id": createOp})
	if recResp.Error != nil {
		t.Fatalf("operations_get(roles_create) failed: %+v", recResp.Error)
	}

	// 2. roles_patch on tools-disabled role allows edit-only caller to edit persona & name.
	patchOp1 := operations.NewID(time.Now())
	patchedResp := testAutomationCall(a, editToken, "roles_patch", patchOp1, map[string]any{
		"role_id":           created.ID,
		"expected_revision": created.Revision,
		"persona":           "更新后的数学人设",
	})
	if patchedResp.Error != nil {
		t.Fatalf("roles_patch on tools-disabled role failed: %+v", patchedResp.Error)
	}
	var patched RoleView
	_ = json.Unmarshal(compactResult(patchedResp.Data), &patched)

	// Verify operations_get authorizes "role:<id>" receipt target properly!
	recPatch := testAutomationCall(a, editToken, "operations_get", "", map[string]any{"operation_id": patchOp1})
	if recPatch.Error != nil {
		t.Fatalf("operations_get(roles_patch) with role: target failed: %+v", recPatch.Error)
	}

	// 3. Enable tools via human config update -> edit-only caller MUST NOT modify persona/model_override!
	updatedCfg, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		for i := range c.Roles {
			if c.Roles[i].ID == created.ID {
				c.Roles[i].Tools.Enabled = true
				c.Roles[i].Revision = "rev-tools-on"
			}
		}
		return c, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = updatedCfg

	deniedPatch := testAutomationCall(a, editToken, "roles_patch", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": "rev-tools-on",
		"persona":           "未经授权的高权人设修改",
	})
	if deniedPatch.Error == nil || deniedPatch.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden for edit-only persona patch on tools-enabled role, got %+v", deniedPatch.Error)
	}

	// Edit-only caller CAN still edit description on tools-enabled role.
	descPatch := testAutomationCall(a, editToken, "roles_patch", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": "rev-tools-on",
		"description":       "纯简介更新",
	})
	if descPatch.Error != nil {
		t.Fatalf("description patch by edit-only caller failed: %+v", descPatch.Error)
	}
	var afterDesc RoleView
	_ = json.Unmarshal(compactResult(descPatch.Data), &afterDesc)

	// Caller WITH execute CAN update persona on tools-enabled role.
	execPatch := testAutomationCall(a, execToken, "roles_patch", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": afterDesc.Revision,
		"persona":           "具备 execute 权限的人设修改",
	})
	if execPatch.Error != nil {
		t.Fatalf("persona patch by execute caller failed: %+v", execPatch.Error)
	}
	var afterExec RoleView
	_ = json.Unmarshal(compactResult(execPatch.Data), &afterExec)

	// 4. Live IDENTITY.md drift (even before Web check_sync runs, and even if
	//    automation tries to rename to the exact same backend name!) MUST block
	//    automation rename with human_required.
	idPath := filepath.Join(executor.RoleWorkspaceDir(executor.RuntimeRootDir(a.Config.Home), created.ID), "IDENTITY.md")
	if err := os.MkdirAll(filepath.Dir(idPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idPath, []byte("# IDENTITY.md\n\n- **Name:** 试图绕过漂移改名\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	driftRename := testAutomationCall(a, execToken, "roles_patch", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": afterExec.Revision,
		"name":              "试图绕过漂移改名",
	})
	if driftRename.Error == nil || driftRename.Error.Code != "human_required" {
		t.Fatalf("expected human_required when renaming with live IDENTITY.md drift, got %+v", driftRename.Error)
	}

	// 5. Archiving tools-enabled role IS allowed for edit-only automation,
	//    but restoring a tools-enabled role MUST return human_required!
	archResp := testAutomationCall(a, editToken, "roles_archive", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": afterExec.Revision,
		"archived":          true,
	})
	if archResp.Error != nil {
		t.Fatalf("roles_archive(true) failed: %+v", archResp.Error)
	}
	var archived RoleView
	_ = json.Unmarshal(compactResult(archResp.Data), &archived)
	if !archived.Archived {
		t.Fatalf("expected archived=true, got %+v", archived)
	}

	unarchDenied := testAutomationCall(a, execToken, "roles_archive", operations.NewID(time.Now()), map[string]any{
		"role_id":           created.ID,
		"expected_revision": archived.Revision,
		"archived":          false,
	})
	if unarchDenied.Error == nil || unarchDenied.Error.Code != "human_required" {
		t.Fatalf("expected human_required when restoring tools-enabled role via automation, got %+v", unarchDenied.Error)
	}

	// 6. roles_list & roles_get respect include_archived.
	activeList := testAutomationCall(a, editToken, "roles_list", "", map[string]any{})
	if activeList.Error != nil {
		t.Fatalf("roles_list failed: %+v", activeList.Error)
	}
	allList := testAutomationCall(a, editToken, "roles_list", "", map[string]any{"include_archived": true})
	if allList.Error != nil {
		t.Fatalf("roles_list(include_archived) failed: %+v", allList.Error)
	}
	var activePayload, allPayload struct {
		Items []RoleView `json:"items"`
	}
	_ = json.Unmarshal(compactResult(activeList.Data), &activePayload)
	_ = json.Unmarshal(compactResult(allList.Data), &allPayload)
	if len(activePayload.Items) != 1 || len(allPayload.Items) != 2 {
		t.Fatalf("unexpected role counts: active=%d all=%d", len(activePayload.Items), len(allPayload.Items))
	}
}

func TestAutomationRolesRedactsTrustRulesPaginatesAndArchivedReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("workspace archived read-only test requires Windows")
	}
	node := newNode(t, &fakeExecutor{})
	a := node.app
	nodeID := a.Config.Get().NodeID
	_, execToken := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{"node": {nodeID}})

	// 1. Seed a TrustRule with a raw host path on default role; CLI/MCP MUST NOT leak it.
	if _, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		c.Roles[0].Tools.TrustRules = []config.TrustRule{
			{ID: "tr_secret_1", Kind: "folder", Pattern: `C:\Users\SecretOwner\PrivateFinance`, Action: "allow", Label: "PrivateFinance"},
		}
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, op := range []struct {
		name string
		args map[string]any
	}{
		{"roles_list", map[string]any{}},
		{"roles_get", map[string]any{"role_id": config.DefaultRoleID}},
	} {
		resp := testAutomationCall(a, execToken, op.name, "", op.args)
		if resp.Error != nil {
			t.Fatalf("%s failed: %+v", op.name, resp.Error)
		}
		raw := string(compactResult(resp.Data))
		if strings.Contains(raw, "SecretOwner") || strings.Contains(raw, "PrivateFinance") || strings.Contains(raw, "trust_rules") {
			t.Fatalf("%s leaked raw TrustRules host path: %s", op.name, raw)
		}
		if !strings.Contains(raw, `"trust_rule_count":1`) {
			t.Fatalf("%s missing trust_rule_count: %s", op.name, raw)
		}
	}

	// 2. Create 3 extra roles with large personas -> roles_list omits full persona and paginates with limit/cursor.
	bigPersona := strings.Repeat("详细角色指令内容", 100)
	var archivedRole RoleView
	for i := 0; i < 3; i++ {
		r, err := a.CreateRole(t.Context(), CreateRoleInput{
			Name:    fmt.Sprintf("分页角色_%d", i+1),
			Persona: bigPersona,
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			archivedRole = r
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		args := map[string]any{"limit": 2}
		if cursor != "" {
			args["cursor"] = cursor
		}
		resp := testAutomationCall(a, execToken, "roles_list", "", args)
		if resp.Error != nil {
			t.Fatalf("roles_list page %d failed: %+v", page, resp.Error)
		}
		raw := compactResult(resp.Data)
		if strings.Contains(string(raw), "详细角色指令内容") {
			t.Fatalf("roles_list summary leaked full persona: %d bytes", len(raw))
		}
		var out struct {
			Items      []AutomationRoleSummary `json:"items"`
			NextCursor string                  `json:"next"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		for _, item := range out.Items {
			seen[item.ID] = true
		}
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	if len(seen) != 4 {
		t.Fatalf("paginated roles_list saw %d roles, want 4", len(seen))
	}

	// 3. Seed a workspace file in archivedRole, archive it, and verify read-only inspection works while mutations fail.
	wsDir := executor.RoleWorkspaceDir(executor.RuntimeRootDir(a.Config.Home), archivedRole.ID)
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "notes.md"), []byte("archived study notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoleArchived(t.Context(), archivedRole.ID, true, archivedRole.Revision, false); err != nil {
		t.Fatal(err)
	}
	_, wsToken := grantTestAutomation(t, a, []string{"read", "edit", "execute"}, map[string][]string{
		"node":       {nodeID},
		"workspaces": {archivedRole.WorkspaceID},
	})
	listFiles := testAutomationCall(a, wsToken, "workspace_files_list", "", map[string]any{"workspace_id": archivedRole.WorkspaceID})
	if listFiles.Error != nil || !strings.Contains(string(compactResult(listFiles.Data)), "notes.md") {
		t.Fatalf("workspace_files_list on archived role failed: data=%s err=%+v", string(compactResult(listFiles.Data)), listFiles.Error)
	}
	readFile := testAutomationCall(a, wsToken, "workspace_files_read", "", map[string]any{"workspace_id": archivedRole.WorkspaceID, "path": "notes.md"})
	if readFile.Error != nil || !strings.Contains(string(compactResult(readFile.Data)), "YXJjaGl2ZWQgc3R1ZHkgbm90ZXM=") {
		t.Fatalf("workspace_files_read on archived role failed: data=%s err=%+v", string(compactResult(readFile.Data)), readFile.Error)
	}
	mutateFile := testAutomationCall(a, wsToken, "workspace_files_mutate", operations.NewID(time.Now()), map[string]any{
		"workspace_id": archivedRole.WorkspaceID,
		"mutations":    []map[string]any{{"action": "write", "path": "notes.md", "content": "forbidden write"}},
	})
	if mutateFile.Error == nil {
		t.Fatal("expected workspace_files_mutate on archived role to fail")
	}

	// 4. conversation_results on a non-default role works even when role_id is omitted.
	_ = a.Chat.Close()
	a.chatRuntime = nil
	a.Chat = conversation.New(nodeID, a.Store, &automationChatRuntime{})
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.Start()
	activeRoles := a.ListRoles(false)
	var nonDefID string
	for _, r := range activeRoles {
		if r.ID != config.DefaultRoleID {
			nonDefID = r.ID
			break
		}
	}
	convRes, err := a.Chat.Call(t.Context(), conversation.Request{
		Action:    "create",
		Target:    wire.Target{Node: nodeID, Role: nonDefID},
		Operation: model.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.InsertChatResult(convRes.Conversation.ID, nonDefID, "res_nondef_1", "digest1", wire.ResultMessage{
		ID:           "res_nondef_1",
		Conversation: convRes.Conversation.ID,
		Kind:         "command",
		Text:         "non-default background result",
	}); err != nil {
		t.Fatal(err)
	}
	_, convToken := grantTestAutomation(t, a, []string{"read"}, map[string][]string{
		"node":          {nodeID},
		"conversations": {convRes.Conversation.ID},
	})
	resCall := testAutomationCall(a, convToken, "conversation_results", "", map[string]any{
		"conversation_id": convRes.Conversation.ID,
	})
	if resCall.Error != nil || !strings.Contains(string(compactResult(resCall.Data)), "non-default background result") {
		t.Fatalf("conversation_results without role_id failed on non-default role: data=%s err=%+v", string(compactResult(resCall.Data)), resCall.Error)
	}

	// 5. Empty workspace_id on read-only workspace_files_read MUST return workspace_required (R2-P2-6).
	emptyWS := testAutomationCall(a, wsToken, "workspace_files_read", "", map[string]any{
		"workspace_id": "",
		"path":         "notes.md",
	})
	if emptyWS.Error == nil || emptyWS.Error.Code != "workspace_required" {
		t.Fatalf("expected workspace_required for empty workspace_id, got %+v", emptyWS.Error)
	}

	// 6. Multi-node hello directory stays inside 96 KiB IPC frame budget (R2-P2-8).
	bigRoles := make(wire.Roles, 0, 32)
	bigRoles = append(bigRoles, wire.RoleChoice{Role: config.DefaultRoleID, Default: true, Description: strings.Repeat("简介", 40)})
	for i := 1; i < 32; i++ {
		bigRoles = append(bigRoles, wire.RoleChoice{
			Role:        fmt.Sprintf("r_%016x", i),
			Name:        fmt.Sprintf("角色名称%02d", i),
			Description: strings.Repeat("专业领域说明文字", 15),
		})
	}
	hugeHello := conversation.Response{}
	for n := 0; n < 15; n++ {
		hugeHello.Nodes = append(hugeHello.Nodes, wire.NodeChoice{
			Node:  fmt.Sprintf("NODE%022d", n),
			Name:  fmt.Sprintf("节点_%02d", n),
			Roles: append(wire.Roles(nil), bigRoles...),
		})
	}
	fitLocalDirectoryFrame(&hugeHello)
	if raw, err := json.Marshal(hugeHello); err != nil || len(raw) > 96*1024 {
		t.Fatalf("fitLocalDirectoryFrame failed to bound hello response: len=%d err=%v", len(raw), err)
	}
}

func TestMultiNodeByteBudgetAndArchivedHistoryCapacity(t *testing.T) {
	node := newNode(t, &fakeExecutor{})
	a := node.app
	nodeID := a.Config.Get().NodeID

	// 1. R2-P2-7: 35 archived roles owned by peerP must ALL be discovered (> 32 active cap) and pass peer metadata validation.
	p := model.Peer{ID: "PEER_HIST_0000000000000001", PairID: "pair1", Name: "RemotePeer", Chat: true}
	owner := p.ID + "." + p.PairID
	if _, err := a.Config.Update(func(c config.Config) (config.Config, error) {
		for i := 0; i < 35; i++ {
			id := fmt.Sprintf("r_%016x", i+1)
			c.Roles = append(c.Roles, config.RoleConfig{
				ID: id, Name: fmt.Sprintf("归档角色%02d", i+1), Archived: true, Revision: fmt.Sprintf("rev-%d", i),
			})
		}
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 35; i++ {
		id := fmt.Sprintf("r_%016x", i+1)
		convID := fmt.Sprintf("conv_hist_%016x", i+1)
		if err := a.Store.Put("chat-conversation", convID, json.RawMessage(`{"version":1,"conversation":{"id":"`+convID+`","target":{"node_id":"`+nodeID+`","role_id":"`+id+`"}}}`)); err != nil {
			t.Fatal(err)
		}
		if err := a.Store.Put("chat-peer-owner", convID, owner); err != nil {
			t.Fatal(err)
		}
	}
	histRoles := a.peerArchivedHistoryRoles(p)
	if len(histRoles) != 35 {
		t.Fatalf("expected 35 archived history roles, got %d", len(histRoles))
	}

	// 2. R2-P2-8: 8 peers each caching 32 verbose roles -> default nodes_list paginates cleanly by byte budget (no response_too_large).
	verboseRoles := make([]wire.RoleChoice, 0, 32)
	verboseRoles = append(verboseRoles, wire.RoleChoice{Role: config.DefaultRoleID, Default: true, Description: strings.Repeat("默认全能助手描述", 10)})
	for i := 1; i < 32; i++ {
		verboseRoles = append(verboseRoles, wire.RoleChoice{
			Role:        fmt.Sprintf("r_%016x", i),
			Name:        fmt.Sprintf("专家角色_%02d", i),
			Description: strings.Repeat("负责领域研究与分析说明", 8),
		})
	}
	allowedNodes := []string{nodeID}
	for idx := 0; idx < 8; idx++ {
		pid := fmt.Sprintf("PEER_NODE_%016d", idx+1)
		allowedNodes = append(allowedNodes, pid)
		pr := model.Peer{ID: pid, PairID: "pairX", Name: fmt.Sprintf("办公节点%d", idx+1), Endpoint: "127.0.0.1:9999", Chat: true}
		if err := a.Store.Put("peer", pid, pr); err != nil {
			t.Fatal(err)
		}
		if err := a.Store.Put("peer-info", pid, struct {
			Pair string `json:"pair_id"`
			peer.Observation
		}{
			Pair: "pairX",
			Observation: peer.Observation{
				Checked: model.Now(),
				Info: peer.Info{
					NodeID: pid, Name: pr.Name, Endpoint: pr.Endpoint, Protocol: peer.ProtocolVersion,
					Chat: true, Roles: verboseRoles, HistoryRoles: histRoles,
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	_, token := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"node": allowedNodes})
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for pages < 20 {
		pages++
		args := map[string]any{}
		if cursor != "" {
			args["cursor"] = cursor
		}
		resp := testAutomationCall(a, token, "nodes_list", "", args)
		if resp.Error != nil {
			t.Fatalf("nodes_list page %d failed: %+v", pages, resp.Error)
		}
		raw := compactResult(resp.Data)
		if len(raw) >= 64*1024 {
			t.Fatalf("nodes_list page %d exceeded 64 KiB budget: %d", pages, len(raw))
		}
		var page struct {
			Items []map[string]any `json:"items"`
			Next  string           `json:"next"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			seen[item["node_id"].(string)] = true
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if len(seen) != 9 || pages < 2 {
		t.Fatalf("expected all 9 nodes across >=2 byte-budgeted pages, got seen=%d pages=%d", len(seen), pages)
	}

	// 3. R3-P2-6: 10 nodes × (32 active + 32 archived) long Chinese roles MUST stay <= 96 KiB AND preserve ALL 320 archived roles (0 dropped)!
	var bigHello conversation.Response
	for n := 0; n < 10; n++ {
		nid := fmt.Sprintf("NODE_DIR_%016d", n+1)
		nname := fmt.Sprintf("多角色桌面工作站节点名称_%02d", n+1)
		act := make(wire.Roles, 0, 32)
		arc := make(wire.Roles, 0, 32)
		for j := 0; j < 32; j++ {
			act = append(act, wire.RoleChoice{
				Role:        fmt.Sprintf("r_%04x%012x", n+1, j+1),
				Name:        fmt.Sprintf("长名称活跃专业顾问角色_%02d_%02d_辅助开发研究", n+1, j+1),
				Description: strings.Repeat("详细领域说明", 10),
			})
			arc = append(arc, wire.RoleChoice{
				Role: fmt.Sprintf("r_%04x%012x", n+101, j+1),
				Name: fmt.Sprintf("长名称历史归档专家角色_%02d_%02d_归档记录", n+1, j+1),
			})
		}
		bigHello.Nodes = append(bigHello.Nodes, wire.NodeChoice{Node: nid, Name: nname, Roles: act})
		bigHello.HistoryTargets = append(bigHello.HistoryTargets, wire.NodeChoice{Node: nid, Name: nname, Roles: arc})
	}
	rawBefore, err := json.Marshal(bigHello)
	if err != nil || len(rawBefore) <= 96*1024 {
		t.Fatalf("expected uncompressed 10-node directory > 96 KiB, got %d err=%v", len(rawBefore), err)
	}
	fitLocalDirectoryFrame(&bigHello)
	rawAfter, err := json.Marshal(bigHello)
	if err != nil || len(rawAfter) > 96*1024 {
		t.Fatalf("R3-P2-6: fitLocalDirectoryFrame failed to fit <= 96 KiB: len=%d err=%v", len(rawAfter), err)
	}
	totalArchived := 0
	for _, h := range bigHello.HistoryTargets {
		totalArchived += len(h.Roles)
	}
	if totalArchived != 320 {
		t.Fatalf("R3-P2-6: fitLocalDirectoryFrame dropped archived history roles: got %d/320", totalArchived)
	}
}
