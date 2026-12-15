package workers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type Budgets struct {
	MaxActiveTurns     int
	MaxResidentProcs   int
	WallClockTimeout   time.Duration
	StallTimeout       time.Duration
	InterruptGrace     time.Duration
	IdleRecycleTimeout time.Duration
	InputCallerGrace   time.Duration
	InputClaimedGrace  time.Duration
	InteractionTimeout time.Duration
}

func DefaultBudgets() Budgets {
	return Budgets{
		MaxActiveTurns:     4,
		MaxResidentProcs:   4,
		WallClockTimeout:   30 * time.Minute,
		StallTimeout:       10 * time.Minute,
		InterruptGrace:     10 * time.Second,
		IdleRecycleTimeout: 10 * time.Minute,
		InputCallerGrace:   15 * time.Second,
		InputClaimedGrace:  30 * time.Second,
		InteractionTimeout: 30 * time.Minute,
	}
}

const (
	MinWallClockSeconds = 30
	MaxWallClockSeconds = 3600
	MinDeferSeconds     = 30
	MaxDeferSeconds     = 300
	maxBufferedComments = 20
	maxCommentaryBytes  = 2048
	maxSteerBytes       = 16 << 10
)

type runningTurn struct {
	turnID                 string
	workerID               string
	workspaceID            string
	workspaceRoot          string
	worktreeKey            string
	harnessID              string
	accessMode             string
	callerID               string
	callerEpoch            uint64
	targetWorkerEpoch      uint64
	targetDisableEpoch     uint64
	targetWriteEpoch       uint64
	contextSnapshotID      string
	contextDispatched      bool
	contextAccepted        bool
	contextAcceptPersisted bool
	contextAttemptEpoch    int
	contextCandidateSID    string
	contextDeliveredAt     time.Time
	nativeTurnID           string
	handle                 *ThreadHandle
	revoked                bool
	revokeReason           string
	cancelled              bool
	enteredReconcile       bool
	turnCtx                context.Context
	turnCancel             context.CancelFunc
	cancelCh               chan struct{}
	cancelOnce             sync.Once
	forceKillCtx           context.Context
	forceKillCancel        context.CancelFunc
	forceKillCh            chan struct{}
	forceKillOnce          sync.Once
	forceKillErr           error
	stopErr                error
	persistErr             error
	wallClock              time.Duration
	execStarted            time.Time
	waitingSince           time.Time
	pausedTotal            time.Duration
	lastEventAt            time.Time
	lastProgress           string
	streamEvents           int64
	streamBytes            int64
	commentarySeq          int64
	commentaries           []CommentaryEntry
	doneCh                 chan struct{}
}

func (rt *runningTurn) signalCancel() {
	rt.cancelOnce.Do(func() {
		if rt.turnCancel != nil {
			rt.turnCancel()
		}
		close(rt.cancelCh)
	})
}

func (rt *runningTurn) signalForceKill() {
	rt.forceKillOnce.Do(func() {
		if rt.forceKillCancel != nil {
			rt.forceKillCancel()
		}
		if rt.forceKillCh != nil {
			close(rt.forceKillCh)
		}
	})
}

type worktreeLock struct {
	turnID        string
	workerID      string
	workspaceRoot string
	worktreeKey   string
	retained      bool
}

type residentProc struct {
	workerID    string
	harnessID   string
	executable  string
	policyEpoch uint64
	handle      ThreadHandle
	lastUsedAt  time.Time
}

type Service struct {
	home      string
	store     *Store
	harnesses *harnesses.Service
	adapters  map[string]Adapter
	budgets   Budgets
	now       func() time.Time

	mu                       sync.Mutex
	stopping                 bool
	closed                   bool
	activeTurns              map[string]*runningTurn // turnID -> runningTurn
	workerTurn               map[string]string       // workerID -> active turnID
	writeLocks               map[string]worktreeLock // turnID -> held write lock
	devWriteLocksDirty       bool                    // release snapshot needs another publish
	devWriteLocksWake        chan struct{}
	pendingReconcile         map[string]pendingReconcileInfo // turnID -> unpersisted reconciliation
	pendingLateAcks          map[string]pendingLateAckInfo   // turnID -> unpersisted late Codex ACK
	residents                map[string]*residentProc
	nextResidentID           uint64
	waiters                  map[string][]chan struct{} // turnID -> notification chans
	turnCommentaries         map[string][]CommentaryEntry
	turnCommentaryOrder      []string
	interactions             map[string]*pendingInteraction
	replyReceipts            map[replyReceiptKey]replyReceipt
	onInteractionsChanged    func([]InteractionView)
	beforePruneTerminalTurns func(svc *Service, expired []Turn, now time.Time) ([]string, error)
	probeCtx                 context.Context
	probeCancel              context.CancelFunc
	extractCtx               context.Context
	extractCancel            context.CancelFunc
	ctxExtractSlots          chan struct{}
	reconcileProbeSlots      chan struct{}
	modelCache               map[modelCacheKey]*modelCacheEntry
	modelFlights             map[modelFlightKey]*modelProbeFlight
	activeProbes             map[uint64]*activeModelProbe
	stoppingProbes           []*activeModelProbe
	nextProbeID              uint64
	probeGlobalSlots         chan struct{}
	probeHarnessSlots        map[string]chan struct{}
	wg                       sync.WaitGroup
	reaperStop               chan struct{}
	reaperOnce               sync.Once
}

