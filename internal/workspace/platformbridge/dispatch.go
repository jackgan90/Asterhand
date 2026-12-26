package platformbridge

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func CallTimeout(longTimeout bool) time.Duration {
	if longTimeout {
		return 30 * time.Second
	}
	return 15 * time.Second
}

func ContextCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	var domain *contract.Error
	if errors.As(err, &domain) {
		return domain.Code
	}
	return "platform_failure"
}

func ResolveOutcome(res contract.PlatformResult, err error) contract.PlatformOutcome {
	outcome := res.Outcome
	if outcome != contract.PlatformNone && outcome != "" {
		return outcome
	}
	switch {
	case err == nil:
		return contract.PlatformCommitted
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return contract.PlatformCancelled
	default:
		return contract.PlatformFailed
	}
}

func EndState(outcome contract.PlatformOutcome, platformDetail, cancelReason string, readOnly, executed bool, state, detail string) (string, string) {
	switch outcome {
	case contract.PlatformCommitted:
		return "completed", ""
	case contract.PlatformFailed:
		return "failed", platformDetail
	case contract.PlatformCancelled:
		if cancelReason != "" {
			return "cancelled", cancelReason
		}
		return "cancelled", platformDetail
	case contract.PlatformUnknown:
		return "unknown", platformDetail
	}
	if cancelReason != "" {
		detail = cancelReason
	}
	if readOnly && cancelReason != "" {
		return "cancelled", detail
	}
	if !executed && state == "failed" && cancelReason == "" {
		return state, detail
	}
	if readOnly || state == "cancelled" && detail != "runtime_stopped" {
		return "cancelled", detail
	}
	return "unknown", detail
}
