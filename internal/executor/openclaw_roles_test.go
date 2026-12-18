package executor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestOpenClawMultiRoleConfigGeneration(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := manager.Get()
	c.LLM.Provider = "deepseek"
	c.LLM.Model = "deepseek/deepseek-v4-pro"
	c.Roles = []config.RoleConfig{
		{
			ID:           config.DefaultRoleID,
			Name:         "助手",
			NameDefault:  true,
			Revision:     "rev-def",
			Tools:        config.RoleToolPolicy{Enabled: true, Revision: "pol-def", ExecutionMode: config.ExecutionModeStandard},
		},
		{
			ID:            "r_0123456789abcdef",
			Name:          "英语老师",
			ModelOverride: "deepseek/deepseek-flash",
			Revision:      "rev-en",
			Tools:         config.RoleToolPolicy{Enabled: false, Revision: "pol-en", ExecutionMode: config.ExecutionModeStandard},
		},
		{
			ID:       "r_fedcba9876543210",
			Name:     "已归档角色",
			Archived: true,
			Revision: "rev-arch",
			// Stored Enabled=true must be forced off effectively while archived.
			Tools: config.RoleToolPolicy{Enabled: true, Revision: "pol-arch", ExecutionMode: config.ExecutionModeTurbo},
		},
	}
	if err := manager.Save(c); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	plan, promptEnabled := prepareConversationPrompt(c, root)
	if !promptEnabled {
		t.Fatal("prepareConversationPrompt failed")
	}
	// R4-P2-6: Mixed Gateway prompt plan MUST carry distinct per-role facts & guidance.
	defPlan, okDef := plan.Roles[config.DefaultRoleID]
	enPlan, okEn := plan.Roles["r_0123456789abcdef"]
	if !okDef || !okEn {
		t.Fatalf("expected per-role plans in prompt-policy.json, got %+v", plan.Roles)
	}
	if !strings.Contains(defPlan.Text, `"model":"deepseek/deepseek-v4-pro"`) || !strings.Contains(defPlan.Text, `"tools_enabled":true`) || !strings.Contains(defPlan.Text, "MEDIA:./relative-name.png") {
		t.Fatalf("default role prompt missing model/tools/media guidance: %s", defPlan.Text)
	}
	if !strings.Contains(enPlan.Text, `"model":"deepseek/deepseek-flash"`) || !strings.Contains(enPlan.Text, `"tools_enabled":false`) || strings.Contains(enPlan.Text, "MEDIA:./relative-name.png") {
		t.Fatalf("disabled role prompt leaked wrong model/tools/media guidance: %s", enPlan.Text)
	}
	if defPlan.Application.Revision == enPlan.Application.Revision {
		t.Fatalf("distinct role prompt plans must have distinct revisions: %q", defPlan.Application.Revision)
	}
	rt := NewConversationRuntime(manager)
	defer rt.Close()
	descDef, err := rt.DescribeRole(config.DefaultRoleID)
	if err != nil {
		t.Fatal(err)
	}
	descEn, err := rt.DescribeRole("r_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if descDef.Prompt.Revision != defPlan.Application.Revision || descEn.Prompt.Revision != enPlan.Application.Revision {
		t.Fatalf("DescribeRole revisions must match per-role plan revisions: def=%q/%q en=%q/%q",
			descDef.Prompt.Revision, defPlan.Application.Revision, descEn.Prompt.Revision, enPlan.Application.Revision)
	}
	access := &workspace.Transport{URL: "http://127.0.0.1:4321", Token: "tok"}
	data, err := conversationConfig(c, openClawOptions{}, providerBridge{PluginID: "deepseek"}, root, 18999, promptEnabled, access)
	if err != nil {
		t.Fatalf("conversationConfig failed: %v", err)
	}

	var parsed struct {
		Agents struct {
			Ownership string `json:"ownership"`
			Defaults  struct {
				Model       string         `json:"model"`
				SystemAgent map[string]any `json:"systemAgent"`
				Models      map[string]any `json:"models"`
			} `json:"defaults"`
			Entries map[string]struct {
				Workspace string `json:"workspace"`
				Model     string `json:"model"`
				Sandbox   struct {
					Mode    string `json:"mode"`
					Backend string `json:"backend"`
					Docker  struct {
						Workdir string `json:"workdir"`
					} `json:"docker"`
				} `json:"sandbox"`
				Tools struct {
					Allow   []string `json:"allow"`
					Deny    []string `json:"deny"`
					Sandbox struct {
						Tools struct {
							Allow []string `json:"allow"`
						} `json:"tools"`
					} `json:"sandbox"`
				} `json:"tools"`
			} `json:"entries"`
		} `json:"agents"`
		Tools struct {
			Allow        []string       `json:"allow"`
			AgentToAgent map[string]any `json:"agentToAgent"`
			Sessions     map[string]any `json:"sessions"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Agents.Ownership != "explicit" || parsed.Agents.Defaults.SystemAgent["agentId"] != "main" {
		t.Fatalf("unexpected agents header: %+v", parsed.Agents)
	}
	if len(parsed.Tools.Allow) != 0 {
		t.Fatalf("top-level tools.allow must be empty in mixed Gateway, got %v", parsed.Tools.Allow)
	}
	if parsed.Tools.AgentToAgent["enabled"] != false || parsed.Tools.Sessions["visibility"] != "self" {
		t.Fatalf("expected agentToAgent=false & sessions.visibility=self, got %+v", parsed.Tools)
	}
	// Union of node default model and role override model registered in defaults.models.
	if _, ok := parsed.Agents.Defaults.Models["deepseek/deepseek-v4-pro"]; !ok {
		t.Fatal("missing node default model in defaults.models")
	}
	if _, ok := parsed.Agents.Defaults.Models["deepseek/deepseek-flash"]; !ok {
		t.Fatal("missing role override model in defaults.models")
	}

	// Verify main (tools enabled)
	mainAgent := parsed.Agents.Entries["main"]
	if mainAgent.Workspace != filepath.Join(root, "workspace") || mainAgent.Sandbox.Mode != "all" || mainAgent.Sandbox.Backend != "asterhand-files" {
		t.Fatalf("unexpected main entry: %+v", mainAgent)
	}
	if !reflect.DeepEqual(mainAgent.Tools.Allow, nativeWorkspaceTools()) || !reflect.DeepEqual(mainAgent.Tools.Sandbox.Tools.Allow, nativeWorkspaceTools()) {
		t.Fatalf("main tools allow mismatch: %+v", mainAgent.Tools)
	}

	// Verify disabled role (model override + sandbox off + deny *)
	enAgent := parsed.Agents.Entries["role_r_0123456789abcdef"]
	if enAgent.Model != "deepseek/deepseek-flash" || enAgent.Workspace != filepath.Join(root, "roles", "r_0123456789abcdef", "workspace") {
		t.Fatalf("unexpected disabled role entry: %+v", enAgent)
	}
	if enAgent.Sandbox.Mode != "off" || !reflect.DeepEqual(enAgent.Tools.Deny, []string{"*"}) || len(enAgent.Tools.Allow) != 0 {
		t.Fatalf("disabled role must have sandbox=off and deny=*, got %+v", enAgent)
	}

	// Verify archived role stays in agents.entries for read-only history (M0-8) but tools forced off!
	archAgent := parsed.Agents.Entries["role_r_fedcba9876543210"]
	if archAgent.Sandbox.Mode != "off" || !reflect.DeepEqual(archAgent.Tools.Deny, []string{"*"}) || len(archAgent.Tools.Allow) != 0 {
		t.Fatalf("archived role must stay in entries with sandbox=off and deny=*, got %+v", archAgent)
	}
}

func TestL1ConfiguringBarrierBlocksAllAcquirePathsAndRejectsStaleStartup(t *testing.T) {
	r, binding := startupFixture(t)
	var starts, closes atomic.Int32
	r.start = func(ctx context.Context, _ config.Config, _ openClawOptions, _ providerBridge, _, _ string) (*chatProcess, error) {
		starts.Add(1)
		return startupProcess(func() { closes.Add(1) }), nil
	}

	// Start initial process cleanly.
	if _, err := r.ensure(context.Background(), binding); err != nil || starts.Load() != 1 {
		t.Fatalf("initial startup failed: %v starts=%d", err, starts.Load())
	}

	// Enter L1 configuring barrier: old process must be closed OUTSIDE locks,
	// and all acquire paths (ensure, PrepareRead, Connection) must be blocked!
	release, err := r.BeginStaticConfig(context.Background())
	if err != nil {
		t.Fatalf("BeginStaticConfig failed: %v", err)
	}
	if closes.Load() != 1 {
		t.Fatalf("expected old process closed on BeginStaticConfig, closes=%d", closes.Load())
	}
	if _, err := r.ensure(context.Background(), binding); conversation.PublicError(err).Code != "busy" {
		t.Fatalf("expected busy from ensure during configuring, got %v", err)
	}
	if ready, err := r.PrepareRead(context.Background(), binding); ready || conversation.PublicError(err).Code != "busy" {
		t.Fatalf("expected busy from PrepareRead during configuring, got ready=%v err=%v", ready, err)
	}
	if state := r.Connection(context.Background(), true); state != "unavailable" {
		t.Fatalf("expected unavailable from Connection during configuring, got %q", state)
	}
	if _, err := r.BeginStaticConfig(context.Background()); conversation.PublicError(err).Code != "busy" {
		t.Fatalf("nested BeginStaticConfig must fail busy, got %v", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("no new startup may occur while configuring, starts=%d", starts.Load())
	}
	release()

	// After release, cold start succeeds with incremented epoch.
	if _, err := r.ensure(context.Background(), binding); err != nil || starts.Load() != 2 {
		t.Fatalf("startup after release failed: %v starts=%d", err, starts.Load())
	}
}

func TestL1RunStartupRejectsStaleEpochPublication(t *testing.T) {
	r, binding := startupFixture(t)
	entered, releaseStart := make(chan struct{}), make(chan struct{})
	var closes atomic.Int32
	r.start = func(ctx context.Context, _ config.Config, _ openClawOptions, _ providerBridge, _, _ string) (*chatProcess, error) {
		close(entered)
		<-releaseStart
		return startupProcess(func() { closes.Add(1) }), nil
	}

	_, attempt, err := r.beginStartup(context.Background(), binding)
	if err != nil || attempt == nil {
		t.Fatalf("beginStartup failed: %v", err)
	}
	<-entered
	// While startup is running, BeginStaticConfig must report busy (per plan §2.3).
	if _, err := r.BeginStaticConfig(context.Background()); conversation.PublicError(err).Code != "busy" {
		t.Fatalf("expected busy while startup in flight, got %v", err)
	}
	// Simulate an epoch bump before startup publishes -> startup must close stale process and not publish it!
	r.gate <- struct{}{}
	r.gatewayEpoch++
	<-r.gate
	close(releaseStart)
	<-attempt.done
	if conversation.PublicError(attempt.err).Code != "busy" {
		t.Fatalf("expected stale epoch startup rejected with busy, got %v", attempt.err)
	}
	if closes.Load() != 1 {
		t.Fatalf("stale started process must be closed, closes=%d", closes.Load())
	}
}

func TestDescribeRoleUsesEffectiveModelAndArchivedState(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := manager.Get()
	c.LLM.Provider = "deepseek"
	c.LLM.Model = "deepseek/deepseek-v4-pro"
	c.Roles = append(c.Roles,
		config.RoleConfig{ID: "r_1111111111111111", Name: "数学", ModelOverride: "deepseek/deepseek-flash", Revision: "v1"},
		config.RoleConfig{ID: "r_2222222222222222", Name: "归档", Archived: true, Revision: "v1"},
	)
	if err := manager.Save(c); err != nil {
		t.Fatal(err)
	}
	r := NewConversationRuntime(manager)
	defer r.Close()

	dDef, err := r.DescribeRole(config.DefaultRoleID)
	if err != nil || dDef.Model != "deepseek/deepseek-v4-pro" || dDef.Capabilities.ImageInput {
		t.Fatalf("unexpected default descriptor: %+v %v", dDef, err)
	}
	dMath, err := r.DescribeRole("r_1111111111111111")
	if err != nil || dMath.Model != "deepseek/deepseek-flash" || !dMath.Capabilities.ImageInput {
		t.Fatalf("unexpected math descriptor: %+v %v", dMath, err)
	}
	dArch, err := r.DescribeRole("r_2222222222222222")
	if err != nil || dArch.CanSend || dArch.SendErrorKey != "err.conv.role_archived" {
		t.Fatalf("expected archived descriptor CanSend=false, got %+v %v", dArch, err)
	}
	if _, err := r.DescribeRole("r_9999999999999999"); conversation.PublicError(err).Code != "wrong_target" {
		t.Fatalf("expected wrong_target for unknown role, got %v", err)
	}
}
