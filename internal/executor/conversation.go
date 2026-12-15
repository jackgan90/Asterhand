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
	"github.com/jackgan90/Asterhand/internal/workspace"
	"github.com/jackgan90/Asterhand/packaging"
)

// ConversationRuntime is independent of task Execute. It owns a private Gateway
// and never adopts an existing listener or the user's personal OpenClaw home.
type ConversationRuntime struct {
	CheckTurn        func(string, string) (bool, bool)
	config           *config.Manager
	gate             chan struct{}
	process          *chatProcess
	fingerprint      string
	startup          *chatStartup
	failedStartup    string
	start            chatStarter
	ctx              context.Context
	cancel           context.CancelFunc
	workspaceMu      sync.Mutex
	trustApplyMu     sync.Mutex
	workspace        *workspace.Service
	platformBridge   workspace.PlatformBridge
	platformShutdown bool
	onApproval       func()
	titleClient      *http.Client
	titleEndpoint    string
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
	r := &ConversationRuntime{config: manager, gate: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
	r.start = r.startWithWorkspace
	return r
}

func (r *ConversationRuntime) Describe() (conversation.Descriptor, error) {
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
	status := ConfiguredCapabilities(r.config, c).Chat
	return conversation.Descriptor{ID: "openclaw", Binding: chatBindingID(), Provider: c.LLM.Provider, Model: c.LLM.Model,
		Prompt:        conversationPrompt(c).Application,
		CanSend:       status.Available,
		SendError:     status.Detail,
		SendErrorKey:  status.MessageKey,
		SendErrorArgs: status.MessageArgs,
		Capabilities:  conversation.Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true, ImageInput: llm.SupportsImages(c.LLM.Model), ImageOutput: true}}, nil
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
	if err := installChatAssets(chatBridgeFiles, "chatbridge", filepath.Join(root, "bridge")); err != nil {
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
	if !promptEnabled {
		plan.Application = plan.Application.Fallback("unconfirmed")
	}
	access, _ := ctx.Value(workspaceTransportKey{}).(*workspace.Transport)
	wsToken := ""
	if c.LocalTools.Enabled {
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
	cmd.Dir, cmd.Env = root, conversationEnvironment(root, options.NodePath, provider.KeyEnv, key, token, wsToken)
	process, err := launchChatProcess(cmd, diagnostic)
	if err != nil {
		diagnostic.finish("launch_failed")
		return nil, err
	}
	process.mediaPort, process.mediaToken = port, token
	bootstrap := chatCommand{Action: "bootstrap", Entry: options.EntryPath, Port: port, Token: token,
		Prompt: &plan.Application, PromptInstance: plan.Instance}
	if deadline, ok := ctx.Deadline(); ok {
		bootstrap.StartupTimeoutMS = max(1, min(conversationStartupBudget.Milliseconds(), time.Until(deadline).Milliseconds()-1000))
	}
	if err := process.call(ctx, bootstrap, nil); err != nil {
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
	r.workspaceMu.Lock()
	files := r.workspace
	r.workspaceMu.Unlock()
	if files != nil {
		return files.RuntimeStopped()
	}
	return nil
}

func (r *ConversationRuntime) invoke(ctx context.Context, binding conversation.Binding, command chatCommand, result any) error {
	process, err := r.ensure(ctx, binding)
	if err != nil {
		return err
	}
	command.Binding = binding
	return process.call(ctx, command, result)
}

func (r *ConversationRuntime) Create(ctx context.Context, binding conversation.Binding) (conversation.Binding, error) {
	result := binding
	err := r.invoke(ctx, binding, chatCommand{Action: "create"}, &result)
	return result, err
}

// Queue preparation waits for startup before starting the submission deadline.
// It never sends a model message.
func (r *ConversationRuntime) Prepare(ctx context.Context, binding conversation.Binding) error {
	_, err := r.ensure(ctx, binding)
	return err
}

func (r *ConversationRuntime) Submit(ctx context.Context, binding conversation.Binding, submission conversation.Submission) (conversation.Receipt, error) {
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
	if r.config.Get().LocalTools.Enabled {
		files, fileErr := r.Workspace()
		if fileErr == nil {
			fileErr = files.AcquireTurnScope(workspace.Scope{Source: submission.Source, Grant: submission.Grant,
				DelegationDepth: submission.DelegationDepth, Conversation: binding.Key, Turn: submission.ID, Policy: r.config.Get().LocalTools.Revision})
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
		err = process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: submission.ID, Text: submission.Text, Attachments: images}, &receipt)
	}
	if err != nil && conversation.PublicError(err).Code == "rejected" {
		if files, fileErr := r.Workspace(); fileErr == nil {
			_ = files.ReleaseTurn(submission.ID, true)
		}
	}
	return receipt, err
}

func (r *ConversationRuntime) Observe(ctx context.Context, binding conversation.Binding, request string, started time.Time) (conversation.Observation, error) {
	var observation conversation.Observation
	err := r.invoke(ctx, binding, chatCommand{Action: "observe", Run: request, Started: started.UnixMilli()}, &observation)
	if err == nil && observation.Stopped {
		if files, fileErr := r.Workspace(); fileErr == nil {
			if fileErr = files.ReleaseTurn(request, true); fileErr != nil {
				observation.Stopped, observation.Run = false, "running"
			}
		}
	}
	return observation, err
}

func (r *ConversationRuntime) History(ctx context.Context, binding conversation.Binding, offset int, cursor string) (conversation.Page, error) {
	var page conversation.Page
	err := r.invoke(ctx, binding, chatCommand{Action: "history", Offset: offset, Cursor: cursor}, &page)
	if err == nil && hasHistoryTools(page) {
		if files, fileErr := r.Workspace(); fileErr == nil {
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
	r.workspaceMu.Lock()
	files := r.workspace
	r.workspaceMu.Unlock()
	if files != nil {
		files.CloseTurnAdmission(request)
		defer files.CancelTurn(request)
	}
	return r.invoke(ctx, binding, chatCommand{Action: "cancel", Run: request}, nil)
}

var _ conversation.Runtime = (*ConversationRuntime)(nil)
