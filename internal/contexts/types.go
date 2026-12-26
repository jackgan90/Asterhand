// Package contexts implements deterministic, read-only point-in-time context
// extraction, redaction, and post-XML-escape budgeting for cross-harness worker
// collaboration.
package contexts

import (
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

const (
	BudgetVersion     = 1
	DefaultMaxBytes   = 64 << 10
	MinMaxBytes       = 4 << 10
	MaxSnapshotBytes  = 128 << 10
	MaxReadLineBytes  = 32 << 20
	MaxChainReadBytes = 64 << 20
	MaxMirrorDBBytes  = 64 << 20
	MaxLineageDepth   = 16
	MaxWarnings       = 8
	MaxWarningBytes   = 160
	MaxSourceRefBytes = 80
)

const (
	ModeNone          = "none"
	ModeCallerSession = "caller_session"
	ModeWorker        = "worker"
)

const (
	CompactionNone        = "none"
	CompactionStandard    = "standard"
	CompactionWindowReset = "window_reset"
)

const (
	WarnCodexEncryptedNotesOmitted = "codex_encrypted_notes_omitted"
	WarnWorkerSourceTurnsExpired   = "worker_source_turns_expired"
	WarnWorkerSecretTurnsOmitted   = "worker_secret_turns_omitted"
)

// ExtractRequest specifies a verified host session to snapshot at creation time.
// UserHome is normally left empty (resolved via os.UserHomeDir on the server)
// and may only be overridden by isolated unit tests.
type ExtractRequest struct {
	SourceHarness string
	SessionID     string
	TurnID        string
	CallID        string
	WorkspaceRoot string
	MaxBytes      int
	UserHome      string
	Now           func() time.Time
}

type WindowSummary struct {
	WindowIndex    int
	CompactionMode string
	SummaryText    string
	PlanText       string
}

type TurnEntry struct {
	WindowIndex int
	Role        string // "user" | "assistant"
	Text        string
	ToolSummary string
	Timestamp   string
}

type RawConversation struct {
	SourceHarness      string
	SourceRef          string
	WorkspaceRoot      string
	CompactionMode     string
	SourceWindows      int
	Turns              []TurnEntry
	Summaries          []WindowSummary
	Warnings           []string
	FrozenAt           time.Time
	SourceTurnsExpired bool
}

type FrozenSnapshot struct {
	XMLBody            string
	ByteLen            int
	SourceHarness      string
	SourceRef          string
	SourceWindows      int
	CompactionMode     string
	TurnsIncluded      int
	TurnsOmitted       int
	SourceTurnsExpired bool
	Truncated          bool
	BudgetVersion      int
	Warnings           []string
	FrozenAt           time.Time
}

func fail(code, msg string) error {
	return core.Fail(code, msg)
}

func normalizeMaxBytes(n int) int {
	if n <= 0 {
		return DefaultMaxBytes
	}
	if n < MinMaxBytes {
		return MinMaxBytes
	}
	if n > MaxSnapshotBytes {
		return MaxSnapshotBytes
	}
	return n
}

func boundedWarnings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, min(len(in), MaxWarnings))
	for _, w := range in {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		w = truncateUTF8(w, MaxWarningBytes)
		out = append(out, w)
		if len(out) >= MaxWarnings {
			break
		}
	}
	return out
}

func formatSourceRef(harnessID, id string) string {
	ref := strings.TrimSpace(harnessID) + ":" + strings.TrimSpace(id)
	return truncateUTF8(ref, MaxSourceRefBytes)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return s
	}
	return textcodec.ClampUTF8String(s, maxBytes)
}

func appendWarning(dst []string, msg string) []string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == msg {
			return dst
		}
	}
	return append(dst, msg)
}
