package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/management"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/quickinput"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) prepareManagement() {
	instance, _ := devnodes.Current()
	if instance.Headless {
		return
	}
	a.Management = management.New(management.Options{
		Home: a.Config.Home, Instance: instance.Name, ProtectedRoots: devnodes.ProtectedRoots(),
		ScriptPath: a.validatePickedScript, Connect: a.connectManagement,
	})
}

func (a *App) updateManagementAppearance(st quickinput.Status) {
	if a.Management == nil {
		return
	}
	cfg := a.Config.Get()
	name := cfg.Name
	if cfg.NameDefault {
		name = ""
	}
	a.Management.Update(st.Desired.Theme, st.EffectiveLocale, name)
}

// OpenManagement is the local equivalent of an ordinary launcher activation.
// An empty target focuses the existing view without replacing an active draft.
func (a *App) OpenManagement() error {
	return a.openManagement(activation.Target{})
}

func (a *App) openManagement(target activation.Target) error {
	if a.Stopping() {
		return i18n.Err("err.app.node_stopping")
	}
	if a.Management == nil || a.Address() == "" {
		return management.ErrDesktopUnavailable
	}
	return a.Management.Open(target)
}

func (a *App) listenManagement() error {
	if a.Management == nil {
		return nil
	}
	listener, err := activation.Listen(a.Config.Home, a.openManagement)
	if errors.Is(err, activation.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return i18n.Wrap("err.management.activation", nil, err)
	}
	a.activation = listener
	return nil
}

func decodeManagement(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	raw = bytes.TrimSpace(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) == 0 || raw[0] != '{' || dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return i18n.Err("err.management.protocol")
	}
	return nil
}

// The registry fixes the operation vocabulary. No URL, cookie, method or
// caller-provided subject is dispatched through the host.
func (a *App) managementRequest(ctx context.Context, m ipc.Message) (any, error) {
	if err := ipc.Validate(m, ipc.FromHost); err != nil || m.Type != ipc.Request {
		if errors.Is(err, ipc.ErrTooLarge) {
			return nil, i18n.Err("web.management.too_large")
		}
		return nil, i18n.Err("err.management.protocol")
	}
	if a.Stopping() {
		return nil, i18n.Err("err.app.node_stopping")
	}
	area, action, _ := strings.Cut(m.Op, ".")
	switch area {
	case "node", "peers", "network", "group", "shell":
		return a.managementNodes(ctx, m)
	case "settings", "diagnostics", "workspace", "harnesses":
		return a.managementSettings(ctx, m)
	case "desktop":
		return a.managementDesktop(ctx, action, m.Payload)
	case "roles":
		return a.managementRoles(ctx, action, m.Payload)
	case "commands":
		return a.managementCommands(ctx, m)
	case "workers":
		return a.managementWorkers(ctx, m)
	case "automation":
		return a.automationHumanCallCore(ctx, m.Payload, automation.ManagementActor)
	}
	// Native file inputs are staged only by the ordinary user's host.
	return nil, i18n.Err("err.management.protocol")
}

func (a *App) managementFailure(m ipc.Message, err error) map[string]any {
	locale := a.requestLocale(nil)
	area, action, _ := strings.Cut(m.Op, ".")
	out := errorPayload(locale, err)
	if key, _, ok := i18n.ErrorDetails(err); !ok || key == "" {
		out = errorPayload(locale, i18n.Err("err.management.failed"))
	}
	var confirmation *harnesses.WorkerConfirmation
	var rejection *automation.Error
	var public *conversation.Error
	var files *workspace.Error
	status := http.StatusBadRequest
	if area == "roles" {
		status, out = roleFailure(locale, err)
	} else if errors.As(err, &confirmation) {
		status = http.StatusConflict
		out["code"] = "dev_worker_confirmation_required"
		out["nodes"] = confirmation.Nodes
	} else if errors.As(err, &rejection) {
		if i18n.HasKey(rejection.MessageKey) {
			out = errorPayload(locale, i18n.ErrArgs(rejection.MessageKey, rejection.Args))
		}
		out["code"] = rejection.Code
		if rejection.Code == "conflict" || rejection.Code == "revision_conflict" {
			status = http.StatusConflict
		}
	} else if errors.As(err, &public) || errors.As(err, &files) {
		status, out = publicFailure(out, status, err)
	}
	if area == "desktop" {
		status = desktopErrorStatus(err)
		switch {
		case strings.HasPrefix(action, "shortcut_"):
			if s, ok := a.shortcutSpec().errStatus(err); ok {
				status = s
			}
			out["shortcut"] = a.shortcutStatus().Localize(locale)
		case strings.HasPrefix(action, "autostart_"):
			if s, ok := a.autostartSpec().errStatus(err); ok {
				status = s
			}
			out["autostart"] = a.autoStartStatus().Localize(locale)
		default:
			out["desktop"] = desktopView(a.Input.Status()).Localize(locale)
		}
	}
	out["status"] = status
	out["error_key"] = out["message_key"]
	if args, ok := out["message_args"]; ok {
		out["error_args"] = args
	}
	return out
}
