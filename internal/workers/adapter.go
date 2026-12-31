package workers

import (
	"context"
	"errors"
	"reflect"
	"time"
)

// ErrPreStartFailed marks an adapter failure that occurred before any prompt
// was transmitted to the underlying native session, allowing Service to fail
// the turn cleanly without trapping the worker in reconciliation_required.
var ErrPreStartFailed = errors.New("pre_start_failed")

// ErrProcessStopUnconfirmed marks a ForceKill attempt where process termination
// could not be confirmed, requiring reconciliation and write-lock retention.
var ErrProcessStopUnconfirmed = errors.New("process_stop_unconfirmed")

type NativeItem struct {
	ItemID   string `json:"item_id"`
	Type     string `json:"type"`
	ClientID string `json:"client_id,omitempty"`
	Phase    string `json:"phase,omitempty"`
	Text     string `json:"text,omitempty"`
}

type NativeTurnRecord struct {
	NativeTurnID string       `json:"native_turn_id"`
	Status       string       `json:"status"`
	Items        []NativeItem `json:"items"`
}

type AdapterEvent struct {
	Kind            string
	ItemID          string
	Phase           string
	Summary         string
	VisibleDelta    string // Only user-facing answer text, never thoughts or raw frames.
	ToolStatus      string
	ExitCode        *int
	Bytes           int
	Item            *NativeItem
	NativeSessionID string
	AttemptTurnID   string
}

type TurnOutcome struct {
	State        string
	NativeTurnID string
	Items        []NativeItem
	ErrorCode    string
	ErrorMessage string
	LocalClose   bool
	StopErr      error
}

type ThreadOpenSpec struct {
	WorkerID                     string
	Executable                   string
	WorkspaceRoot                string
	NodeHome                     string
	AccessMode                   string
	ApprovalMode                 string
	MemoryMode                   string
	SessionAutoApprove           bool
	Model                        string
	ReasoningEffort              string
	ServiceTier                  string
	NativeDefaultsCaptured       bool
	NativeDefaultModel           string
	NativeDefaultReasoningEffort string
	RoleHint                     string
	NativeSessionID              string
	ReadOnlyMCP                  *ReadOnlyMCPEndpoint
	AdmitResume                  func(ctx context.Context, proc workerProcess, resume func() error) error
	CheckPolicy                  func() error
}

type TurnStartSpec struct {
	ThreadID            string
	WorkspaceRoot       string
	AccessMode          string
	ApprovalMode        string
	SessionAutoApprove  bool
	Prompt              string
	ClientCorrelationID string
	AttemptTurnID       string
	Model               string
	ReasoningEffort     string
	ServiceTier         string
	MaxWireFrameBytes   int
	BeforeWriteFrame    func() error
	OnInteraction       InteractionHandler
	// OnConfigResolved persists the actual native selection before prompt dispatch.
	OnConfigResolved func(model, effort string) error
}

type ThreadHandle struct {
	Key                          string
	NativeSessionID              string
	NativeDefaultsCaptured       bool
	NativeDefaultModel           string
	NativeDefaultReasoningEffort string
	ProcessRef                   any
	instanceID                   uint64
}

func applyOpenedHandle(w *Worker, t *Turn, handle ThreadHandle, now time.Time) (workerChanged, sessionBound bool) {
	if w.NativeSessionID == "" && handle.NativeSessionID != "" {
		w.NativeSessionID = handle.NativeSessionID
		if t != nil {
			t.NativeSessionID = handle.NativeSessionID
			t.UpdatedAt = now
		}
		workerChanged = true
		sessionBound = true
	}
	if !w.NativeDefaultsCaptured && handle.NativeDefaultsCaptured {
		w.NativeDefaultsCaptured = true
		w.NativeDefaultModel = handle.NativeDefaultModel
		w.NativeDefaultReasoningEffort = handle.NativeDefaultReasoningEffort
		workerChanged = true
	}
	if workerChanged {
		w.UpdatedAt = now
	}
	return workerChanged, sessionBound
}

func sameHandle(a, b ThreadHandle) bool {
	if a.instanceID != 0 || b.instanceID != 0 {
		return a.instanceID == b.instanceID
	}
	if a.Key != b.Key {
		return false
	}
	if a.ProcessRef == nil && b.ProcessRef == nil {
		return true
	}
	if a.ProcessRef == nil || b.ProcessRef == nil {
		return false
	}
	va, vb := reflect.ValueOf(a.ProcessRef), reflect.ValueOf(b.ProcessRef)
	if va.Type() != vb.Type() || !va.Comparable() || !vb.Comparable() {
		return false
	}
	return va.Equal(vb)
}

type Adapter interface {
	HarnessID() string
	OpenThread(ctx context.Context, spec ThreadOpenSpec) (ThreadHandle, error)
	StartTurn(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error)
	InterruptTurn(ctx context.Context, handle ThreadHandle, nativeTurnID string) error
	ForceKill(handle ThreadHandle) error
	InspectThreadTurns(ctx context.Context, handle ThreadHandle) ([]NativeTurnRecord, error)
	CloseThread(handle ThreadHandle) error
}

// SteerAdapter is optionally implemented by adapters whose native protocol
// supports injecting guidance into a currently running turn without cancelling it.
type SteerAdapter interface {
	SteerTurn(ctx context.Context, handle ThreadHandle, nativeTurnID, text string) error
}

// TurnHistoryInspector is optionally implemented by adapters to declare whether
// InspectThreadTurns can correlate historical turns via client_correlation_id.
type TurnHistoryInspector interface {
	SupportsTurnHistoryInspect() bool
}