func NewService(home string, hs *harnesses.Service, adapters ...Adapter) (*Service, error) {
	return NewServiceWithHooks(home, hs, ServiceHooks{}, adapters...)
}

func NewServiceWithHooks(home string, hs *harnesses.Service, hooks ServiceHooks, adapters ...Adapter) (*Service, error) {
	st, err := OpenStore(home)
	if err != nil {
		return nil, err
	}
	am := map[string]Adapter{}
	for _, a := range adapters {
		am[a.HarnessID()] = a
	}
	probeCtx, probeCancel := context.WithCancel(context.Background())
	extractCtx, extractCancel := context.WithCancel(context.Background())
	s := &Service{
		home:                     home,
		store:                    st,
		harnesses:                hs,
		adapters:                 am,
		budgets:                  DefaultBudgets(),
		now:                      time.Now,
		activeTurns:              map[string]*runningTurn{},
		workerTurn:               map[string]string{},
		writeLocks:               map[string]worktreeLock{},
		devWriteLocksWake:        make(chan struct{}, 1),
		pendingReconcile:         map[string]pendingReconcileInfo{},
		pendingLateAcks:          map[string]pendingLateAckInfo{},
		residents:                map[string]*residentProc{},
		waiters:                  map[string][]chan struct{}{},
		turnCommentaries:         map[string][]CommentaryEntry{},
		interactions:             map[string]*pendingInteraction{},
		beforePruneTerminalTurns: hooks.BeforePruneTerminalTurns,
		probeCtx:                 probeCtx,
		probeCancel:              probeCancel,
		extractCtx:               extractCtx,
		extractCancel:            extractCancel,
		ctxExtractSlots:          make(chan struct{}, maxGlobalContextExtracts),
		reconcileProbeSlots:      make(chan struct{}, maxGlobalContextExtracts),
		modelCache:               map[modelCacheKey]*modelCacheEntry{},
		modelFlights:             map[modelFlightKey]*modelProbeFlight{},
		activeProbes:             map[uint64]*activeModelProbe{},
		probeGlobalSlots:         make(chan struct{}, maxGlobalModelProbes),
		probeHarnessSlots:        map[string]chan struct{}{},
		reaperStop:               make(chan struct{}),
	}
	if err := s.markInterruptedOnStartup(); err != nil {
		_ = st.Close()
		return nil, err
	}
	if hs != nil {
		hs.OnRevokeWorker = s.RevokeWorkerHarness
		hs.OnRevokeWorkerWrite = s.RevokeWorkerWriteHarness
		hs.OnRevokeCaller = s.RevokeCaller
	}
	s.wg.Add(1)
	go s.idleReaperLoop()
	return s, nil
}

// SetBeforePruneTerminalTurns updates the hook invoked before 30-day terminal
// turn summaries are deleted during retention maintenance.
func (s *Service) SetBeforePruneTerminalTurns(fn func(svc *Service, expired []Turn, now time.Time) ([]string, error)) {
	s.mu.Lock()
	s.beforePruneTerminalTurns = fn
	s.mu.Unlock()
}

// PruneRetention runs the shared detail/summary/capacity retention pass for now.
func (s *Service) PruneRetention(now time.Time) {
	s.pruneHistory(now.UTC())
}

func (s *Service) Budgets() Budgets {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budgets
}

func (s *Service) SetBudgets(b Budgets) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.MaxActiveTurns > 0 {
		s.budgets.MaxActiveTurns = b.MaxActiveTurns
	}
	if b.MaxResidentProcs > 0 {
		s.budgets.MaxResidentProcs = b.MaxResidentProcs
	}
	if b.WallClockTimeout > 0 {
		s.budgets.WallClockTimeout = b.WallClockTimeout
	}
	if b.StallTimeout > 0 {
		s.budgets.StallTimeout = b.StallTimeout
	}
	if b.InterruptGrace > 0 {
		s.budgets.InterruptGrace = b.InterruptGrace
	}
	if b.IdleRecycleTimeout > 0 {
		s.budgets.IdleRecycleTimeout = b.IdleRecycleTimeout
	}
	if b.InputCallerGrace > 0 {
		s.budgets.InputCallerGrace = b.InputCallerGrace
	}
	if b.InteractionTimeout > 0 {
		s.budgets.InteractionTimeout = b.InteractionTimeout
	}
}

