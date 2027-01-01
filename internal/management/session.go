package management

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

func (c *Controller) serve(s *session, init ipc.Initialization) error {
	if err := s.peer.Send(ipc.Message{Type: ipc.Initialize, Payload: ipc.Body(init)}); err != nil {
		return err
	}
	// The reader also consumes the final placement while WebView2 exits.
	readDone := make(chan error, 1)
	s.reader.Add(1)
	go func() {
		defer s.reader.Done()
		readDone <- c.receive(s, init.AppearanceInfo)
	}()
	startDeadline := time.NewTimer(15 * time.Second)
	defer startDeadline.Stop()
	ready := s.started
	for {
		select {
		case err := <-readDone:
			return err
		case <-s.peer.Done():
			return ErrDesktopUnavailable
		case <-ready:
			startDeadline.Stop()
			ready = nil
		case <-startDeadline.C:
			return ErrDesktopUnavailable
		case <-s.shutdown:
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := s.peer.SendAndWait(ctx, ipc.Message{Type: ipc.Shutdown})
			cancel()
			if err != nil {
				return err
			}
			// The child closes its pipe after BrowserProcessExited. Give it
			// that time even when shutdown arrived before ready.
			select {
			case err := <-readDone:
				return err
			case <-time.After(12 * time.Second):
				return ErrDesktopUnavailable
			}
		}
	}
}

func (c *Controller) ready(s *session, initial ipc.AppearanceInfo) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active != s || (c.state != Starting && !c.stopped) {
		return ErrDesktopUnavailable
	}
	if c.stopped {
		return nil
	}
	if c.appearance != initial {
		if err := s.peer.Send(ipc.Message{Type: ipc.Appearance, Payload: ipc.Body(c.appearance)}); err != nil {
			return err
		}
	}
	if err := s.activate(s.target); err != nil {
		return err
	}
	c.state = Open
	close(s.started)
	return nil
}

func (c *Controller) receive(s *session, initial ipc.AppearanceInfo) error {
	m, err := s.peer.Read()
	if err != nil {
		return err
	}
	if m.Type != ipc.Ready {
		return ipc.ErrProtocol
	}
	var window Window
	if c.opts.Connect != nil {
		window, err = c.opts.Connect(m.ID, s.peer.Send)
		if err != nil {
			return err
		}
		defer window.Close()
	}
	if err = c.ready(s, initial); err != nil {
		return err
	}
	for {
		m, err = s.peer.Read()
		if err != nil {
			return err
		}
		switch m.Type {
		case ipc.CloseDecision:
			var decision ipc.Decision
			if json.Unmarshal(m.Payload, &decision) == nil && decision.Allow {
				c.mu.Lock()
				if c.active == s {
					c.state = Closing
				}
				c.mu.Unlock()
			}
		case ipc.WindowAction:
			var command ipc.WindowCommand
			if json.Unmarshal(m.Payload, &command) != nil {
				return ipc.ErrProtocol
			}
			if command.Action == "open_chat" && window != nil && m.ID != "" {
				window.Handle(m)
			}
			if command.Action == "placement" && command.Placement != nil {
				if err = savePlacement(c.opts.Home, *command.Placement); err != nil {
					return err
				}
			}
		case ipc.FilePick, ipc.NativeDrag:
			if err = s.peer.Send(c.selectionReply(m)); err != nil {
				return err
			}
		case ipc.Request, ipc.EditorReply:
			if window == nil {
				return ipc.ErrProtocol
			}
			window.Handle(m)
		}
	}
}

func (c *Controller) selectionFailure(err error) ipc.Selection {
	c.mu.Lock()
	locale := c.appearance.Locale
	c.mu.Unlock()
	message, key, _ := i18n.LocalizeError(locale, err)
	return ipc.Selection{ErrorKey: key, Error: message}
}

// Only the dedicated script picker may send a path. File/drop references are
// minted here, then bound to their originals inside the ordinary-user host.
func (c *Controller) selectionReply(m ipc.Message) ipc.Message {
	var v ipc.Selection
	err := json.Unmarshal(m.Payload, &v)
	reply := ipc.Message{Type: m.Type, ID: m.ID}
	switch {
	case err != nil:
		err = ipc.ErrProtocol
	case v.Script && m.Type == ipc.FilePick && c.opts.ScriptPath != nil:
		reply.Type, reply.Op = ipc.Response, "commands.pick_script"
		path := v.Path
		v = ipc.Selection{}
		if privatedirs.Overlaps(path, c.opts.ProtectedRoots) {
			err = i18n.Err("err.management.protected")
		} else {
			v.Path, err = c.opts.ScriptPath(path)
		}
	case v.Script || v.Path != "" || len(v.Items) == 0:
		err = ipc.ErrProtocol
	default:
		for i := range v.Items {
			v.Items[i].RefID = rand.Text()
		}
		if m.Type == ipc.NativeDrag {
			v.DropRefID = rand.Text()
		}
	}
	if err != nil {
		if _, _, ok := i18n.ErrorDetails(err); !ok {
			err = i18n.Err("err.management.protocol")
		}
		reply.Failed = reply.Type == ipc.Response
		v = c.selectionFailure(err)
	}
	reply.Payload = ipc.Body(v)
	return reply
}
