package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/devnodes"

	"github.com/jackgan90/Asterhand/internal/editors"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/management"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/notifications"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/quickinput"
	"github.com/jackgan90/Asterhand/internal/roles"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type session struct {
	expires time.Time
	csrf    string
}
type App struct {
	networkMu   sync.Mutex
	stopNetwork context.CancelFunc
	Automation  *automation.Server

	Management         *management.Controller
	activation         io.Closer
	Editors            *editors.Broker
	Config             *config.Manager
	Store              *store.Store
	Peers              *peer.Manager
	Roles              *roles.Service
	diagnosticExecutor executor.Executor
	Input              *quickinput.Controller
	inbox              desktopInbox
	Shortcut           *launch.ShortcutManager
	AutoStart          *launch.AutoStartManager
	Chat               *conversation.Service
	chatLaunching      sync.Map
	peerMedia          peerMedia
	Commands           *localcommands.Registry
	CommandLogs        quickinput.LogWindowHost
	Notifications      *notifications.Service
	Harnesses          *harnesses.Service
	Workers            *workers.Service
	desktopRequests    chan struct{}
	loginToken         string
	webAddress         string

	shutdown           shutdownCoordinator
	sessions           webSessionStore
	probes             probeCoordinator
	picker             commandPickerState
	batches            batchTracker
	settingsMu         sync.Mutex
	credentialRevision string

	peerListenMu     sync.Mutex
	peerListenTarget string
	peerAddress      string
	peerListenState  string
	peerListenErr    string
	peerServer       *http.Server
	peerClosed       bool
	peerListenFunc   func(ctx context.Context, network, address string) (net.Listener, error)
	peerRetryBase    time.Duration
	peerRetryMax     time.Duration
	peerSync         chan struct{}
	refreshMu        sync.Mutex
	refreshCh        chan struct{}
	refreshVersions  map[string]uint64
	workersCh        chan struct{}

	webSearchMu sync.Mutex
	chatRuntime *executor.ConversationRuntime
}

