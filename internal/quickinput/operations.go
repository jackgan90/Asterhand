package quickinput

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func (c *Controller) SetJournal(j operations.Journal) error {
	c.op.Lock()
	defer c.op.Unlock()
	c.journal = j
	if err := c.completePublication(); err != nil {
		return err
	}
	err := c.finishPublication(c.capture.publication)
	if errors.Is(err, operations.ErrMissing) || errors.Is(err, operations.ErrConflict) {
		// An invalid or mismatched capture receipt must not prevent the
		// node or the independently persisted Quick Input settings starting.
		c.mu.Lock()
		c.capture.markInvalid()
		c.mu.Unlock()
		return nil
	}
	return err
}

// ConfirmCaptureOperation only finishes the matching journal record. It never
// re-registers a shortcut or repeats an interrupted settings request.
func (c *Controller) ConfirmCaptureOperation(identity operations.Identity) error {
	c.op.Lock()
	defer c.op.Unlock()
	if p := c.capture.publication; p != nil && p.Identity == identity {
		return c.finishPublication(p)
	}
	return nil
}

func (c *Controller) ApplyOperation(ctx context.Context, change Change, i operations.Identity) (Status, error) {
	change.publication = &i
	return c.Apply(ctx, change)
}
func (c *Controller) LocaleOperation(ctx context.Context, change LocaleChange, i operations.Identity) (Status, error) {
	change.publication = &i
	return c.SetLocale(ctx, change)
}

func (c *Controller) completePublication() error {
	return c.finishPublication(c.Status().Desired.Publication)
}

func (c *Controller) finishPublication(p *operations.Publication) error {
	if p == nil {
		return nil
	}
	if c.journal == nil {
		return operations.ErrMissing
	}
	r, err := c.journal.Lookup(p.Actor, p.Node, p.ID)
	if errors.Is(err, operations.ErrMissing) {
		if at, e := operations.IDTime(p.ID); e == nil && time.Since(at) > operations.Retention {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if r.Identity != p.Identity {
		return operations.ErrConflict
	}
	if r.Terminal() {
		return nil
	}
	r.State, r.Accepted, r.Result = "completed", true, p.Result
	return c.journal.Finish(r, time.Now())
}
