//go:build windows

package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/web/panel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPanelStdioChild(t *testing.T) {
	if os.Getenv("ASTERHAND_PANEL_CHILD") != "1" {
		return
	}
	caller := os.Getenv("ASTERHAND_PANEL_CALLER")
	if caller == "" {
		caller = "codex"
	}
	if err := automation.RunMCPWithPanel(context.Background(), []string{"--home", os.Getenv("ASTERHAND_PANEL_HOME"), "--caller", caller}, os.Stderr, AutomationDefinitions(), panel.DesktopPanelHTML); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type panelFakeAGY struct{ stubWorkerAdapter }

func (*panelFakeAGY) HarnessID() string { return harnesses.HarnessAntigravity }

func panelTestNode(t *testing.T, adapter workers.Adapter) (*App, string) {
	t.Helper()
	a := newNode(t, &fakeExecutor{}).app
	a.Harnesses.AntigravityConfigPath = filepath.Join(a.Config.Home, "agy-test.json")
	a.Harnesses.ClaudeConfigPath = filepath.Join(a.Config.Home, "claude-test.json")
	a.Harnesses.DisableVersionProbe = true
	// Never register the test node with the daily Codex installation.
	a.Harnesses.CmdRunner = func(context.Context, string, ...string) (string, string, error) {
		return "", "No MCP server named 'asterhand' found.", os.ErrNotExist
	}
	if adapter != nil {
		if err := a.Workers.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		svc, err := workers.NewServiceWithHooks(a.Config.Home, a.Harnesses, a.workerServiceHooks(), adapter)
		if err != nil {
			t.Fatal(err)
		}
		a.Workers = svc
	}
	exe := filepath.Join(a.Config.Home, "agy.exe")
	if adapter == nil {
		path, err := exec.LookPath("agy.exe")
		if err != nil {
			t.Fatal(err)
		}
		exe = path
	} else if err := os.WriteFile(exe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessAntigravity, ManualPath: &exe, CollabWorkerEnabled: new(true)},
		{HarnessID: harnesses.HarnessCodex, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	return a, t.TempDir()
}

type testPanelSession struct {
	t   *testing.T
	ctx context.Context
	cs  *mcp.ClientSession
	ui  bool
}

func connectTestPanel(t *testing.T, a *App, ui bool) *testPanelSession {
	t.Helper()
	return connectTestPanelWithForm(t, a, ui, nil)
}

func connectTestPanelWithForm(t *testing.T, a *App, ui bool, elicit func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) *testPanelSession {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPanelStdioChild$")
	cmd.Env = append(os.Environ(), "ASTERHAND_PANEL_CHILD=1", "ASTERHAND_PANEL_HOME="+a.Config.Home)
	if binary := os.Getenv("ASTERHAND_AUTOMATION_BINARY"); binary != "" {
		cmd = exec.Command(binary, "mcp", "--home", a.Config.Home, "--caller", "codex")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stderr = os.Stderr
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	opts := &mcp.ClientOptions{ElicitationHandler: elicit}
	if ui {
		opts.Capabilities = &mcp.ClientCapabilities{Extensions: map[string]any{
			"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{"text/html;profile=mcp-app"}},
		}}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "codex-mcp-client", Version: "test"}, opts)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return &testPanelSession{t, ctx, cs, ui}
}

func (s *testPanelSession) tool(thread, name string, args any) automation.Response {
	s.t.Helper()
	out, _ := s.callWithMeta(thread, name, args)
	return out
}

func (s *testPanelSession) callWithMeta(thread, name string, args any) (automation.Response, mcp.Meta) {
	s.t.Helper()
	meta := mcp.Meta{}
	if thread != "" {
		meta["threadId"] = thread
	}
	res, err := s.cs.CallTool(s.ctx, &mcp.CallToolParams{Meta: meta, Name: name, Arguments: args})
	if err != nil {
		s.t.Fatalf("tool %s: %v", name, err)
	}
	var out automation.Response
	if err = json.Unmarshal(compactResult(res.StructuredContent), &out); err != nil || out.Version != automation.APIVersion {
		s.t.Fatalf("invalid envelope for %s: %v, isError=%v", name, err, res.IsError)
	}
	return out, res.Meta
}

func (s *testPanelSession) data(thread, name string, args any) map[string]any {
	s.t.Helper()
	res := s.tool(thread, name, args)
	if res.Error != nil {
		s.t.Fatalf("%s: %+v", name, res.Error)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		s.t.Fatalf("missing data for %s", name)
	}
	return data
}

func (s *testPanelSession) checkTools(enabled bool) {
	s.t.Helper()
	ui := s.ui && enabled
	listed, err := s.cs.ListTools(s.ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	seen := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		if seen[tool.Name] != nil || strings.HasPrefix(tool.Name, "_desktop_") {
			s.t.Fatal("unexpected tool", tool.Name)
		}
		seen[tool.Name] = tool
	}
	if seen["workers_send"] == nil || seen["workers_send"].Meta["ui"] != nil {
		s.t.Fatal("workers_send must be available without a descriptor-level UI")
	}
	open := seen["panel_open"]
	if (open != nil) != enabled {
		s.t.Fatalf("manual entry missing or stale: enabled=%t, UI handshake=%t", enabled, s.ui)
	}
	const uri = "ui://asterhand/codex/panel-v1.html"
	if enabled {
		meta, _ := open.Meta["ui"].(map[string]any)
		if open.Title != "Asterhand" || open.Annotations == nil || !open.Annotations.ReadOnlyHint ||
			meta["resourceUri"] != uri || string(compactResult(meta["visibility"])) != `["app"]` ||
			string(compactResult(open.Meta["openai/ui"])) != `{"entrypoints":[{"type":"thread"}]}` {
			s.t.Fatal("invalid manual entry", open)
		}
	}
	for _, n := range []string{"panel_read", "panel_action"} {
		if (seen[n] != nil) != ui {
			s.t.Fatalf("panel availability mismatch %s", n)
		}
		if ui && !strings.Contains(string(compactResult(seen[n].Meta)), `"visibility":["app"]`) {
			s.t.Fatal(n, "not app-only")
		}
	}
	if !ui {
		if seen["panel_review"] != nil {
			s.t.Fatal("approval tool exposed without an active UI")
		}
		if _, err := s.cs.ReadResource(s.ctx, &mcp.ReadResourceParams{URI: uri}); err == nil {
			s.t.Fatal("panel content available without an active UI")
		}
		return
	}
	res, err := s.cs.ReadResource(s.ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(res.Contents) != 1 {
		s.t.Fatal("panel resource", err)
	}
	c := res.Contents[0]
	if c.Text != panel.DesktopPanelHTML("codex") || !strings.Contains(c.Text, "ui/initialize") || !strings.Contains(string(compactResult(c.Meta)), `"preferredDisplayMode":"fullscreen"`) {
		s.t.Fatal("incorrect panel content or initial display mode")
	}
}

func (s *testPanelSession) awaitPanelRegistration(enabled bool) {
	s.t.Helper()
	await(s.t, "panel registration update", func() bool {
		list, err := s.cs.ListTools(s.ctx, nil)
		if err != nil {
			s.t.Fatal(err)
		}
		var entry, callbacks bool
		for _, tool := range list.Tools {
			switch tool.Name {
			case "panel_read":
				callbacks = true
			case "panel_open":
				entry = true
			}
		}
		return entry == enabled && callbacks == (enabled && s.ui)
	})
	s.checkTools(enabled)
}

func TestCodexPanelFirstDispatch(t *testing.T) {
	a, dir := panelTestNode(t, &panelFakeAGY{})
	first := connectTestPanel(t, a, true)
	second := connectTestPanel(t, a, true)
	cli := connectTestPanel(t, a, false)
	const thread = "thread-A"
	create := func(alias string) string {
		w := first.data(thread, "workers_create", map[string]any{"harness_id": "antigravity", "workspace_root": dir, "alias": alias})
		return w["worker_id"].(string)
	}
	alpha, beta := create("alpha"), create("beta")
	dispatch := func(session *testPanelSession, conversation, worker string, wantOpen bool) map[string]any {
		t.Helper()
		args := map[string]any{"worker_id": worker, "prompt": "Check", "operation_id": operations.NewID(time.Now())}
		out, meta := session.callWithMeta(conversation, "workers_send", args)
		if out.Error != nil {
			t.Fatal(out.Error)
		}
		ui, _ := meta["ui"].(map[string]any)
		if wantOpen && ui["resourceUri"] != "ui://asterhand/codex/panel-v1.html" || !wantOpen && meta["ui"] != nil {
			t.Fatalf("thread=%q worker=%s wantOpen=%v meta=%v", conversation, worker, wantOpen, meta)
		}
		if strings.Contains(string(compactResult(out)), "ui://") {
			t.Fatal("resource address exposed in structured data")
		}
		id := out.Data.(map[string]any)["turn_id"].(string)
		await(t, "completed "+worker, func() bool { v, _ := a.Workers.GetTurn(id, ""); return v.State == workers.TurnCompleted })
		return args
	}
	// Neither a poll nor a rejected dispatch consumes the first offer.
	first.data(thread, "panel_read", map[string]any{"action": "workers"})
	bad, meta := first.callWithMeta(thread, "workers_send", map[string]any{"worker_id": alpha, "prompt": " "})
	if bad.Error == nil || meta["ui"] != nil {
		t.Fatal("invalid send was accepted or presented")
	}
	dispatch(cli, thread, alpha, false)
	dispatch(first, "", alpha, false)
	args := dispatch(first, thread, alpha, true)
	replay, meta := second.callWithMeta(thread, "workers_send", args)
	if replay.Error != nil || replay.Receipt == nil || !replay.Receipt.Accepted || meta["ui"] != nil {
		t.Fatal("replaying an accepted dispatch must only return its receipt", replay.Error, meta)
	}
	dispatch(second, thread, alpha, false)
	dispatch(first, thread, beta, false)
	dispatch(second, "thread-B", alpha, true)
	second.data("manual", "panel_open", map[string]any{})
	dispatch(first, "manual", alpha, false)
	for _, tc := range []struct {
		thread, worker string
		want           int
	}{
		{thread, alpha, 2}, {thread, beta, 1}, {"thread-B", alpha, 1}, {"manual", alpha, 1},
	} {
		data := second.data(tc.thread, "panel_read", map[string]any{"action": "turns", "worker_id": tc.worker})
		if got := len(data["turns"].([]any)); got != tc.want {
			t.Fatalf("%s %s: %d turns, want %d", tc.thread, tc.worker, got, tc.want)
		}
	}
}

func TestCodexPanelStdio(t *testing.T) {
	a, dir := panelTestNode(t, &panelFakeAGY{})
	s := connectTestPanel(t, a, true)
	s.checkTools(true)
	// The new-tab catalog, like the CLI, does not negotiate MCP Apps.
	catalog := connectTestPanel(t, a, false)
	catalog.checkTools(true)
	const thread = "thread-A"
	w := s.data(thread, "workers_create", map[string]any{"harness_id": "antigravity", "workspace_root": dir, "alias": "review"})
	id := s.data(thread, "workers_send", map[string]any{"worker_id": w["worker_id"], "prompt": "Review this"})["turn_id"].(string)
	await(t, "first turn completed", func() bool { v, _ := a.Workers.GetTurn(id, ""); return v.State == workers.TurnCompleted })
	if res := catalog.tool(thread, "panel_open", map[string]any{}); res.Error == nil || res.Error.Code != "forbidden" || res.Data != nil {
		t.Fatal("catalog connection could access the thread", res.Error)
	}
	if code := s.tool("", "panel_open", map[string]any{}).Error; code == nil || code.Code != "thread_required" {
		t.Fatal("manual open without thread", code)
	}
	if other := s.data("thread-B", "panel_open", map[string]any{}); len(other["workers"].([]any)) != 0 {
		t.Fatal("unrelated thread saw a worker")
	}
	open := s.data(thread, "panel_open", map[string]any{})
	if len(open["workers"].([]any)) != 1 {
		s.t.Fatal("wrong thread count")
	}
	detail := map[string]any{"action": "detail", "turn_id": id}
	s.data(thread, "panel_read", detail)
	if code := s.tool("thread-B", "panel_read", detail).Error; code == nil || code.Code != "not_found" {
		t.Fatal("other thread saw detail", code)
	}
	if code := s.tool("", "panel_read", detail).Error; code == nil || code.Code != "thread_required" {
		t.Fatal("empty thread", code)
	}
	send := map[string]any{"action": "send", "turn_id": id, "operation_id": operations.NewID(time.Now()), "text": "Follow up"}
	if s.tool(thread, "panel_read", send).Error == nil {
		t.Fatal("write through panel_read")
	}
	if s.tool("thread-B", "panel_action", send).Error == nil {
		t.Fatal("write from another thread")
	}
	follow := s.data(thread, "panel_action", send)
	if follow["turn_id"] == id || follow["turn_id"] == "" || follow["turn_id"] == nil {
		t.Fatal("follow up did not produce a turn")
	}
	for _, name := range []string{"panel_action", "panel_read"} {
		if name == "panel_read" {
			send = map[string]any{"action": "receipt", "turn_id": id, "operation_id": send["operation_id"]}
		}
		data := s.data(thread, name, send)
		if data["status"] != "completed" || data["turn_id"] != follow["turn_id"] {
			t.Fatal("wrong receipt", data)
		}
	}
	list := s.data(thread, "panel_read", map[string]any{"action": "turns", "worker_id": w["worker_id"]})
	if len(list["turns"].([]any)) != 2 {
		t.Fatal("missing or duplicate follow-up")
	}
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: "codex", DesktopPanelEnabled: new(false)}); err != nil {
		t.Fatal(err)
	}
	// Exercise the original, still connected subject before any client reloading.
	tok, err := a.Harnesses.CallerTokenForTest("codex")
	if err != nil {
		t.Fatal(err)
	}
	response := a.Automation.Registry.Dispatch(t.Context(), tok, automation.Request{
		Version: automation.APIVersion, Node: a.Config.Get().NodeID, Operation: "_desktop_worker_view",
		SourceHint: &automation.SourceHint{SessionID: thread, Origin: automation.SourceHintOriginMCPMeta}, Arguments: compactResult(detail),
	})
	if response.Error == nil || response.Error.Code != "forbidden" {
		t.Fatal("disabled view still accessible")
	}
	s.awaitPanelRegistration(false)
	catalog.awaitPanelRegistration(false)
	catalog.data("cli", "workers_get", map[string]any{"worker_id": w["worker_id"]})
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: "codex", DesktopPanelEnabled: new(true)}); err != nil {
		t.Fatal(err)
	}
	s.awaitPanelRegistration(true)
	s.data(thread, "panel_read", detail)
	catalog.awaitPanelRegistration(true)
	reopened := s.data(thread, "panel_open", map[string]any{})
	rows := reopened["workers"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["latest"].(map[string]any)["turn_id"] != follow["turn_id"] {
		t.Fatal("reopen did not return the existing follow-up")
	}
	history := s.data(thread, "panel_read", map[string]any{"action": "turns", "worker_id": w["worker_id"]})
	if len(history["turns"].([]any)) != 2 {
		t.Fatal("reopening changed the turn count")
	}
}

