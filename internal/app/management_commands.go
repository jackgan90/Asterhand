package app

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

type commandSaveInput struct {
	Command   localcommands.Command `json:"command"`
	Revision  string                `json:"expected_revision,omitempty"`
	Operation string                `json:"operation_id"`
}

type commandDeleteInput struct {
	ID        string `json:"id"`
	Revision  string `json:"expected_revision"`
	Operation string `json:"operation_id"`
}

type commandRunInput struct {
	ID     string   `json:"id"`
	RunID  string   `json:"run_id,omitempty"`
	RunIDs []string `json:"run_ids,omitempty"`
}

type commandAcknowledgment struct {
	localcommands.CommandReference
	Receipt *operations.Receipt `json:"receipt"`
}

func (a *App) managementCommands(ctx context.Context, m ipc.Message) (result any, err error) {
	defer func() { err = commandError(err) }()
	switch m.Op {
	case "commands.list_page":
		var in struct {
			Revision string `json:"revision"`
			Offset   int    `json:"offset"`
			Limit    int    `json:"limit"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.Commands.ListPage(in.Revision, in.Offset, in.Limit)
	case "commands.get":
		var in struct {
			ID string `json:"id"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.commandDetail(in.ID)
	case "commands.state":
		var in struct {
			IDs []string `json:"ids"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.commandStates(in.IDs)
	case "commands.save":
		var in commandSaveInput
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.saveHumanCommand(ctx, a.Automation.Registry.DispatchManagement, in)
	case "commands.delete":
		var in commandDeleteInput
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.deleteHumanCommand(ctx, a.Automation.Registry.DispatchManagement, in)
	case "commands.delete_batch":
		var in humanItemBatch[commandDeleteItem]
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.deleteCommandBatchCore(ctx, a.Automation.Registry.DispatchManagement, in.Items)
	case "commands.open_logs":
		var in struct {
			ID     string                `json:"id"`
			Anchor *hostipc.WindowAnchor `json:"anchor,omitempty"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		if in.Anchor != nil {
			if !in.Anchor.Valid() {
				return nil, i18n.Err("err.management.protocol")
			}
			ctx = logwindow.WithAnchor(ctx, *in.Anchor)
		}
		return a.commandRunAction(ctx, "logs", commandRunInput{ID: in.ID})
	case "commands.stop", "commands.stop_all":
		var in commandRunInput
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.commandRunAction(ctx, strings.TrimPrefix(m.Op, "commands."), in)
	}
	// commands.pick_script is accepted exclusively through the native FilePick path.
	return nil, i18n.Err("err.management.protocol")
}

func (a *App) commandDetail(id string) (localcommands.Command, error) {
	if !wire.ValidID(id) {
		return localcommands.Command{}, wire.FailKey("invalid", "err.localcmd.invalid_wire_req")
	}
	return a.Commands.Get(id)
}

func (a *App) commandStates(ids []string) (any, error) {
	runs, err := a.Commands.RunStatesBatch(ids)
	if err != nil {
		return nil, err
	}
	return map[string]any{"runs": runs, "managed_available": a.Commands.ManagedAvailable(), "notifications": a.notificationStatus()}, nil
}

func (a *App) commandRunAction(ctx context.Context, action string, in commandRunInput) (any, error) {
	request := wire.Request{Action: action, ID: in.ID, RunID: in.RunID, RunIDs: in.RunIDs}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	switch action {
	case "stop":
		return a.Commands.StopRun(in.ID, in.RunID)
	case "stop_all":
		err := a.Commands.StopRuns(in.ID, in.RunIDs)
		return map[string]bool{"accepted": err == nil}, err
	default:
		err := a.openCommandLogs(ctx, in.ID)
		return map[string]bool{"opened": err == nil}, err
	}
}

// Translate a full editor save into the same journalled create/patch commands
// used by the editor broker. Only the selected object's revision participates.
func (a *App) saveHumanCommand(ctx context.Context, dispatch humanDispatch, in commandSaveInput) (any, error) {
	c := in.Command
	if c.Graph == nil || (c.Revision != "" && c.Revision != in.Revision) {
		return nil, wire.FailKey("invalid", "err.localcmd.invalid_wire_req")
	}
	if c.ID == "" && in.Revision == "" {
		return a.dispatchCommandChange(ctx, dispatch, "commands_create", in.Operation, automation.CommandInput{
			Name: c.Name, Aliases: c.Aliases, Description: c.Description, Concurrent: c.AllowConcurrent,
			Timeout: c.TimeoutSeconds, NotifyOnCompletion: c.NotifyOnCompletion, Graph: c.Graph,
		})
	}
	if !wire.ValidID(c.ID) || !wire.ValidID(in.Revision) {
		return nil, wire.FailKey("invalid", "err.localcmd.invalid_wire_req")
	}
	if c.Aliases == nil {
		c.Aliases = []string{}
	}
	return a.dispatchCommandChange(ctx, dispatch, "commands_patch", in.Operation, automation.CommandPatch{
		ID: c.ID, Revision: in.Revision, Name: &c.Name, Aliases: &c.Aliases, Description: &c.Description,
		Concurrent: &c.AllowConcurrent, Timeout: compactResult(c.TimeoutSeconds), NotifyOnCompletion: c.NotifyOnCompletion, Graph: c.Graph,
	})
}

func (a *App) deleteHumanCommand(ctx context.Context, dispatch humanDispatch, in commandDeleteInput) (any, error) {
	if !wire.ValidID(in.ID) || !wire.ValidID(in.Revision) {
		return nil, wire.FailKey("invalid", "err.localcmd.invalid_wire_req")
	}
	return a.dispatchCommandChange(ctx, dispatch, "commands_delete", in.Operation, automation.CommandVersion{ID: in.ID, Revision: in.Revision})
}

func (a *App) dispatchCommandChange(ctx context.Context, dispatch humanDispatch, name, id string, args any) (any, error) {
	response := dispatch(ctx, automation.Request{
		Version: automation.APIVersion, Node: a.Config.Get().NodeID, Operation: name, ID: id, Arguments: compactResult(args),
	})
	if response.Error != nil {
		return nil, response.Error
	}
	// Replayed operations have only a receipt. Never synthesize their revision
	// from a later snapshot of the same command.
	out := commandAcknowledgment{Receipt: response.Receipt}
	if out.Receipt == nil || json.Unmarshal(out.Receipt.Result, &out.CommandReference) != nil || out.ID == "" {
		return nil, i18n.Err("err.management.failed")
	}
	return out, nil
}
