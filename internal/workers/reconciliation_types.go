package workers

import "time"

type pendingReconcileInfo struct {
	turnID           string
	workerID         string
	errCode          string
	errMsg           string
	retainLock       bool
	lockRoot         string
	lockKey          string
	nativeTurnID     string
	revoked          bool
	revokeReason     string
	contextAttempt   bool
	contextAccepted  bool
	contextZeroWrite bool
	attemptEpoch     int
	attemptNativeSID string
	deliveredAt      time.Time
}

type pendingLateAckInfo struct {
	turnID       string
	workerID     string
	nativeTurnID string
	attemptEpoch int
	deliveredAt  time.Time
}

type residentCommitAction int

const (
	residentActionNone residentCommitAction = iota
	residentActionTouch
	residentActionEvict
)