type interactivePanelAGY struct {
	panelFakeAGY
	done    chan workers.TurnOutcome
	steered chan string
}

func (f *interactivePanelAGY) SteerTurn(_ context.Context, _ workers.ThreadHandle, _ string, text string) error {
	f.steered <- text
	return nil
}

func (f *interactivePanelAGY) InterruptTurn(_ context.Context, _ workers.ThreadHandle, id string) error {
	f.done <- workers.TurnOutcome{State: workers.TurnCancelled, NativeTurnID: id}
	return nil
}

func TestCodexPanelControls(t *testing.T) {
	adapter := &interactivePanelAGY{done: make(chan workers.TurnOutcome, 1), steered: make(chan string, 1)}
	answered := make(chan workers.InteractionDecision, 1)
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, spec workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		go func() {
			d, _ := spec.OnInteraction(t.Context(), workers.InteractionRequest{
				Kind: workers.InteractionInput, Summary: "Which file?",
				Questions: []workers.InteractionQuestion{{ID: "file", Question: "Which file?", Required: true}},
			})
			answered <- d
		}()
		return "agy-controls", adapter.done, nil
	}
	a, dir := panelTestNode(t, adapter)
	s := connectTestPanel(t, a, true)
	const th = "controls"
	w := s.data(th, "workers_create", map[string]any{"harness_id": "antigravity", "workspace_root": dir})
	id := s.data(th, "workers_send", map[string]any{"worker_id": w["worker_id"], "prompt": "Review a file"})["turn_id"].(string)
	await(t, "question", func() bool { return len(a.Workers.ListAllPendingInteractions()) == 1 })
	first := a.Workers.ListAllPendingInteractions()[0]
	detail := s.data(th, "panel_read", map[string]any{"action": "detail", "turn_id": id})
	item := detail["interactions"].([]any)[0].(map[string]any)
	if item["request_id"] != first.RequestID || item["claimed_by_caller"] == true || first.EscalateAt == nil {
		t.Fatal("passive read changed the question")
	}
	now := a.Workers.ListAllPendingInteractions()[0]
	if now.ClaimedByCaller || now.EscalateAt == nil || !now.EscalateAt.Equal(*first.EscalateAt) {
		t.Fatal("panel read changed escalation")
	}
	action := func(name string, args map[string]any) {
		t.Helper()
		args["action"], args["turn_id"], args["operation_id"] = name, id, operations.NewID(time.Now())
		r := s.data(th, "panel_action", args)
		if r["turn_id"] != id || r["status"] != "completed" {
			t.Fatal("incorrect action receipt", name, r)
		}
	}
	action("reply", map[string]any{"request_id": first.RequestID, "answers": map[string][]string{"file": {"example.txt"}}})
	select {
	case got := <-answered:
		if got.Actor != "caller" || got.Decision != workers.DecisionAnswer || strings.Join(got.Answers["file"], "") != "example.txt" {
			t.Fatal("wrong decision", got)
		}
	case <-s.ctx.Done():
		t.Fatal("worker did not receive the reply")
	}
	await(t, "worker resumed", func() bool {
		v, _ := a.Workers.GetTurn(id, "")
		return v.State == workers.TurnRunning && v.NativeTurnID != ""
	})
	action("steer", map[string]any{"text": "Include references"})
	select {
	case text := <-adapter.steered:
		if text != "Include references" {
			t.Fatal("wrong steering text")
		}
	default:
		t.Fatal("steer acknowledged without delivery")
	}
	action("cancel", map[string]any{})
	await(t, "cancelled turn", func() bool { v, _ := a.Workers.GetTurn(id, ""); return v.State == workers.TurnCancelled })
}

func TestCodexPanelAntigravityLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_AGY_PANEL") != "1" {
		t.Skip("requires a logged-in official AGY CLI")
	}
	a, dir := panelTestNode(t, nil)
	marker := rand.Text()
	if err := os.WriteFile(filepath.Join(dir, "example.txt"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	s := connectTestPanel(t, a, true)
	s.checkTools(true)
	const th = "live-panel-session"
	w := s.data(th, "workers_create", map[string]any{"harness_id": "antigravity", "workspace_root": dir, "alias": "review", "access_mode": "read_only"})
	id := s.data(th, "workers_send", map[string]any{"worker_id": w["worker_id"], "prompt": "First briefly describe your plan. Then read example.txt with a file tool and return its exact text. Do not write files or use other tools."})["turn_id"].(string)
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	previews := 0
	for {
		d := s.data(th, "panel_read", map[string]any{"action": "detail", "turn_id": id})
		if d["activity"].(map[string]any)["preview"] != "" {
			previews++
		}
		row := d["turn"].(map[string]any)
		if row["finished_at"] != nil || row["state"] == workers.TurnReconcile {
			if row["state"] != workers.TurnCompleted {
				t.Fatalf("AGY terminal state=%s code=%v", row["state"], row["error_code"])
			}
			break
		}
		select {
		case <-ticker.C:
		case <-s.ctx.Done():
			t.Fatal("AGY did not finish before deadline")
		}
	}
	result := s.data(th, "panel_read", map[string]any{"action": "result", "turn_id": id})
	original := s.data(th, "workers_result", map[string]any{"turn_id": id})
	if !strings.Contains(fmt.Sprint(result["text"]), marker) || original["text"] != result["text"] {
		t.Fatal("missing marker or disagreement with caller")
	}
	logs := s.data(th, "panel_read", map[string]any{"action": "logs", "turn_id": id})
	raw := string(compactResult(logs["entries"]))
	if !strings.Contains(raw, "tool_status") {
		t.Fatal("no tool activity")
	}
	webResult, err := a.Workers.ReadResult(id, "", 0, 4096)
	if err != nil || webResult.Text != result["text"] {
		t.Fatal("inconsistent worker result", err)
	}
	t.Logf("Read-only AGY result matches panel, caller and Worker service. preview samples=%d, tool status present, commentary=%t", previews, strings.Contains(raw, "commentary"))
}

type panelFakeCodex struct{ stubWorkerAdapter }

func (*panelFakeCodex) HarnessID() string { return harnesses.HarnessCodex }

func TestAntigravityPanelStdio(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	a.Harnesses.AntigravityConfigPath = filepath.Join(a.Config.Home, "agy-test.json")
	a.Harnesses.ClaudeConfigPath = filepath.Join(a.Config.Home, "claude-test.json")
	a.Harnesses.DisableVersionProbe = true
	a.Harnesses.CmdRunner = func(context.Context, string, ...string) (string, string, error) {
		return "", "No MCP server named 'asterhand' found.", os.ErrNotExist
	}
	adapter := &panelFakeCodex{}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		ch := make(chan workers.TurnOutcome, 1)
		go func() {
			it1 := workers.NativeItem{ItemID: "msg-empty", Type: "agentMessage", Phase: "", Text: "Codex review done"}
			onEvent(workers.AdapterEvent{Kind: "commentary", ItemID: it1.ItemID, Phase: "", Summary: it1.Text, Item: &it1})
			ch <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "codex-turn-1", Items: []workers.NativeItem{it1}}
		}()
		return "codex-turn-1", ch, nil
	}
	if err := a.Workers.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc, err := workers.NewServiceWithHooks(a.Config.Home, a.Harnesses, a.workerServiceHooks(), adapter)
	if err != nil {
		t.Fatal(err)
	}
	a.Workers = svc

	codexExe := filepath.Join(a.Config.Home, "codex.exe")
	if err := os.WriteFile(codexExe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessCodex, ManualPath: &codexExe, CollabWorkerEnabled: new(true)},
		{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPanelStdioChild$")
	cmd.Env = append(os.Environ(), "ASTERHAND_PANEL_CHILD=1", "ASTERHAND_PANEL_HOME="+a.Config.Home, "ASTERHAND_PANEL_CALLER=antigravity")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stderr = os.Stderr
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "antigravity-test", Version: "1.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{
			Extensions: map[string]any{"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{"text/html;profile=mcp-app"}}},
		},
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "cancel"}, nil
		},
	})
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	callAG := func(convID, name string, args any) (*mcp.CallToolResult, automation.Response) {
		t.Helper()
		meta := mcp.Meta{}
		if convID != "" {
			meta["antigravity.google/conversation_id"] = convID
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("tool %s: %v", name, err)
		}
		var env automation.Response
		if err := json.Unmarshal(compactResult(res.StructuredContent), &env); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		return res, env
	}

	// Verify panel tools mounted (and panel_review absent).
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	if !names["panel_open"] || !names["panel_read"] || !names["panel_action"] || names["panel_review"] {
		t.Fatalf("unexpected Antigravity stdio toolset: %+v", names)
	}

	// Create Codex worker and dispatch from conversation A.
	_, createEnv := callAG("conv-A", "workers_create", map[string]any{"harness_id": "codex", "workspace_root": dir, "alias": "reviewer"})
	if createEnv.Error != nil {
		t.Fatalf("workers_create: %+v", createEnv.Error)
	}
	workerID := createEnv.Data.(map[string]any)["worker_id"].(string)

	sendRes, sendEnv := callAG("conv-A", "workers_send", map[string]any{"worker_id": workerID, "prompt": "Audit module"})
	if sendEnv.Error != nil {
		t.Fatalf("workers_send: %+v", sendEnv.Error)
	}
	turnID := sendEnv.Data.(map[string]any)["turn_id"].(string)
	if !strings.Contains(sendRes.Content[0].(*mcp.TextContent).Text, "Call panel_open({}) once now") {
		t.Fatalf("expected one-time panel_open next_step hint on first dispatch, got %s", sendRes.Content[0].(*mcp.TextContent).Text)
	}

	// Call panel_open({}) -> compact payload with host.review_available=false.
	_, openEnv := callAG("conv-A", "panel_open", map[string]any{})
	if openEnv.Error != nil {
		t.Fatalf("panel_open: %+v", openEnv.Error)
	}
	openData := openEnv.Data.(map[string]any)
	if openData["opened"] != true || openData["workers"] != nil {
		t.Fatalf("expected compact panel_open response, got %+v", openData)
	}
	host := openData["host"].(map[string]any)
	if host["id"] != "antigravity" || host["review_available"] != false {
		t.Fatalf("unexpected host info: %+v", host)
	}

	// Wait for completion and verify panel_read(detail) includes answer_item_ids for conv-A, while conv-B is isolated.
	await(t, "codex turn completed", func() bool {
		trn, err := a.Workers.GetTurn(turnID, "")
		return err == nil && trn.State == workers.TurnCompleted
	})
	_, detailEnv := callAG("conv-A", "panel_read", map[string]any{"action": "detail", "turn_id": turnID})
	if detailEnv.Error != nil {
		t.Fatalf("panel_read detail: %+v", detailEnv.Error)
	}
	turnObj := detailEnv.Data.(map[string]any)["turn"].(map[string]any)
	ansIDs, _ := turnObj["answer_item_ids"].([]any)
	if len(ansIDs) != 1 || ansIDs[0] != "msg-empty" {
		t.Fatalf("expected answer_item_ids=[msg-empty] on panel detail, got %+v", turnObj)
	}

	// Conversation B sees zero workers for the same reused worker.
	_, otherWorkers := callAG("conv-B", "panel_read", map[string]any{"action": "workers"})
	if otherWorkers.Error != nil {
		t.Fatalf("conv-B panel_read workers: %+v", otherWorkers.Error)
	}
	if list, _ := otherWorkers.Data.(map[string]any)["workers"].([]any); len(list) != 0 {
		t.Fatalf("conv-B leaked conv-A worker: %+v", list)
	}

	// Disabling panel immediately blocks subsequent panel_read calls.
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessAntigravity, DesktopPanelEnabled: new(false),
	}); err != nil {
		t.Fatal(err)
	}
	resAfterOff, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta: mcp.Meta{"antigravity.google/conversation_id": "conv-A"},
		Name: "panel_read", Arguments: map[string]any{"action": "workers"},
	})
	if err == nil && !resAfterOff.IsError {
		t.Fatalf("expected disabled panel to fail panel_read, got %+v", resAfterOff)
	}
}

