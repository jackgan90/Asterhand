// Package core holds the domain-independent primitives shared by automation
// transports, registries, and backend domain services.
package core

const (
	CodeInvalidParameters      = "invalid_parameters"
	CodeInvalidOperationID     = "invalid_operation_id"
	CodeInvalidRequest         = "invalid_request"
	CodeInvalidResponse        = "invalid_response"
	CodeInvalidCursor          = "invalid_cursor"
	CodeVersionMismatch        = "version_mismatch"
	CodeWrongNode              = "wrong_node"
	CodeRequestTooLarge        = "request_too_large"
	CodeResponseTooLarge       = "response_too_large"
	CodePromptTooLarge         = "prompt_too_large"
	CodeForbidden              = "forbidden"
	CodeUnauthorized           = "unauthorized"
	CodeAuthorizationRequired  = "authorization_required"
	CodeAuthorizationRevoked   = "authorization_revoked"
	CodeToolsetDisabled        = "toolset_disabled"
	CodeNotFound               = "not_found"
	CodeConflict               = "conflict"
	CodeBusy                   = "busy"
	CodeCapacity               = "capacity"
	CodeStorageFull            = "storage_full"
	CodeUnavailable            = "unavailable"
	CodeNodeUnavailable        = "node_unavailable"
	CodeResultUnknown          = "result_unknown"
	CodeReconciliationRequired = "reconciliation_required"
	CodeWaitTimeout            = "wait_timeout"
	CodeCancelled              = "cancelled"
	CodeConfiguration          = "configuration"
	CodeOperationFailed        = "operation_failed"
	CodeUnsupportedPlatform    = "unsupported_platform"
)

type Error struct {
	Code       string            `json:"code"`
	MessageKey string            `json:"message_key,omitempty"`
	Message    string            `json:"message"`
	Args       map[string]string `json:"args,omitempty"`
	Field      string            `json:"field,omitempty"`
}

func (e *Error) Error() string         { return e.Code + ": " + e.Message }
func Fail(code, message string) *Error { return &Error{Code: code, Message: message} }