func (s *Service) Create(ctx context.Context, in CreateInput) (Worker, error) {
	if in.AccessMode == "" {
		in.AccessMode = harnesses.AccessReadOnly
	}
	caps, ok := harnesses.StaticCapabilities(in.HarnessID)
	if !ok || !caps.SupportsWorker {
		return Worker{}, automation.Fail("unsupported_worker", "Harness is not supported as a managed worker")
	}
	if _, ok := s.adapters[in.HarnessID]; !ok {
		return Worker{}, automation.Fail("unsupported_worker", "No runtime adapter is registered for this harness yet")
	}
	exe, err := s.harnesses.IsWorkerAccessEnabled(in.HarnessID, in.AccessMode)
	if err != nil {
		return Worker{}, err
	}
	if exe == "" && caps.WorkerManaged {
		return Worker{}, automation.Fail("unavailable", "Target harness executable was not found")
	}
	protLevel := caps.ReadOnlyLevel
	if in.AccessMode == harnesses.AccessWorkspaceWrite {
		protLevel = caps.WorkspaceWriteLevel
	}
	if protLevel == harnesses.ProtectionUnsupported {
		return Worker{}, automation.Fail("unsupported_access_mode", "Requested access_mode is not supported for this harness")
	}
	reqApprovalMode, effApprovalMode, err := NormalizeApprovalMode(in.AccessMode, in.ApprovalMode, caps)
	if err != nil {
		return Worker{}, err
	}
	memoryMode, err := NormalizeMemoryMode(in.MemoryMode, in.MemoryModeSet)
	if err != nil {
		return Worker{}, err
	}
	if memoryMode == MemoryModeDisabled && !caps.SupportsMemoryControl && in.HarnessID != harnesses.HarnessDeepSeek {
		return Worker{}, automation.Fail("unsupported_memory_mode", "This harness cannot disable cross-session memory for an individual worker")
	}
	ws, canonRoot, err := s.harnesses.ResolveWorkspace(in.WorkspaceRoot, in.AccessMode)
	if err != nil {
		return Worker{}, err
	}
	alias := strings.TrimSpace(in.Alias)
	if len(alias) > 64 {
		return Worker{}, automation.Fail("invalid_parameters", "Alias must be at most 64 characters")
	}
	effort, err := validateReasoningEffort(in.ReasoningEffort)
	if err != nil {
		return Worker{}, err
	}
	wtKey, _ := harnesses.WorktreeKey(canonRoot)
	return s.createWorkerWithOptionalContext(ctx, in, caps, ws.ID, canonRoot, wtKey, alias, reqApprovalMode, effApprovalMode, memoryMode, protLevel, effort)
}

func (s *Service) CloseWorker(ctx context.Context, workerID, expectedWorkspaceID string) (Worker, error) {
	now := s.now().UTC()
	var detached *residentProc
	s.mu.Lock()
	w, err := s.store.GetWorker(workerID)
	if errors.Is(err, ErrNotFound) {
		s.mu.Unlock()
		return Worker{}, automation.Fail("not_found", "Worker not found")
	}
	if err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	if expectedWorkspaceID != "" && !harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, expectedWorkspaceID) {
		s.mu.Unlock()
		return Worker{}, automation.Fail("workspace_mismatch", "Worker does not belong to the expected workspace")
	}
	if w.State == WorkerClosed {
		s.hydrateWorkerSnapshot(&w)
		s.mu.Unlock()
		return w, nil
	}
	if w.State == WorkerReconcile || s.hasPendingOrRetainedForWorkerLocked(w.ID) {
		s.mu.Unlock()
		return Worker{}, automation.Fail("reconciliation_required", "Resolve pending reconciliation turn before closing worker")
	}
	if _, busy := s.workerTurn[w.ID]; busy {
		s.mu.Unlock()
		return Worker{}, automation.Fail("worker_busy", "Cancel active turn before closing worker")
	}
	w.State = WorkerClosed
	w.ActiveTurnID = ""
	w.UpdatedAt = now
	w.ClosedAt = &now
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	snapView, err := s.store.CloseWorkerWithSnapshotExpire(w, now)
	if err != nil {
		s.mu.Unlock()
		return Worker{}, err
	}
	w.ContextSnapshot = snapView
	if rp, ok := s.residents[w.ID]; ok {
		detached = rp
		delete(s.residents, w.ID)
	}
	s.mu.Unlock()

	s.closeDetachedResident(detached)
	return w, nil
}
