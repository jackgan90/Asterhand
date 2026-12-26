package executor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/prompt"
	"github.com/jackgan90/Asterhand/internal/workspace"
	"github.com/jackgan90/Asterhand/packaging"
)

// ConversationRuntime is independent of task Execute. It owns a private Gateway
// and never adopts an existing listener or the user's personal OpenClaw home.
type ConversationRuntime struct {
	CheckTurn            func(string, string) (bool, bool)
	OpenAttachment       workspace.AttachmentSource
	config               *config.Manager
	gate                 chan struct{}
	process              *chatProcess
	fingerprint          string
	startup              *chatStartup
	failedStartup        string
	failedRecovery       bool
	configuring          bool
	gatewayEpoch         uint64
	multiRoleBridgeReady bool
	start                chatStarter
	ctx                  context.Context
	cancel               context.CancelFunc
	workspaceMu          sync.Mutex
	trustApplyMu         sync.Mutex
	workspaces           map[string]*workspace.Service
	platformBridge       workspace.PlatformBridge
	platformShutdown     bool
	onApproval           func()
	titleClient          *http.Client
	titleEndpoint        string
}

// SetApprovalHandler registers a best-effort UI attention callback fired when an
// escalated tool call enters the pending approval state.
func (r *ConversationRuntime) SetApprovalHandler(handler func()) {
	r.workspaceMu.Lock()
	r.onApproval = handler
	r.workspaceMu.Unlock()
}

func (r *ConversationRuntime) fireApprovalAttention() {
	r.workspaceMu.Lock()
	fn := r.onApproval
	r.workspaceMu.Unlock()
	if fn != nil {
		fn()
	}
}

func NewConversationRuntime(manager *config.Manager) *ConversationRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	r := &ConversationRuntime{
		config:               manager,
		gate:                 make(chan struct{}, 1),
		workspaces:           map[string]*workspace.Service{},
		multiRoleBridgeReady: true,
		ctx:                  ctx,
		cancel:               cancel,
	}
	r.start = r.startWithWorkspace
	return r
}

func (r *ConversationRuntime) Describe() (conversation.Descriptor, error) {
	return r.DescribeRole(config.DefaultRoleID)
}

