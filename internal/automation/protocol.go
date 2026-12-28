// Package automation owns the public operation catalog and transport-independent
// dispatch. Domain services remain responsible for their business rules.
package automation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
)

const (
	APIVersion  = core.APIVersion
	MaxRequest  = core.MaxRequest
	MaxResponse = core.MaxResponse
	MaxWait     = core.MaxWait
)

const (
	ToolsetCore    = core.ToolsetCore
	ToolsetGeneral = core.ToolsetGeneral
	ToolsetCollab  = core.ToolsetCollab
)

// Authoritative receipt scope families declared on each operation Definition so
// receipt authorization never guesses families from operation name prefixes.
const (
	ScopeNode          = "node"
	ScopeCommands      = "commands"
	ScopeConversations = "conversations"
	ScopeWorkspaces    = "workspaces"
	ScopeWorkers       = "workers"
	ScopeRoles         = "roles"
	ScopeNodeChat      = "node_chat"
	ScopeNone          = "none"
)

// TimeoutPolicy computes the dynamic HTTP write deadline for an operation from
// its raw JSON arguments. Returning <= 0 uses the transport default write timeout.
type TimeoutPolicy func(arguments json.RawMessage) time.Duration

// Reconciler repairs a non-terminal durable receipt using positive domain evidence.
type Reconciler func(context.Context, operations.Receipt) (operations.Receipt, error)

// TextProjector renders a bounded, model-readable MCP content[].text projection
// alongside StructuredContent (respecting the independent 48 KiB MCP text budget).
type TextProjector func(opName string, response Response) string

type (
	Error          = core.Error
	Principal      = core.Principal
	SchemaProvider = core.SchemaProvider
)

type Request struct {
	Version    string          `json:"api_version"`
	Node       string          `json:"node_id"`
	Operation  string          `json:"operation"`
	ID         string          `json:"operation_id,omitempty"`
	Arguments  json.RawMessage `json:"arguments"`
	SourceHint *SourceHint     `json:"source_hint,omitempty"`
}

type Response struct {
	// Local transport hint. Never included in the public envelope or a receipt.
	openPanel bool
	Version   string              `json:"api_version"`
	Node      string              `json:"node_id"`
	Instance  string              `json:"instance_id"`
	ID        string              `json:"operation_id,omitempty"`
	Data      any                 `json:"data,omitempty"`
	Receipt   *operations.Receipt `json:"receipt,omitempty"`
	Error     *Error              `json:"error,omitempty"`
}

func Fail(code, message string) *Error { return core.Fail(code, message) }

func PublicError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	code := core.CodeOperationFailed
	for _, candidate := range []error{operations.ErrMissing, operations.ErrConflict, operations.ErrExpired, operations.ErrInvalid, operations.ErrCapacity} {
		if errors.Is(err, candidate) {
			code = candidate.Error()
		}
	}
	if errors.Is(err, context.Canceled) {
		code = core.CodeCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		code = core.CodeWaitTimeout
	}
	if key, args, ok := i18n.ErrorDetails(err); ok {
		return &Error{Code: code, MessageKey: key, Args: args, Message: err.Error()}
	}
	// Raw OS/runtime errors may contain command text, credentials or local paths.
	return Fail(code, code)
}

type Call struct {
	Principal  Principal
	Identity   operations.Identity
	SourceHint *SourceHint
	// Authorize fetches the latest Principal from the server for mid-flight or
	// pre-return re-checks (such as receipt filtering when a toolset is revoked).
	Authorize func() (Principal, error)
	// Check must also be used immediately before an irreversible acceptance
	// point and before returning data from a long observation.
	Check func() error
	// Run invokes a composed business operation with the same authenticated
	// subject and an extra, server-owned acceptance guard (for draft leases).
	Run func(context.Context, Request, func() error) Response
}

type Outcome struct {
	Data any
	// Only a newly admitted desktop dispatch may request presentation.
	OpenPanel bool
	// Summary is a compact reference, never a graph, prompt or message body.
	Summary  any
	Accepted bool
	Unknown  bool
}

type Definition struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Role          string         `json:"role"`
	Toolset       string         `json:"toolset,omitempty"`
	Write         bool           `json:"write"`
	Batch         bool           `json:"batch"`
	Control       bool           `json:"control,omitempty"`
	Wait          bool           `json:"wait,omitempty"`
	Large         bool           `json:"large,omitempty"`
	Schema        map[string]any `json:"input_schema"`
	OutputSchema  map[string]any `json:"output_schema"`
	DataSchema    map[string]any `json:"-"`
	ScopeFamily   string         `json:"-"`
	TimeoutPolicy TimeoutPolicy  `json:"-"`
	Reconciler    Reconciler     `json:"-"`
	TextProjector TextProjector  `json:"-"`
	normalize     func(json.RawMessage) (any, error)
	target        func(any) string
	access        func(Principal, any) error
	reservePolicy func(any) (category string, skip bool)
	invoke        func(context.Context, Call, any) (Outcome, error)
}

func (d Definition) EffectiveToolset() string {
	if d.Toolset == "" {
		return ToolsetGeneral
	}
	return d.Toolset
}

func (d Definition) EffectiveScopeFamily() string {
	if d.ScopeFamily == "" {
		return ScopeNode
	}
	return d.ScopeFamily
}
