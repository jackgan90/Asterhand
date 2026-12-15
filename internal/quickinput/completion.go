package quickinput

import "github.com/jackgan90/Asterhand/internal/quickinput/hostipc"

func (c *Controller) WatchingInbox() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.stopping && c.notifyApproval != nil && c.status.Desired.Enabled
}

func (c *Controller) UpdateInbox(count int, result bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unreadChats = count
	if result {
		c.resultAlerts++
	}
}

func (c *Controller) InboxStatus() (int, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unreadChats, c.resultAlerts
}

// ReplyCompleted is best effort and never creates or activates a surface.
func (c *Controller) ReplyCompleted() {
	c.mu.Lock()
	surface, stopping := c.surface, c.stopping
	c.mu.Unlock()
	if notifier, ok := surface.(interface{ ReplyCompleted() }); ok && !stopping {
		notifier.ReplyCompleted()
	}
}

func (s *remoteSurface) ReplyCompleted() {
	s.signalChange(hostipc.ReplyCompleted, "")
}

// ChatChanged is a hint, never an authoritative message or ticket. A hidden
// host catches up from the conversation service on its next visibility event.
func (c *Controller) ChatChanged(conversation string) {
	c.mu.Lock()
	s, ok := c.surface.(*remoteSurface)
	stopping := c.stopping
	c.mu.Unlock()
	if ok && !stopping {
		s.signalChange(hostipc.ChatChanged, conversation)
	}
}

func (c *Controller) SetApprovalNotifier(notify func()) {
	c.mu.Lock()
	c.notifyApproval = notify
	c.mu.Unlock()
}

func (c *Controller) ApprovalPending() {
	c.ReplyCompleted()
	c.ChatChanged("")
	c.mu.Lock()
	notify, stopping := c.notifyApproval, c.stopping
	c.mu.Unlock()
	if !stopping && notify != nil {
		notify()
	}
}

func (s *remoteSurface) signalChange(kind hostipc.Kind, conversation string) {
	// Dropping optional attention on a full/closed queue must not fail the host.
	select {
	case <-s.done:
		return
	default:
	}
	select {
	case s.out <- hostipc.Message{Version: hostipc.Version, Session: s.session, Kind: kind, ChatID: conversation}:
	case <-s.done:
	default:
	}
}