func (r *ConversationRuntime) DescribeRole(roleID string) (conversation.Descriptor, error) {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	c := r.config.Get()
	if c.AgentRuntime != "openclaw" {
		return conversation.Descriptor{}, conversation.FailKey("unsupported", "err.conv.runtime.unsupported")
	}
	_, err := clawOptions(c)
	if err != nil {
		return conversation.Descriptor{}, err
	}
	if _, err = openClawProvider(c); err != nil {
		return conversation.Descriptor{}, err
	}
	role, ok := c.Role(roleID)
	if !ok {
		return conversation.Descriptor{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	effectiveModel := c.EffectiveModel(role.ID)
	status := ConfiguredCapabilities(r.config, c).Chat
	canSend := status.Available
	sendErr, sendErrKey, sendErrArgs := status.Detail, status.MessageKey, status.MessageArgs
	if role.Archived {
		canSend = false
		sendErr, sendErrKey, sendErrArgs = "", "err.conv.role_archived", nil
	}
	return conversation.Descriptor{
		ID:            "openclaw",
		Binding:       chatBindingID(),
		Provider:      c.LLM.Provider,
		Model:         effectiveModel,
		Prompt:        conversationRolePrompt(c, role.ID).Application,
		CanSend:       canSend,
		SendError:     sendErr,
		SendErrorKey:  sendErrKey,
		SendErrorArgs: sendErrArgs,
		Capabilities: conversation.Capabilities{
			History:         true,
			Streaming:       true,
			Cancellation:    true,
			DurableReceipts: true,
			ImageInput:      llm.SupportsImages(effectiveModel),
			ImageOutput:     true,
		},
	}, nil
}

func chatBindingID() string {
	// The node data directory owns the logical runtime generation. Installer
	// version paths and provider/model/key changes must not orphan its history.
	return model.Digest([]byte("openclaw-chat-v1"))[:32]
}

func checkConversationBundle(ctx context.Context, options openClawOptions, provider providerBridge, name string) error {
	if options.NodePath == "" || options.EntryPath == "" || options.ProviderPaths[name] == "" {
		return conversation.FailKey("unavailable", "err.conv.runtime.env_missing")
	}
	catalog := packaging.Dependencies()
	component, err := catalog.Component("openclaw")
	if err != nil {
		return err
	}
	for path, version := range map[string]string{
		filepath.Join(filepath.Dir(options.EntryPath), "package.json"): component.Version,
		filepath.Join(options.ProviderPaths[name], "package.json"):     provider.Version,
	} {
		data, readErr := os.ReadFile(path)
		var pkg struct {
			Version string `json:"version"`
		}
		if readErr != nil || json.Unmarshal(data, &pkg) != nil || pkg.Version != version {
			return conversation.FailKey("incompatible_runtime", "err.conv.runtime.version_mismatch")
		}
	}
	cmd := exec.CommandContext(ctx, options.NodePath, "--version")
	hideDiagnostic(cmd)
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != "v"+catalog.Node.Version {
		return conversation.FailKey("incompatible_runtime", "err.conv.runtime.node_mismatch")
	}
	return nil
}

func startChatProcess(ctx context.Context, c config.Config, options openClawOptions, provider providerBridge, key, root string, diagnostic *chatDiagnostics) (*chatProcess, error) {
	for _, directory := range []string{"state", "workspace", "userprofile", "appdata", "localappdata", "temp"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0700); err != nil {
			return nil, err
		}
	}
	for _, role := range effectiveRoles(c) {
		if err := os.MkdirAll(RoleWorkspaceDir(root, role.ID), 0700); err != nil {
			return nil, err
		}
	}
	if err := installChatAssets(chatBridgeFiles, "chatbridge", filepath.Join(root, "bridge")); err != nil {
		return nil, err
	}
	epoch, _ := ctx.Value(gatewayEpochKey{}).(uint64)
	if epoch == 0 {
		epoch = 1
	}
	roleMapPath, err := writeRoleMap(root, epoch, c)
	if err != nil {
		return nil, err
	}
	if _, err := writeRolePrompts(root, c); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	token := rand.Text()
	plan, promptEnabled := prepareConversationPrompt(c, root)
	rolePrompts := make(map[string]prompt.Application, len(plan.Roles))
	if !promptEnabled {
		plan.Application = plan.Application.Fallback("unconfirmed")
		for rid, rp := range plan.Roles {
			rolePrompts[rid] = rp.Application.Fallback("unconfirmed")
		}
	} else {
		for rid, rp := range plan.Roles {
			rolePrompts[rid] = rp.Application
		}
	}
	access, _ := ctx.Value(workspaceTransportKey{}).(*workspace.Transport)
	wsToken := ""
	if c.AnyRoleToolsEnabled() {
		if access == nil {
			return nil, workspaceError(workspaceUnavailable())
		}
		if err := prepareWorkspacePlugin(root); err != nil {
			return nil, err
		}
		if err := configureWorkspacePDF(root, options, access); err != nil {
			return nil, err
		}
		wsToken = access.Token
	}
	data, err := conversationConfig(c, options, provider, root, port, promptEnabled, access)
	if err != nil {
		return nil, err
	}
	if err := config.AtomicFile(filepath.Join(root, "openclaw.json"), data, 0600); err != nil {
		return nil, err
	}
	cmd := exec.Command(options.NodePath, filepath.Join(root, "bridge", "main.mjs"))
	cmd.Dir, cmd.Env = root, append(conversationEnvironment(root, options.NodePath, provider.KeyEnv, key, token, wsToken), "ASTERHAND_ROLE_MAP_PATH="+roleMapPath)
	process, err := launchChatProcess(cmd, diagnostic)
	if err != nil {
		diagnostic.finish("launch_failed")
		return nil, err
	}
	process.mediaPort, process.mediaToken = port, token
	process.transport, process.epoch = access, epoch
	bootstrap := chatCommand{Action: "bootstrap", Entry: options.EntryPath, Port: port, Token: token,
		Prompt: &plan.Application, RolePrompts: rolePrompts, PromptInstance: plan.Instance}
	if deadline, ok := ctx.Deadline(); ok {
		bootstrap.StartupTimeoutMS = max(1, min(conversationStartupBudget.Milliseconds(), time.Until(deadline).Milliseconds()-1000))
	}
	var admission struct {
		Ready    int  `json:"ready"`
		Conflict bool `json:"conflict"`
	}
	if err := process.call(ctx, bootstrap, &admission); err != nil {
		outcome := "bootstrap_failed"
		if errors.Is(err, context.DeadlineExceeded) {
			outcome = "startup_timeout"
		}
		if errors.Is(err, context.Canceled) {
			outcome = "startup_cancelled"
		}
		diagnostic.finish(outcome)
		if cleanupErr := process.close(); cleanupErr != nil {
			return process, cleanupErr
		}
		return nil, conversation.FailKey("unavailable", "err.conv.runtime.startup_failed")
	}
	retried, _ := ctx.Value(admissionRetryKey{}).(bool)
	if admission.Conflict && !retried || admission.Ready == 0 {
		failure := conversation.FailKey("unavailable", "err.conv.runtime.recovery_failed")
		if admission.Conflict && !retried {
			diagnostic.finish("admission_conflict")
			failure = errAdmissionConflict
		} else {
			diagnostic.finish("admission_failed")
		}
		if err := process.close(); err != nil {
			return process, err
		}
		return nil, failure
	}
	if admission.Conflict {
		diagnostic.record("admission_conflict")
	}
	process.partial = admission.Ready < len(effectiveRoles(c))
	diagnostic.finish("ready")
	return process, nil
}

func (r *ConversationRuntime) Close() error {
	r.cancel()
	r.gate <- struct{}{}
	startup := r.startup
	<-r.gate
	if startup != nil {
		<-startup.done
	}
	r.gate <- struct{}{}
	defer func() { <-r.gate }()
	var processErr error
	if r.process != nil {
		processErr = r.process.close()
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	drainErr := r.DrainPlatform(drainCtx)
	if processErr != nil || drainErr != nil {
		return errors.Join(processErr, drainErr)
	}
	var stopErr error
	for _, files := range r.allOpenWorkspaces() {
		stopErr = errors.Join(stopErr, files.RuntimeStopped())
	}
	return stopErr
}

func (r *ConversationRuntime) invoke(ctx context.Context, binding conversation.Binding, command chatCommand, result any) error {
	process, err := r.ensureFor(ctx, binding, startForRecovery)
	if err != nil {
		return err
	}
	command.Binding = binding
	return process.call(ctx, command, result)
}

func (r *ConversationRuntime) prepareRole(ctx context.Context, binding conversation.Binding) (*chatProcess, error) {
	if binding.Role != "" && binding.Role != config.DefaultRoleID && !r.multiRoleBridgeReady {
		return nil, conversation.FailKey("unsupported", "err.conv.capability_unsupported")
	}
	process, err := r.ensure(ctx, binding)
	if err == nil && process.partial {
		err = process.call(ctx, chatCommand{Action: "prepare", Binding: binding}, nil)
	}
	return process, err
}

func (r *ConversationRuntime) Create(ctx context.Context, binding conversation.Binding) (conversation.Binding, error) {
	process, err := r.prepareRole(ctx, binding)
	if err != nil {
		return binding, err
	}
	result := binding
	err = process.call(ctx, chatCommand{Action: "create", Binding: binding}, &result)
	return result, err
}

// Queue preparation waits for startup before starting the submission deadline.
// It never sends a model message.
func (r *ConversationRuntime) Prepare(ctx context.Context, binding conversation.Binding) error {
	_, err := r.prepareRole(ctx, binding)
	return err
}

func (r *ConversationRuntime) Submit(ctx context.Context, binding conversation.Binding, submission conversation.Submission) (conversation.Receipt, error) {
	if binding.Role != "" && binding.Role != config.DefaultRoleID && !r.multiRoleBridgeReady {
		return conversation.Receipt{}, conversation.FailKey("unsupported", "err.conv.capability_unsupported")
	}
	if submission.Source != "" {
		if r.CheckTurn == nil {
			return conversation.Receipt{}, conversation.FailKey("rejected", "err.peer.chat_denied")
		}
		if ok, _ := r.CheckTurn(submission.Source, submission.Grant); !ok {
			return conversation.Receipt{}, conversation.FailKey("rejected", "err.peer.chat_denied")
		}
	}
	process, err := r.ensure(ctx, binding)
	if err != nil {
		pub := conversation.PublicError(err)
		return conversation.Receipt{}, &conversation.Error{
			Code:        "rejected",
			Message:     pub.Message,
			MessageKey:  pub.MessageKey,
			MessageArgs: pub.MessageArgs,
		}
	}
	var receipt conversation.Receipt
	images, err := clawImages(ctx, submission)
	if err != nil {
		return receipt, err
	}
	roleID := binding.Role
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	roleCfg, _ := r.config.Get().Role(roleID)
	if roleCfg.EffectiveToolsEnabled() {
		files, fileErr := r.WorkspaceForRole(roleID)
		if fileErr == nil {
			fileErr = files.AcquireTurnScope(workspace.Scope{Source: submission.Source, Grant: submission.Grant,
				DelegationDepth: submission.DelegationDepth, OriginKind: submission.OriginKind, SourceRole: submission.SourceRole,
				RoleID: roleID, Conversation: binding.Key, Turn: submission.ID, Policy: roleCfg.Tools.Revision})
		}
		if fileErr == nil && process.transport != nil {
			fileErr = process.transport.BindTurn(workspace.RuntimeTurnBinding{
				GatewayEpoch:   process.epoch,
				RoleID:         roleID,
				AgentID:        OpenClawAgentID(roleID),
				WorkspaceID:    files.ID(),
				ConversationID: binding.Key,
				RunID:          submission.ID,
				PolicyRevision: roleCfg.Tools.Revision,
			})
			if fileErr != nil {
				_ = files.ReleaseTurn(submission.ID, true)
			}
		}
		if fileErr != nil {
			// Workspace admission happens before a message reaches the runtime.
			pub := conversation.PublicError(workspaceError(fileErr))
			pub.Code = "rejected"
			return receipt, pub
		}
	}
	if submission.Source != "" {
		if ok, _ := r.CheckTurn(submission.Source, submission.Grant); !ok {
			err = conversation.FailKey("rejected", "err.peer.chat_denied")
		}
	}
	if err == nil {
		err = process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: submission.ID, Text: submission.Text,
			Attachments: images, Files: submission.Files}, &receipt)
	}
	if err != nil && conversation.PublicError(err).Code == "rejected" {
		if process.transport != nil {
			process.transport.UnbindTurn(roleID, submission.ID)
		}
		if files := r.CurrentWorkspaceForRole(roleID); files != nil {
			_ = files.ReleaseTurn(submission.ID, true)
		}
	}
	return receipt, err
}

