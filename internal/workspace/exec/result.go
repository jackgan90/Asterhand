package exec

import (
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func (sess *session) approvalMetaLocked() approvalMeta {
	return approvalMeta{
		approvalMode:     sess.approvalMode,
		userApproved:     sess.userApproved,
		approvalDecision: sess.approvalDecision,
		approvalWaitMs:   sess.approvalWaitMs,
	}
}

func (m *Manager) snapshotExecResult(sess *session, offset int64, limit int, advanceCursor bool) contract.ExecResult {
	if limit <= 0 || limit > contract.MaxExecPollBytes {
		limit = contract.MaxExecPollBytes
	}
	m.mu.Lock()
	proc := sess.proc
	stopReason := sess.stopReason
	unsafe := sess.unsafeLinks
	meta := sess.approvalMetaLocked()
	if advanceCursor || offset < 0 {
		offset = sess.pollCursor
	}
	m.mu.Unlock()
	if proc == nil {
		return contract.ExecResult{
			Status:           "running",
			SessionID:        sess.id,
			Escalated:        sess.escalated,
			ApprovalMode:     meta.approvalMode,
			UserApproved:     meta.userApproved,
			ApprovalDecision: meta.approvalDecision,
			ApprovalWaitMs:   meta.approvalWaitMs,
		}
	}

	slice := proc.OutputSnapshot(offset, limit)
	if advanceCursor {
		m.mu.Lock()
		if slice.NextOffset > sess.pollCursor {
			sess.pollCursor = slice.NextOffset
		}
		m.mu.Unlock()
	}
	res := buildExecResultWithSlice(sess, slice, stopReason, meta)
	if unsafe {
		res.Warning = "unsafe_links_detected"
	}
	return res
}

func buildExecResult(sess *session, stopReason string, meta approvalMeta) contract.ExecResult {
	slice := sess.proc.OutputSnapshot(0, contract.MaxExecPollBytes)
	res := buildExecResultWithSlice(sess, slice, stopReason, meta)
	if sess.unsafeLinks {
		res.Warning = "unsafe_links_detected"
	}
	return res
}

func buildExecResultWithSlice(sess *session, slice sandbox.OutputSlice, stopReason string, meta approvalMeta) contract.ExecResult {
	info := sess.proc.ExitInfo()
	status := "running"
	reason := ""
	tlsHint := info.TLSHint
	escalationAvail := false
	if info.Exited {
		if tlsHint == "" && info.ExitCode != 0 {
			tlsHint = sandbox.DetectWindowsTLSHint(info.ExitCode, slice.Output)
		}
		escalationAvail = !sess.escalated && info.ExitCode != 0 && (tlsHint == "windows_schannel_restricted" || sessionIndicatesRestrictedAccess(sess, slice.Output, info.Reason))
		switch {
		case stopReason == "cancelled" || info.Reason == "cancelled":
			status, reason = "cancelled", "cancelled"
		case info.Reason != "":
			status, reason = "failed", info.Reason
		case stopReason != "":
			status, reason = "failed", stopReason
		case info.ExitCode != 0:
			status, reason = "failed", fmt.Sprintf("exit_code=%d", info.ExitCode)
		default:
			status = "completed"
		}
	}
	return contract.ExecResult{
		Status:              status,
		SessionID:           sess.id,
		Output:              slice.Output,
		NextOffset:          slice.NextOffset,
		TotalBytes:          slice.TotalBytes,
		Truncated:           slice.Truncated,
		ExitCode:            info.ExitCode,
		DurationMs:          info.DurationMs,
		Reason:              reason,
		TLSHint:             tlsHint,
		Escalated:           sess.escalated,
		ApprovalMode:        meta.approvalMode,
		UserApproved:        meta.userApproved,
		ApprovalDecision:    meta.approvalDecision,
		ApprovalWaitMs:      meta.approvalWaitMs,
		EscalationAvailable: escalationAvail,
	}
}

func sessionIndicatesRestrictedAccess(sess *session, output, reason string) bool {
	if outputIndicatesRestrictedAccess(output, reason) {
		return true
	}
	low := strings.ToLower(output + "\n" + reason)
	zhNotFound := string([]byte{0xe6, 0x9c, 0xaa, 0xe8, 0x83, 0xbd, 0xe6, 0x89, 0xbe, 0xe5, 0x88, 0xb0, 0xe6, 0x96, 0x87, 0xe4, 0xbb, 0xb6})
	if !strings.Contains(low, "could not find file") && !strings.Contains(low, zhNotFound) {
		return false
	}
	if sess == nil || sess.wsRoot == "" {
		return false
	}
	return len(sandbox.ExtractExternalPathCandidates(output, sess.wsRoot, sess.tempRoot)) > 0
}

func outputIndicatesRestrictedAccess(output, reason string) bool {
	low := strings.ToLower(output + "\n" + reason)
	for _, needle := range []string{
		"access is denied",
		"access to the path",
		"access_denied",
		"unauthorizedaccessexception",
		"permissionerror",
		"eperm",
		"eacces",
		string([]byte{0xe6, 0x8b, 0x92, 0xe7, 0xbb, 0x9d, 0xe8, 0xae, 0xbf, 0xe9, 0x97, 0xae}),
		string([]byte{0xe8, 0xae, 0xbf, 0xe9, 0x97, 0xae, 0xe8, 0xa2, 0xab, 0xe6, 0x8b, 0x92, 0xe7, 0xbb, 0x9d}),
		"cannot create item",
		"write-protected",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func classifyExecTerminal(info sandbox.ExitInfo, stopReason string, unsafe bool, recErr error) (string, string) {
	if stopReason == "runtime_stopped" {
		return "unknown", "runtime_stopped"
	}
	if recErr != nil {
		return "unknown", contract.Code(recErr)
	}
	if info.Reason == "cancelled" || stopReason == "cancelled" {
		return "cancelled", "cancelled"
	}
	if info.Reason != "" {
		return "failed", info.Reason
	}
	if stopReason != "" {
		return "failed", stopReason
	}
	if info.ExitCode != 0 {
		return "failed", fmt.Sprintf("exit_code=%d", info.ExitCode)
	}
	if unsafe {
		return "failed", "unsafe_links_detected"
	}
	return "completed", ""
}