type panelFakeClaude struct {
	stubWorkerAdapter
	steerFn func(context.Context, workers.ThreadHandle, string, string) error
}

func (*panelFakeClaude) HarnessID() string { return harnesses.HarnessClaudeCode }

func (c *panelFakeClaude) SteerTurn(ctx context.Context, handle workers.ThreadHandle, nativeTurnID, text string) error {
	if c.steerFn != nil {
		return c.steerFn(ctx, handle, nativeTurnID, text)
	}
	return nil
}

func connectCallerPanelStdio(t *testing.T, home, caller string) (context.Context, *mcp.ClientSession) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPanelStdioChild$")
	cmd.Env = append(os.Environ(), "ASTERHAND_PANEL_CHILD=1", "ASTERHAND_PANEL_HOME="+home, "ASTERHAND_PANEL_CALLER="+caller)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: caller + "-panel-test", Version: "1.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Extensions: map[string]any{"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{"text/html;profile=mcp-app"}}}},
	})
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return ctx, cs
}

func TestPanelClaudeCodeDualHostSteerReceiptAndCallerIsolation(t *testing.T) {
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unlock()
	adapter := &panelFakeClaude{}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		ch := make(chan workers.TurnOutcome, 1)
		go func() {
			started <- struct{}{}
			<-release
			it := workers.NativeItem{ItemID: "msg_cl:text:0", Type: "agentMessage", Phase: "final_answer", Text: "Claude panel answer"}
			onEvent(workers.AdapterEvent{Kind: "item", ItemID: it.ItemID, Phase: "final_answer", Summary: it.Text, Item: &it})
			ch <- workers.TurnOutcome{State: workers.TurnCompleted, NativeTurnID: "cl-turn-1", Items: []workers.NativeItem{it}}
		}()
		return "cl-turn-1", ch, nil
	}
	a, dir := panelTestNode(t, adapter)
	claudeExe := filepath.Join(a.Config.Home, "claude.exe")
	if err := os.WriteFile(claudeExe, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []harnesses.UpdatePolicyInput{
		{HarnessID: harnesses.HarnessClaudeCode, ManualPath: &claudeExe, CollabWorkerEnabled: new(true), CollabCallerEnabled: new(true)},
		{HarnessID: harnesses.HarnessAntigravity, CollabCallerEnabled: new(true), DesktopPanelEnabled: new(true)},
	} {
		if _, err := a.Harnesses.UpdatePolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	waitTurnDone := func(label, tid string) {
		await(t, label, func() bool {
			trn, err := a.Workers.GetTurn(tid, "")
			if err != nil || trn.State != workers.TurnCompleted {
				return false
			}
			return !slices.ContainsFunc(a.Workers.ActiveTurnsSnapshot(), func(at workers.Turn) bool { return at.ID == tid })
		})
	}

	// 1. Codex Desktop -> Claude Code: first-open, no reopen, steer & receipt carry delivery_mode=tool_boundary.
	codexSess := connectTestPanel(t, a, true)
	workerID := codexSess.data("th-cx-cl", "workers_create", map[string]any{"harness_id": "claude-code", "workspace_root": dir, "alias": "cl"})["worker_id"].(string)
	firstEnv, firstMeta := codexSess.callWithMeta("th-cx-cl", "workers_send", map[string]any{"worker_id": workerID, "prompt": "check"})
	if firstEnv.Error != nil || !strings.Contains(string(compactResult(firstMeta)), "ui://asterhand/codex/panel-v1.html") {
		t.Fatalf("expected Codex -> Claude first dispatch resourceUri: err=%+v meta=%+v", firstEnv.Error, firstMeta)
	}
	turnID := firstEnv.Data.(map[string]any)["turn_id"].(string)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for claude adapter turn start")
	}
	await(t, "codex->claude steerable", func() bool {
		trn, err := a.Workers.GetTurn(turnID, "")
		return err == nil && trn.State == workers.TurnRunning && trn.NativeTurnID != ""
	})
	opID := operations.NewID(time.Now())
	if steerData := codexSess.data("th-cx-cl", "panel_action", map[string]any{"action": "steer", "turn_id": turnID, "operation_id": opID, "text": "focus"}); steerData["status"] != "completed" || steerData["delivery_mode"] != "tool_boundary" {
		t.Fatalf("expected panel_action steer delivery_mode=tool_boundary, got %+v", steerData)
	}
	if receiptData := codexSess.data("th-cx-cl", "panel_read", map[string]any{"action": "receipt", "turn_id": turnID, "operation_id": opID}); receiptData["delivery_mode"] != "tool_boundary" {
		t.Fatalf("expected panel_read receipt delivery_mode=tool_boundary, got %+v", receiptData)
	}
	unlock()
	waitTurnDone("codex->claude done", turnID)
	detail := codexSess.data("th-cx-cl", "panel_read", map[string]any{"action": "detail", "turn_id": turnID})
	if ansIDs, _ := detail["turn"].(map[string]any)["answer_item_ids"].([]any); len(ansIDs) != 1 || ansIDs[0] != "msg_cl:text:0" {
		t.Fatalf("expected Claude answer_item_ids on Codex detail: %+v", detail["turn"])
	}
	secondEnv, secondMeta := codexSess.callWithMeta("th-cx-cl", "workers_send", map[string]any{"worker_id": workerID, "prompt": "second"})
	if secondEnv.Error != nil || strings.Contains(string(compactResult(secondMeta)), "panel-v1.html") {
		t.Fatalf("second dispatch must not reopen panel: err=%+v meta=%+v", secondEnv.Error, secondMeta)
	}
	waitTurnDone("codex->claude second done", secondEnv.Data.(map[string]any)["turn_id"].(string))

	// 2. Antigravity App -> Claude Code: first dispatch emits one-time panel_open hint and detail sees answer_item_ids.
	agCtx, agCS := connectCallerPanelStdio(t, a.Config.Home, "antigravity")
	agSend, err := agCS.CallTool(agCtx, &mcp.CallToolParams{
		Meta: mcp.Meta{"antigravity.google/conversation_id": "conv-ag-cl"},
		Name: "workers_send", Arguments: map[string]any{"worker_id": workerID, "prompt": "ag-check"},
	})
	if err != nil || !strings.Contains(agSend.Content[0].(*mcp.TextContent).Text, "Call panel_open({}) once now") {
		t.Fatalf("expected Antigravity -> Claude first dispatch panel_open hint: err=%v res=%+v", err, agSend)
	}
	var agSendEnv automation.Response
	if err := json.Unmarshal(compactResult(agSend.StructuredContent), &agSendEnv); err != nil || agSendEnv.Error != nil {
		t.Fatalf("decode ag workers_send: err=%v env=%+v", err, agSendEnv)
	}
	agTurnID := agSendEnv.Data.(map[string]any)["turn_id"].(string)
	waitTurnDone("ag->claude done", agTurnID)
	agDetailRes, err := agCS.CallTool(agCtx, &mcp.CallToolParams{
		Meta: mcp.Meta{"antigravity.google/conversation_id": "conv-ag-cl"},
		Name: "panel_read", Arguments: map[string]any{"action": "detail", "turn_id": agTurnID},
	})
	if err != nil || !strings.Contains(string(compactResult(agDetailRes.StructuredContent)), `"msg_cl:text:0"`) {
		t.Fatalf("expected Antigravity -> Claude detail answer_item_ids: err=%v res=%+v", err, agDetailRes)
	}
}

func TestPanelClaudeCallerZeroExposure(t *testing.T) {
	a, _ := panelTestNode(t, &panelFakeClaude{})
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessClaudeCode, CollabCallerEnabled: new(true),
	}); err != nil {
		t.Fatal(err)
	}
	clCtx, clCS := connectCallerPanelStdio(t, a.Config.Home, "claude-code")
	listed, err := clCS.ListTools(clCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if strings.HasPrefix(tool.Name, "panel_") {
			t.Fatalf("Claude caller must not expose panel tool %s", tool.Name)
		}
	}
}
