package workers

import (
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type CreateInput struct {
	OperationID       string
	OperationKey      string
	ActorID           string
	CallerID          string
	CollabCallerEpoch uint64
	HarnessID         string
	WorkspaceRoot     string
	Alias             string
	AccessMode        string
	ApprovalMode      string
	MemoryMode        string
	MemoryModeSet     bool
	RoleHint          string
	Model             string
	ReasoningEffort   string
	ServiceTier       string
	ServiceTierSet    bool
	ContextSource     *ContextSourceSpec
}

type SendInput struct {
	OperationID         string
	OperationKey        string
	ActorID             string
	CallerID            string
	CollabCallerEpoch   uint64
	PanelThread         string // Optional caller-scoped digest supplied by the authorized desktop adapter.
	WorkerID            string
	ExpectedWorkspaceID string
	Prompt              string
	Model               string
	ReasoningEffort     string
	ServiceTier         string
	ServiceTierSet      bool
	ArtifactPaths       []string
	GitRef              string
	DiffBase            string
	OutputContract      string
	WallClockSeconds    int
}

// An absent or inherited tier must stay absent on the wire so native/worker defaults remain intact.
func normalizeServiceTier(harnessID, tier string, explicit bool) (string, error) {
	if tier == ServiceTierInherit || (tier == "" && !explicit) {
		return "", nil
	}
	if caps, ok := harnesses.StaticCapabilities(harnessID); ok && slices.Contains(caps.ServiceTiers, tier) {
		return tier, nil
	}
	return "", &core.Error{
		Code: core.CodeInvalidParameters, Field: "service_tier",
		MessageKey: "err.worker.service_tier",
		Message:    "Invalid or unsupported service_tier for this harness. Omit it, use inherit, or choose a tier listed in harness capabilities.",
	}
}

func validateReasoningEffort(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "", nil
	}
	if len(v) > 32 {
		return "", core.Fail("invalid_parameters", "reasoning_effort must be at most 32 characters")
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return "", core.Fail("invalid_parameters", "reasoning_effort contains unsupported characters")
		}
	}
	return v, nil
}

type SteerInput struct {
	TurnID      string
	WorkspaceID string
	Text        string
	CheckCaller func() error
}
