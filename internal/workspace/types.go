// Package workspace owns the bounded local assistant filesystem, versions and
// operation receipts. Native adapters and public business APIs share this owner.
package workspace

import (
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
	"github.com/jackgan90/Asterhand/internal/workspace/media"
	"github.com/jackgan90/Asterhand/internal/workspace/platformbridge"
	"github.com/jackgan90/Asterhand/internal/workspace/transport"
	"github.com/jackgan90/Asterhand/internal/workspace/web"
)

const (
	MaxFileBytes      = contract.MaxFileBytes
	MaxBatchBytes     = contract.MaxBatchBytes
	MaxTargets        = contract.MaxTargets
	MaxWorkspaceBytes = contract.MaxWorkspaceBytes
	MaxWorkspaceFiles = contract.MaxWorkspaceFiles
	MaxVersionBytes   = contract.MaxVersionBytes
	MaxActivityBytes  = contract.MaxActivityBytes
	MaxCalls          = contract.MaxCalls
	MaxOperationBytes = contract.MaxOperationBytes
	MaxSummaryRunes   = contract.MaxSummaryRunes
	MaxSummaryBytes   = contract.MaxSummaryBytes
	PageBytes         = contract.PageBytes
	PageItems         = contract.PageItems
	MissingRevision   = contract.MissingRevision

	MaxPDFBytes              = contract.MaxPDFBytes
	MaxImageBytes            = contract.MaxImageBytes
	MaxImagesPerCall         = contract.MaxImagesPerCall
	MaxMediaBatchBytes       = contract.MaxMediaBatchBytes
	MaxMediaCalls            = contract.MaxMediaCalls
	MaxPDFCalls              = contract.MaxPDFCalls
	MaxPDFProcessMemoryBytes = contract.MaxPDFProcessMemoryBytes

	MaxActiveCalls    = contract.MaxActiveCalls
	MaxWebCalls       = contract.MaxWebCalls
	MaxPlatformCalls  = contract.MaxPlatformCalls
	MaxModifyingCalls = contract.MaxModifyingCalls
	MaxIndexCalls     = contract.MaxIndexCalls
	MaxQueuedCalls    = contract.MaxQueuedCalls
	DefaultRoot       = contract.DefaultRoot
	HostReadRoot      = contract.HostReadRoot

	PhaseRegistered       = contract.PhaseRegistered
	PhaseQueued           = contract.PhaseQueued
	PhaseAwaitingApproval = contract.PhaseAwaitingApproval
	PhasePreparing        = contract.PhasePreparing
	PhaseRunning          = contract.PhaseRunning
	PhaseDraining         = contract.PhaseDraining
	PhaseTerminal         = contract.PhaseTerminal

	MaxExecSessionsPerTurn        = contract.MaxExecSessionsPerTurn
	DefaultExecYieldMs            = contract.DefaultExecYieldMs
	MaxExecYieldMs                = contract.MaxExecYieldMs
	MaxExecHttpPollMs             = contract.MaxExecHttpPollMs
	DefaultExecTimeoutSec         = contract.DefaultExecTimeoutSec
	MaxExecTimeoutSec             = contract.MaxExecTimeoutSec
	MaxExecPollBytes              = contract.MaxExecPollBytes
	MaxExecSessionBytes           = contract.MaxExecSessionBytes
	MaxSandboxTempBytes           = contract.MaxSandboxTempBytes
	MaxSandboxTempFiles           = contract.MaxSandboxTempFiles
	ApprovalWaitTimeout           = contract.ApprovalWaitTimeout
	MaxApprovalReasonBytes        = contract.MaxApprovalReasonBytes
	MaxExternalPaths              = contract.MaxExternalPaths
	MaxExecCommandBytes           = contract.MaxExecCommandBytes
	MaxEscalationReasonInputBytes = contract.MaxEscalationReasonInputBytes
	MaxVerifiableScriptBytes      = contract.MaxVerifiableScriptBytes
	MaxVerifiableExeBytes         = contract.MaxVerifiableExeBytes

	PlatformResultBytes = contract.PlatformResultBytes
	PlatformNone        = contract.PlatformNone
	PlatformCommitted   = contract.PlatformCommitted
	PlatformFailed      = contract.PlatformFailed
	PlatformCancelled   = contract.PlatformCancelled
	PlatformUnknown     = contract.PlatformUnknown
)

type (
	Error         = contract.Error
	Scope         = contract.Scope
	Target        = contract.Target
	Begin         = contract.Begin
	Register      = contract.Register
	SealItem      = contract.SealItem
	SealBatch     = contract.SealBatch
	ApprovalView  = contract.ApprovalView
	TrustItemView = contract.TrustItemView
	Step          = contract.Step
	Change        = contract.Change
	Operation     = contract.Operation
	Entry         = contract.Entry
	Fragment      = contract.Fragment
	Page          = contract.Page
	Mutation      = contract.Mutation
	Artifact      = contract.Artifact
	TraceEvent    = contract.TraceEvent

	ExecStartRequest        = contract.ExecStartRequest
	ExecApprovalWaitRequest = contract.ExecApprovalWaitRequest
	ExecPollRequest         = contract.ExecPollRequest
	ExecControlRequest      = contract.ExecControlRequest
	ExecKillRequest         = contract.ExecKillRequest
	ExecSessionSummary      = contract.ExecSessionSummary
	ExecResult              = contract.ExecResult

	PlatformCapabilities = contract.PlatformCapabilities
	PlatformBridge       = contract.PlatformBridge
	PlatformRequest      = contract.PlatformRequest
	PlatformOutcome      = contract.PlatformOutcome
	PlatformResult       = contract.PlatformResult
	PlatformArgs         = contract.PlatformArgs

	WebSearchConfig    = web.Config
	WebSearchStatus    = web.Status
	Transport          = transport.Transport
	RuntimeTurnBinding = transport.RuntimeTurnBinding

	bridgeRequest   = contract.BridgeRequest
	pdfOptions      = contract.PDFOptions
	pdfRuntime      = media.PDFRuntime
	pdfRunner       = media.PDFRunner
	mediaReadResult = media.ReadResult
)

type Status struct {
	WebSearch      *WebSearchStatus `json:"web_search,omitempty"`
	ID             string           `json:"workspace_id"`
	Supported      bool             `json:"supported"`
	Authorized     bool             `json:"authorized"`
	Ready          bool             `json:"ready"`
	Policy         string           `json:"policy_revision"`
	ExecutionMode  string           `json:"execution_mode,omitempty"`
	TrustRevision  string           `json:"trust_revision,omitempty"`
	TrustRuleCount int              `json:"trust_rule_count"`
	AllowedItems   []TrustItemView  `json:"allowed_items,omitempty"`
	Reason         string           `json:"unavailable_reason,omitempty"`
	Busy           bool             `json:"busy"`
	Enforcement    string           `json:"enforcement"`
	Capabilities   []string         `json:"capabilities"`
	Limits         map[string]int64 `json:"limits"`
}

func fail(code string) error                 { return contract.Fail(code) }
func Code(err error) string                  { return contract.Code(err) }
func revision(data []byte) string            { return contract.Revision(data) }
func publicOperation(op Operation) Operation { return contract.PublicOperation(op) }
func artifactID(op string, index int) string { return contract.ArtifactID(op, index) }
func PlatformJSONFits(value any) bool        { return contract.PlatformJSONFits(value) }
func PlatformCommandLogCursorLimit() int     { return platformbridge.CommandLogCursorLimit() }
func PlatformLocalPath(path string) bool     { return platformbridge.LocalPath(path) }

var ValidateWebSearchBaseURL = web.ValidateSearchBaseURL