func (r *ConversationRuntime) Observe(ctx context.Context, binding conversation.Binding, request string, started time.Time) (conversation.Observation, error) {
	var observation conversation.Observation
	process, err := r.ensureFor(ctx, binding, startForRecovery)
	if err != nil {
		return observation, err
	}
	err = process.call(ctx, chatCommand{Action: "observe", Binding: binding, Run: request, Started: started.UnixMilli()}, &observation)
	if err == nil && observation.Stopped {
		roleID := binding.Role
		if roleID == "" {
			roleID = config.DefaultRoleID
		}
		if files := r.CurrentWorkspaceForRole(roleID); files != nil {
			if fileErr := files.ReleaseTurn(request, true); fileErr != nil {
				observation.Stopped, observation.Run = false, "running"
			} else if process.transport != nil {
				process.transport.UnbindTurn(roleID, request)
			}
		} else if process.transport != nil {
			process.transport.UnbindTurn(roleID, request)
		}
	}
	return observation, err
}

func (r *ConversationRuntime) History(ctx context.Context, binding conversation.Binding, offset int, cursor string) (conversation.Page, error) {
	var page conversation.Page
	err := r.invoke(ctx, binding, chatCommand{Action: "history", Offset: offset, Cursor: cursor}, &page)
	if err == nil && hasHistoryTools(page) {
		if files, fileErr := r.WorkspaceForRole(binding.Role); fileErr == nil {
			enrichHistoryTools(&page, binding.Key, files)
		}
	}
	return page, err
}

func (r *ConversationRuntime) Message(ctx context.Context, binding conversation.Binding, message string, offset int) (conversation.Fragment, error) {
	var fragment conversation.Fragment
	err := r.invoke(ctx, binding, chatCommand{Action: "message", Message: message, Offset: offset}, &fragment)
	return fragment, err
}

func (r *ConversationRuntime) Cancel(ctx context.Context, binding conversation.Binding, request string) error {
	files := r.CurrentWorkspaceForRole(binding.Role)
	if files != nil {
		files.CloseTurnAdmission(request)
		defer files.CancelTurn(request)
	}
	return r.invoke(ctx, binding, chatCommand{Action: "cancel", Run: request}, nil)
}

var _ conversation.Runtime = (*ConversationRuntime)(nil)