func New(c *config.Manager, x executor.Executor) (*App, error) {
	s, err := store.Open(filepath.Join(c.Home, "asterhand.db"))
	if err != nil {
		return nil, err
	}
	p, err := peer.Open(c, s)
	if err != nil {
		s.Close()
		return nil, err
	}
	if x == nil {
		if err := executor.ValidateSelection(c.Get()); err != nil {
			s.Close()
			return nil, err
		}
		if err := executor.InvalidateStaleVerification(c); err != nil {
			s.Close()
			return nil, err
		}
		x = &executor.Selected{Config: c}
	}
	a := &App{
		Config:    c,
		Store:     s,
		Peers:     p,
		peerSync:  make(chan struct{}, 1),
		refreshCh: make(chan struct{}),
		workersCh: make(chan struct{}),
	}
	a.probes.Reset("not_run")
	p.Ready = func() bool {
		_, _, state, _ := a.peerListenSnapshot()
		return state == peerListenStateListening
	}
	p.OnChange = func() {
		a.notifyRefresh("nodes")
		if a.Input != nil {
			a.Input.ChatChanged("")
		}
	}
	p.OnAccess = a.peerAccessChanged
	a.diagnosticExecutor = x
	tokenPath := filepath.Join(c.Home, "web-login.token")
	b, err := os.ReadFile(tokenPath)
	if errors.Is(err, os.ErrNotExist) {
		b = []byte(model.ID())
		err = config.AtomicFile(tokenPath, b, 0600)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	a.loginToken = string(b)
	a.Input = quickinput.New(c.Home)
	a.Input.SetCaptureRefresh(func() { a.notifyRefresh("settings") })
	if _, development := devnodes.Current(); development {
		a.Input.UseTrayOnly()
	} else {
		a.Shortcut = launch.NewShortcutManager(c.Home)
		a.AutoStart = launch.NewAutoStartManager(c.Home)
	}
	a.Commands = localcommands.Open(c.Home)
	runs := localcommands.NewRunManager(c.Home, localcommands.NewPlatformBackend(), nil)
	if err = a.Commands.ConfigureRuns(runs); err != nil {
		log.Printf("%s", i18n.T(i18n.Effective(), "err.localcmd.managed_unavailable"))
	}
	a.Input.SetCommandHandler(a.commandCall)
	a.CommandLogs = quickinput.NewLogWindowHost(c.Home, a.commandCall)
	a.prepareCommandNotifications(runs)
	preferences := a.Input.Status()
	a.prepareManagement()
	a.updateDesktopAppearance(preferences)
	a.chatRuntime = executor.NewConversationRuntime(c)
	a.Chat = conversation.New(c.Get().NodeID, s, a.chatRuntime)
	a.initRolesService()
	a.Chat.SetRoleLookup(a.LookupRoleState)
	a.Chat.EnableImages(filepath.Join(c.Home, "conversations", "images"))
	a.chatRuntime.OpenAttachment = a.Chat.OpenAttachment
	if os.Getenv("ASTERHAND_IMAGE_GENERATOR") == "sd-webui" {
		a.Chat.EnableImageGeneration(executor.LocalSDWebUI())
	}
	a.Input.SetConversationClient(desktopChatRouter{a})
	a.chatRuntime.CheckTurn = a.checkChatTurn
	a.Chat.SetCompletionHandler(a.Input.ReplyCompleted)
	a.Chat.SetTurnSettledHandler(func(roleID string) { a.scheduleRoleMetadataSync(roleID, false) })
	a.Chat.SetChangeHandler(a.Input.ChatChanged)
	a.Chat.SetApprovalHandler(a.Input.ApprovalPending)
	exePath, _ := os.Executable()
	if hs, err := harnesses.Open(c.Home, exePath); err != nil {
		s.Close()
		return nil, err
	} else {
		a.Harnesses = hs
	}
	if ws, err := workers.NewServiceWithHooks(
		c.Home,
		a.Harnesses,
		a.workerServiceHooks(),
		workers.NewCodexAdapter(),
		workers.NewClaudeAdapter(),
		workers.NewDeepSeekAdapter(),
		workers.NewAntigravityAdapter(),
	); err != nil {
		s.Close()
		return nil, err
	} else {
		a.Workers = ws
		a.wireWorkerNotifications()
	}
	a.chatRuntime.SetPlatformBridge(&chatPlatformBridge{app: a})
	a.desktopRequests = make(chan struct{}, 8)
	if err = a.prepareAutomation(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}
func (a *App) Start(ctx context.Context) (string, error) {
	ctx = a.shutdown.Begin(ctx)
	c := a.Config.Get()
	host, _, err := net.SplitHostPort(c.WebListen)
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", i18n.Err("err.app.web_loopback_only")
	}
	web, err := net.Listen("tcp", c.WebListen)
	if err != nil {
		return "", err
	}
	a.webAddress = web.Addr().String()
	if err = a.listenManagement(); err != nil {
		web.Close()
		return "", err
	}
	a.ResumePendingRoleDeletes(ctx)
	a.reconcileAllRolesOnStartup(ctx)
	a.Chat.Start()
	a.startChatResults(ctx)
	a.startPeerReplies(ctx)
	a.shutdown.Add(1)
	go a.watchDesktopInbox(ctx)
	if err = a.startAutomation(ctx); err != nil {
		web.Close()
		return "", err
	}
	if a.Harnesses != nil {
		a.Harnesses.ReconcileManagedOnStartup()
	}
	a.runNetwork(ctx, c.PeerListen)
	localServer := &http.Server{Handler: a.shutdown.WrapHTTP(a.local), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024}
	for _, run := range []func(){func() { localServer.Serve(web) }, func() { a.peerSyncLoop(ctx) }} {
		a.shutdown.Add(1)
		go func(fn func()) { defer a.shutdown.DoneTask(); fn() }(run)
	}
	a.shutdown.Add(1)
	go func() {
		defer a.shutdown.DoneTask()
		<-ctx.Done()
		a.RequestStop(true)
		localServer.Close()
		a.stopPeerNetwork()
		if a.Automation != nil {
			shutdown, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			_ = a.Automation.Close(shutdown)
		}
	}()
	return fmt.Sprintf("http://%s/#login=%s", a.webAddress, a.loginToken), nil
}
func (a *App) Close() error {
	return a.shutdown.CloseOnce(func() error {
		var managementErr error
		if a.activation != nil {
			managementErr = a.activation.Close()
		}
		if a.Editors != nil {
			a.Editors.Close()
		}
		if a.Management != nil {
			managementErr = errors.Join(managementErr, a.Management.Close())
		}
		if a.chatRuntime != nil {
			a.chatRuntime.BeginPlatformShutdown()
		}
		a.RequestStop(true)
		a.shutdown.WaitAll()
		chatErr := a.Chat.Close()
		commandCtx, commandCancel := context.WithTimeout(context.Background(), 15*time.Second)
		commandErr := a.Commands.Close(commandCtx)
		commandCancel()
		var logErr error
		if a.Notifications != nil {
			logErr = a.Notifications.Close()
		}
		if a.CommandLogs != nil {
			logErr = errors.Join(logErr, a.CommandLogs.Close())
		}
		if a.Input != nil {
			a.Input.Close()
		}
		var workerErr error
		if a.Workers != nil {
			workerCtx, workerCancel := context.WithTimeout(context.Background(), 15*time.Second)
			workerErr = a.Workers.Close(workerCtx)
			workerCancel()
		}
		return errors.Join(managementErr, chatErr, commandErr, workerErr, logErr, a.closeStoreAfterPlatformDrain())
	})
}
func (a *App) Address() string       { return a.webAddress }
func (a *App) Done() <-chan struct{} { return a.shutdown.Done() }

func (a *App) shortcutStatus() launch.ShortcutStatus {
	if a == nil || a.Shortcut == nil {
		return launch.ShortcutStatus{}
	}
	return a.Shortcut.Status()
}

func (a *App) autoStartStatus() launch.AutoStartStatus {
	if a == nil || a.AutoStart == nil {
		return launch.AutoStartStatus{Mechanism: "unsupported"}
	}
	return a.AutoStart.Status()
}

// Keep the SSE wakeup and the desktop versions under one lock. Several
// writes can share a wakeup without losing a domain or reloading unrelated lists.
func (a *App) notifyRefresh(domains ...string) {
	if len(domains) == 0 {
		domains = []string{"nodes", "settings", "commands", "roles", "harnesses"}
	}
	a.refreshMu.Lock()
	if a.refreshVersions == nil {
		a.refreshVersions = make(map[string]uint64)
	}
	for _, domain := range domains {
		a.refreshVersions[domain]++
	}
	if a.refreshCh != nil {
		close(a.refreshCh)
	}
	a.refreshCh = make(chan struct{})
	a.refreshMu.Unlock()
}

func (a *App) refreshDone() <-chan struct{} {
	ch, _ := a.refreshSnapshot()
	return ch
}

func (a *App) refreshSnapshot() (<-chan struct{}, map[string]uint64) {
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()
	if a.refreshCh == nil {
		a.refreshCh = make(chan struct{})
	}
	return a.refreshCh, maps.Clone(a.refreshVersions)
}

func (a *App) notifyWorkers() {
	a.refreshMu.Lock()
	if a.workersCh != nil {
		close(a.workersCh)
	}
	a.workersCh = make(chan struct{})
	a.refreshMu.Unlock()
}

func (a *App) workersDone() <-chan struct{} {
	a.refreshMu.Lock()
	if a.workersCh == nil {
		a.workersCh = make(chan struct{})
	}
	ch := a.workersCh
	a.refreshMu.Unlock()
	return ch
}
