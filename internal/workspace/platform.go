package workspace

import (
	"context"
	"encoding/json"
	"time"
)

const PlatformResultBytes = 32 * 1024

type PlatformCapabilities struct {
	Commands bool
	Workers  bool
	Nodes    bool
}

// PlatformBridge adapts platform domain services to the private chat transport.
// Capabilities must return immediately without I/O or domain locks.
type PlatformBridge interface {
	Capabilities() PlatformCapabilities
	Call(context.Context, PlatformRequest) (PlatformResult, error)
}

type PlatformRequest struct {
	Tool, Action, OperationID string
	Source, Grant             string
	RoleID                    string
	DelegationDepth           uint8
	Conversation, Turn        string
	Started                   time.Time
	Args                      PlatformArgs
}

type PlatformOutcome string

const (
	PlatformNone      PlatformOutcome = "none"
	PlatformCommitted PlatformOutcome = "committed"
	PlatformFailed    PlatformOutcome = "failed"
	PlatformCancelled PlatformOutcome = "cancelled"
	PlatformUnknown   PlatformOutcome = "unknown"
)

type PlatformResult struct {
	Value   any
	Outcome PlatformOutcome
}

// PlatformArgs contains validated JSON primitives or collections from the sealed schema.
type PlatformArgs map[string]any

func (a PlatformArgs) String(key string) string {
	v, _ := a[key].(string)
	return v
}

func (a PlatformArgs) Bool(key string) bool {
	v, _ := a[key].(bool)
	return v
}

func (a PlatformArgs) Int(key string) int {
	v, _ := a[key].(float64)
	return int(v)
}

func (a PlatformArgs) Has(key string) bool {
	_, ok := a[key]
	return ok
}

func (a PlatformArgs) Strings(key string) []string {
	values, _ := a[key].([]any)
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = v.(string)
	}
	return out
}

func (a PlatformArgs) Answers() map[string][]string {
	values, _ := a["answers"].(map[string]any)
	if values == nil {
		return nil
	}
	out := make(map[string][]string, len(values))
	for key := range values {
		out[key] = PlatformArgs(values).Strings(key)
	}
	return out
}

func PlatformJSONFits(value any) bool {
	data, err := json.Marshal(value)
	return err == nil && len(data) <= PlatformResultBytes
}
