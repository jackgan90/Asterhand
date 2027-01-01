package quickinput

import (
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

type recording struct {
	ID      string    `json:"recording_id"`
	Expires time.Time `json:"expires"`
	Binding *Binding  `json:"binding,omitempty"`
	owner   string
}

func (c *Controller) StartRecording(owner string, sessionExpires time.Time) (any, error) {
	c.op.Lock()
	defer c.op.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping || c.trayOnly || !c.status.Supported || c.status.CleanupPending != 0 || c.capture.status.CleanupPending != 0 {
		return nil, statusError(409, "err.quickinput.record_unavailable")
	}
	if c.record != nil && time.Now().Before(c.record.Expires) {
		return nil, statusError(409, "err.quickinput.record_other_page")
	}
	expires := time.Now().Add(30 * time.Second)
	if sessionExpires.Before(expires) {
		expires = sessionExpires
	}
	c.record = &recording{ID: model.ID(), Expires: expires, owner: owner}
	return *c.record, nil
}

func (c *Controller) Recording(id, owner string, cancel bool) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record == nil || c.record.ID != id || c.record.owner != owner || time.Now().After(c.record.Expires) {
		return nil, statusError(404, "err.quickinput.record_expired")
	}
	result := *c.record
	if cancel {
		c.record = nil
	}
	return result, nil
}

// EndRecordingSession releases only the shortcut recorder opened by this
// management window. Another window may already own a newer recording.
func (c *Controller) EndRecordingSession(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record != nil && session != "" && strings.HasPrefix(c.record.owner, session+":") {
		c.record = nil
	}
}
