package hostipc

const MaxActivationSamples = 16

type ActivationStage string

const (
	ActivationUIStarted       ActivationStage = "ui_started"
	ActivationPositioned      ActivationStage = "positioned"
	ActivationBeforeShow      ActivationStage = "before_show"
	ActivationShown           ActivationStage = "shown"
	ActivationReturned        ActivationStage = "activate_returned"
	ActivationReorderReturned ActivationStage = "reorder_returned"
	ActivationActivated       ActivationStage = "activated"
	ActivationDeactivated     ActivationStage = "deactivated"
	ActivationSettled         ActivationStage = "settled"
	ActivationInterrupted     ActivationStage = "interrupted"
	ActivationHidden          ActivationStage = "hidden"
	ActivationNotReady        ActivationStage = "not_ready"
	ActivationDispatchFailed  ActivationStage = "dispatch_failed"
)

// ActivationTrace carries bounded window observations, without text or input contents.
type ActivationTrace struct {
	ReceivedMicros int64              `json:"received_us"`
	FirstShow      bool               `json:"first_show,omitempty"`
	Samples        []ActivationSample `json:"samples"`
}

type ActivationSample struct {
	Stage         ActivationStage `json:"stage"`
	AtMicros      int64           `json:"at_us"`
	Window        uint64          `json:"hwnd,omitempty"`
	Foreground    uint64          `json:"foreground,omitempty"`
	ForegroundPID uint32          `json:"foreground_pid,omitempty"`
	InputTick     uint32          `json:"input_tick,omitempty"`
	Visible       bool            `json:"visible,omitempty"`
	Minimized     bool            `json:"minimized,omitempty"`
	Topmost       bool            `json:"topmost,omitempty"`
	RelatedWindow uint64          `json:"related_window,omitempty"`
	Hit           uint64          `json:"hit,omitempty"`
	HitPID        uint32          `json:"hit_pid,omitempty"`
	HitTopmost    bool            `json:"hit_topmost,omitempty"`
	Result        bool            `json:"result,omitempty"`
}

func (t ActivationTrace) valid() bool {
	if t.ReceivedMicros <= 0 || len(t.Samples) == 0 || len(t.Samples) > MaxActivationSamples {
		return false
	}
	for _, sample := range t.Samples {
		if sample.AtMicros <= 0 {
			return false
		}
		switch sample.Stage {
		case ActivationUIStarted, ActivationPositioned, ActivationBeforeShow, ActivationShown, ActivationReturned,
			ActivationActivated, ActivationDeactivated, ActivationSettled, ActivationInterrupted, ActivationHidden,
			ActivationNotReady, ActivationDispatchFailed, ActivationReorderReturned:
		default:
			return false
		}
	}
	return true
}
