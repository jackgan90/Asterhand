package app

import (
	"context"
	"encoding/json"
	"runtime"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

func (a *App) registerAutomationDiagnostics(r *automation.Registry) {
	type inspect struct {
		ID string `json:"operation_id,omitempty"`
	}
	diagSchema := resultObject("state operation_id message_key outcome", "", "", nil)
	automation.Register(r, automation.Definition{Name: "diagnostics_inspect", Description: "Read current model readiness or the original diagnostic result without a model call", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: diagSchema}, nil, func(p automation.Principal, v inspect) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v inspect) (automation.Outcome, error) {
			if v.ID == "" {
				data := a.probeSnapshot("en-US")
				delete(data, "error")
				delete(data, "message_args")
				return automation.Outcome{Data: data}, nil
			}
			receipt, err := a.Store.Lookup(call.Principal.ID, r.Node, v.ID)
			if err != nil {
				return automation.Outcome{}, err
			}
			if receipt.Name != "diagnostics_run" {
				return automation.Outcome{}, automation.Fail("invalid_parameters", "This identity is not a diagnostic")
			}
			state, err := a.Store.AutomationState(receipt.Identity)
			if err != nil {
				return automation.Outcome{}, err
			}
			var data map[string]any
			if err = json.Unmarshal(state.Data, &data); err != nil {
				return automation.Outcome{}, err
			}
			if state.Instance != r.Instance && !state.Complete {
				data = map[string]any{"state": "interrupted", "outcome": "unknown"}
			}
			data["operation_id"] = v.ID
			return automation.Outcome{Data: data}, nil
		})
	automation.Register(r, automation.Definition{Name: "diagnostics_run", Description: "Explicitly run the existing model/tool diagnostic; consumes API quota", Role: "execute", Write: true, ScopeFamily: automation.ScopeNode, DataSchema: diagSchema, Reconciler: a.reconcileAutomationStateOp}, func(v automation.Empty) string { return r.Node }, func(p automation.Principal, v automation.Empty) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			err := a.startProbe(&call.Identity, call.Check)
			ref := map[string]string{"operation_id": call.Identity.ID, "state": "running"}
			return automation.Outcome{Data: ref, Summary: ref, Accepted: err == nil}, err
		})
	automation.Register(r, automation.Definition{
		Name: "desktop_open", Description: "Open command settings or logs on the local desktop",
		Role: "execute", Write: true, ScopeFamily: automation.ScopeCommands, DataSchema: resultObject("view command_id", "", "", nil),
	}, func(v automation.DesktopOpen) string { return v.Command },
		func(p automation.Principal, v automation.DesktopOpen) error { return p.Require("commands", v.Command) },
		func(ctx context.Context, call automation.Call, v automation.DesktopOpen) (automation.Outcome, error) {
			if runtime.GOOS != "windows" || a.Management == nil || a.Address() == "" || a.Input == nil || !a.Input.Status().Supported {
				return automation.Outcome{}, automation.Fail("desktop_unavailable", i18n.T(a.requestLocale(nil), "err.quickinput.no_interactive_desktop"))
			}
			if v.View != "settings" && v.View != "logs" {
				return automation.Outcome{}, automation.Fail("invalid_parameters", i18n.T(a.requestLocale(nil), "err.management.invalid_desktop_view"))
			}
			if _, err := a.Commands.Get(v.Command); err != nil {
				return automation.Outcome{}, commandError(err)
			}
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			reply := a.commandCall(ctx, commandswire.Request{Action: v.View, ID: v.Command})
			if reply.Error != nil {
				return automation.Outcome{Unknown: true}, commandError(reply.Error)
			}
			ref := map[string]string{"view": v.View, "command_id": v.Command}
			return automation.Outcome{Data: ref, Summary: ref, Accepted: true}, nil
		})
}
