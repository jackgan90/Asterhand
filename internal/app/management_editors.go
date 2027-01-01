package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/editors"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/management"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/model"
)

// A page is registered only for the lifetime of its private host connection.
// No editor snapshots are cached here or transferred to a reopened window.
type managementPage struct {
	app              *App
	id               string
	ctx              context.Context
	cancel           context.CancelFunc
	send             func(ipc.Message) error
	pending          sync.WaitGroup
	regular, control chan struct{}
}

type managementSessionKey struct{}

func (a *App) connectManagement(page string, send func(ipc.Message) error) (management.Window, error) {
	session := model.ID()
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), managementSessionKey{}, session))
	requests := a.Editors.Commands(ctx, "management", page)
	if requests == nil {
		cancel()
		return nil, ipc.ErrProtocol
	}
	p := &managementPage{app: a, id: page, ctx: ctx, cancel: cancel, send: send, regular: make(chan struct{}, 8), control: make(chan struct{}, 4)}
	refresh, versions := a.refreshSnapshot()
	p.pending.Go(func() { p.events(requests, refresh, versions) })
	return p, nil
}

func (p *managementPage) events(commands <-chan editors.Command, refresh <-chan struct{}, versions map[string]uint64) {
	workers := p.app.workersDone()
	for {
		select {
		case <-p.ctx.Done():
			// Broker unregisters before closing the command channel.
			for range commands {
			}
			return
		case cmd, open := <-commands:
			if !open {
				return
			}
			payload := compactResult(map[string]any{"node_id": p.app.Config.Get().NodeID, "request": cmd})
			if err := p.send(ipc.Message{Type: ipc.EditorRequest, ID: cmd.ID, Payload: payload}); err != nil {
				_ = p.app.Editors.Respond("management", editors.Poll{Page: p.id, Reply: &editors.Reply{ID: cmd.ID, Error: "busy"}})
			}
		case <-refresh:
			previous := versions
			refresh, versions = p.app.refreshSnapshot()
			for domain, revision := range versions {
				if previous[domain] != revision {
					p.changed(domain)
				}
			}
		case <-workers:
			workers = p.app.workersDone()
			p.changed("workers")
		}
	}
}

func (p *managementPage) changed(domain string) {
	_ = p.send(ipc.Message{Type: ipc.Changed, Payload: compactResult(map[string]string{"domain": domain})})
}

// Keep the pipe reader available while a probe, a save or a page read is
// outstanding. Editor replies and close decisions never wait for those slots.
func (p *managementPage) Handle(m ipc.Message) {
	if m.Type == ipc.EditorReply {
		var reply editors.Reply
		if decodeManagement(m.Payload, &reply) == nil && reply.ID == m.ID {
			_ = p.app.Editors.Respond("management", editors.Poll{Page: p.id, Reply: &reply})
		}
		return
	}
	if m.Type == ipc.WindowAction {
		// The controller forwards only explicit chat gestures to the node.
		select {
		case p.control <- struct{}{}:
			p.pending.Go(func() {
				defer func() { <-p.control }()
				err := p.app.Input.Open()
				p.respond(m, map[string]bool{"opened": err == nil}, err)
			})
		default:
			p.respond(m, nil, i18n.Err("err.management.busy"))
		}
		return
	}
	op, ok := ipc.Lookup(m.Op)
	if !ok || m.Type != ipc.Request {
		return
	}
	slots := p.regular
	if op.Control {
		slots = p.control
	}
	select {
	case slots <- struct{}{}:
		p.pending.Go(func() {
			defer func() { <-slots }()
			data, err := p.app.managementRequest(p.ctx, m)
			p.respond(m, data, err)
			if err == nil {
				if reply, ok := data.(automation.Response); !ok || reply.Error == nil {
					p.invalidate(m)
				}
			}
		})
	default:
		p.respond(m, nil, i18n.Err("err.management.busy"))
	}
}

func (p *managementPage) respond(m ipc.Message, data any, err error) {
	if err != nil {
		data = p.app.managementFailure(m, err)
	}
	response := ipc.Message{Type: ipc.Response, ID: m.ID, Op: m.Op, Failed: err != nil, Payload: compactResult(data)}
	if err := p.send(response); errors.Is(err, ipc.ErrTooLarge) {
		response.Failed = true
		response.Payload = compactResult(p.app.managementFailure(m, i18n.Err("err.management.reply_limit")))
		_ = p.send(response)
	}
}

func (p *managementPage) invalidate(m ipc.Message) {
	// Other writers (settings, workspace and roles) notify at the shared
	// mutation itself. harnesses.policy_save returns the full harness status
	// directly to its sole subscriber, so self-invalidation would duplicate
	// harnesses.status reads. Never infer catalog changes from the HTTP method.
	switch m.Op {
	case "commands.save", "commands.delete", "commands.delete_batch":
		p.changed("commands")
	case "workers.action", "workers.close_batch", "workers.interaction_decide", "workers.session_auto_approve":
		p.changed("workers")
	case "peers.update_access", "network.switch", "group.create", "group.rename", "group.join",
		"group.join_cancel", "group.join_decision", "group.leave", "group.remove":
		p.changed("nodes")
	case "automation.human_call":
		var input humanCallInput
		if json.Unmarshal(m.Payload, &input) != nil {
			return
		}
		if input.Name == "commands_patch" || input.Name == "commands_create" {
			p.changed("commands")
		}
	}
}

func (p *managementPage) Close() {
	p.cancel()
	p.pending.Wait()
	if p.app.Input != nil {
		p.app.Input.EndRecordingSession(p.ctx.Value(managementSessionKey{}).(string))
	}
}
