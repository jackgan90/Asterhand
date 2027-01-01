package app

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func nodeSettingsRevision(c config.Config) string {
	return operations.Hash([]any{c.Name, c.NameDefault, c.LLM, c.AgentRuntime, c.Endpoint, c.PeerListen})
}
func nodeSettingsView(c config.Config) map[string]any {
	return map[string]any{"revision": nodeSettingsRevision(c), "name": c.Name, "name_default": c.NameDefault, "provider": c.LLM.Provider, "model": c.LLM.Model}
}

func desktopView(st quickinput.Status) quickinput.Status { st.Desired.Publication = nil; return st }
func desktopError(err error) error {
	if err == nil {
		return nil
	}
	e := automation.PublicError(err)
	var q *quickinput.Error
	if errors.As(err, &q) {
		switch q.Status {
		case http.StatusBadRequest:
			e.Code = "invalid_parameters"
		case http.StatusConflict:
			e.Code = "conflict"
		case http.StatusServiceUnavailable:
			e.Code = "desktop_unavailable"
		}
	}
	var registration *quickinput.RegistrationError
	if errors.As(err, &registration) {
		e.Code = registration.Code
		if e.Code == "unavailable" {
			e.Code = "desktop_unavailable"
		}
	}
	return e
}

func (a *App) registerAutomationSettings(r *automation.Registry) {
	nodeAccess := func(p automation.Principal, v automation.Empty) error { return p.Require("node", r.Node) }
	nodeSettings := nodeSettingsResultSchema()
	desktop, capture := automation.Schema[quickinput.Status](), automation.Schema[quickinput.CaptureStatus]()
	automation.Register(r, automation.Definition{Name: "settings_get", Description: "Read node, desktop input, screen capture preferences and shortcut status, desktop icon, and login auto-start settings. No credentials, trust settings or screen contents.", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: settingsGetResultSchema()}, nil, nodeAccess,
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			return automation.Outcome{Data: map[string]any{
				"node":             nodeSettingsView(a.Config.Get()),
				"desktop":          desktopView(a.Input.Status()),
				"capture":          a.Input.CaptureStatus(),
				"desktop_shortcut": a.shortcutStatus().Localize(i18n.Effective()),
				"auto_start":       a.autoStartStatus().Localize(i18n.Effective()),
				"notifications":    a.notificationStatus(),
			}}, nil
		})
	automation.Register(r, automation.Definition{Name: "settings_patch", Description: "Atomically update node, desktop or capture settings. Use the selected object's revision from settings_get (capture.desired.revision for screen capture). Changes never capture the screen.", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNode, DataSchema: map[string]any{"anyOf": []any{nodeSettings, desktop, capture}}, Reconciler: a.reconcileSettingsPatch}, func(v automation.SettingsPatch) string { return r.Node }, func(p automation.Principal, v automation.SettingsPatch) error { return p.Require("node", r.Node) }, a.automationSettingsPatch)
	automation.Register(r, automation.Definition{Name: "settings_desktop_shortcut", Description: "Create or remove this installed node's desktop shortcut icon on the current user's desktop", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNode, DataSchema: automation.Schema[launch.ShortcutStatus](), Reconciler: a.reconcileDesktopShortcut}, func(v automation.DesktopShortcut) string { return r.Node }, func(p automation.Principal, v automation.DesktopShortcut) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.DesktopShortcut) (automation.Outcome, error) {
			return a.automationDesktopShortcut(ctx, r, call, v)
		})
	automation.Register(r, automation.Definition{Name: "settings_auto_start", Description: "Enable or disable automatic startup at user sign-in for this installed node", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNode, DataSchema: automation.Schema[launch.AutoStartStatus](), Reconciler: a.reconcileAutoStart}, func(v automation.AutoStart) string { return r.Node }, func(p automation.Principal, v automation.AutoStart) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.AutoStart) (automation.Outcome, error) {
			return a.automationAutoStart(ctx, r, call, v)
		})
	automation.Register(r, automation.Definition{Name: "settings_check_hotkey", Description: "Check shortcut availability for quick_input (default) or capture without saving or launching either action", Role: "edit", Write: true, ScopeFamily: automation.ScopeNode, DataSchema: map[string]any{"anyOf": []any{desktop, capture}}}, func(v automation.HotkeyCheck) string { return r.Node }, func(p automation.Principal, v automation.HotkeyCheck) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.HotkeyCheck) (automation.Outcome, error) {
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			err := a.Input.CheckHotkey(v.TargetAction(), v.Binding)
			var result any = desktopView(a.Input.Status())
			if v.TargetAction() == "capture" {
				result = a.Input.CaptureStatus()
			}
			return automation.Outcome{Data: result, Summary: map[string]bool{"available": err == nil}, Accepted: err == nil}, desktopError(err)
		})
	automation.Register(r, automation.Definition{Name: "desktop_retry", Description: "Explicitly retry the existing host and hotkey recovery, preserving saved settings and disabled state", Role: "edit", Write: true, Control: true, ScopeFamily: automation.ScopeNode, DataSchema: desktop}, func(v automation.Empty) string { return r.Node }, nodeAccess,
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			st, err := a.Input.Retry()
			return automation.Outcome{Data: desktopView(st), Summary: map[string]string{"registration": st.Registration, "surface": st.Surface}, Accepted: err == nil}, desktopError(err)
		})
	automation.Register(r, automation.Definition{Name: "models_list", Description: "List models supported by the current provider and indicate whether its existing credential is configured", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: resultObject("selected revision", "configured", "", map[string]any{"provider": schemaObject()})}, nil, nodeAccess,
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			c := a.Config.Get()
			provider, err := llm.Resolve(c.LLM.Provider)
			if err != nil {
				return automation.Outcome{}, err
			}
			_, credentialErr := a.Config.Key()
			return automation.Outcome{Data: map[string]any{"provider": provider.Describe(), "configured": credentialErr == nil, "selected": c.LLM.Model, "revision": nodeSettingsRevision(c)}}, nil
		})
	automation.Register(r, automation.Definition{Name: "models_select", Description: "Select a supported model using the already configured provider credential", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNode, DataSchema: nodeSettings}, func(v automation.ModelSelect) string { return r.Node }, func(p automation.Principal, v automation.ModelSelect) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.ModelSelect) (automation.Outcome, error) {
			return a.automationSettingsPatch(ctx, call, automation.SettingsPatch{Settings: "node", Revision: v.Revision, Model: &v.Model})
		})
}

func (a *App) automationSettingsPatch(ctx context.Context, call automation.Call, v automation.SettingsPatch) (automation.Outcome, error) {
	if v.Settings == "capture" {
		if v.Name != nil || v.Model != nil || v.Theme != nil || v.Locale != nil {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Use only capture fields in a capture patch")
		}
		if err := call.Check(); err != nil {
			return automation.Outcome{}, err
		}
		st, committed, err := a.Input.ApplyCapture(ctx, quickinput.CaptureChange{
			Revision: v.Revision, Enabled: v.Enabled, Binding: v.Binding, HideChat: v.HideChat, Reset: v.Reset,
			Identity: &call.Identity, Authorize: call.Check,
		})
		return automation.Outcome{Data: st, Summary: map[string]string{"revision": st.Desired.Revision}, Accepted: committed, Unknown: committed && err != nil}, desktopError(err)
	}
	if v.HideChat != nil {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "hide_chat belongs to capture settings")
	}
	if v.Settings == "desktop" {
		if v.Name != nil || v.Model != nil {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Node and desktop fields must be separate patches")
		}
		return a.automationDesktopPatch(ctx, call, v)
	}
	if v.Settings != "node" || v.Enabled != nil || v.Binding != nil || v.Theme != nil || v.Locale != nil || v.Reset {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Select node, desktop or capture and supply only that object's fields")
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	before := a.Config.Get()
	c := before
	if nodeSettingsRevision(c) != v.Revision {
		return automation.Outcome{}, automation.Fail("conflict", "Node settings revision changed")
	}
	if v.Name != nil {
		if err := validateNodeName(*v.Name); err != nil {
			return automation.Outcome{}, err
		}
		c.Name, c.NameDefault = *v.Name, false
	}
	if v.Model != nil && *v.Model != before.LLM.Model {
		if _, err := a.Config.Key(); err != nil {
			return automation.Outcome{}, automation.Fail("not_configured", "Configure the provider credential in the human settings first")
		}
		c.LLM.Model = *v.Model
	}
	if err := executor.ValidateSelection(c); err != nil {
		return automation.Outcome{}, err
	}
	release, err := a.settingsAdmissionLocked(ctx, before, c, false)
	if err != nil {
		return automation.Outcome{}, err
	}
	defer release()
	if err = call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	changed := executor.ExecutionIdentity(before) != executor.ExecutionIdentity(c)
	current, published, err := a.commitNodeConfigPatch(nodeConfigPatch{
		Name:              c.Name,
		NameDefault:       c.NameDefault,
		LLM:               c.LLM,
		AgentRuntime:      c.AgentRuntime,
		Configured:        c.Configured,
		DiagnosticChanged: changed,
		Identity:          &call.Identity,
	})
	if published {
		a.notifyNodeSettings(before.LLM, current.LLM)
	}
	return automation.Outcome{Data: nodeSettingsView(current), Summary: map[string]string{"revision": current.Revision}, Accepted: published, Unknown: published && err != nil}, err
}

func (a *App) automationDesktopPatch(ctx context.Context, call automation.Call, v automation.SettingsPatch) (automation.Outcome, error) {
	before := a.Input.Status().Desired
	if v.Revision != before.Revision {
		return automation.Outcome{}, automation.Fail("conflict", "Desktop settings revision changed")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	var st quickinput.Status
	var err error
	if v.Locale != nil && v.Enabled == nil && v.Binding == nil && v.Theme == nil && !v.Reset {
		st, err = a.Input.LocaleOperation(ctx, quickinput.LocaleChange{Operation: call.Identity.NativeID(), Revision: v.Revision, Locale: *v.Locale}, call.Identity)
	} else {
		change := quickinput.Change{Operation: call.Identity.NativeID(), Revision: v.Revision, Enabled: before.Enabled, Binding: before.Binding, Theme: before.Theme, Locale: v.Locale, Reset: v.Reset}
		if v.Enabled != nil {
			change.Enabled = *v.Enabled
		}
		if v.Binding != nil {
			change.Binding = *v.Binding
		}
		if v.Theme != nil {
			change.Theme = *v.Theme
		}
		st, err = a.Input.ApplyOperation(ctx, change, call.Identity)
	}
	published := st.Desired.Publication != nil && st.Desired.Publication.Identity == call.Identity
	if err == nil || published {
		a.notifyRefresh("settings")
		a.updateDesktopAppearance(st)
	}
	return automation.Outcome{Data: desktopView(st), Summary: map[string]string{"revision": st.Desired.Revision}, Accepted: published || err == nil, Unknown: published && err != nil}, desktopError(err)
}

func (a *App) automationDesktopShortcut(ctx context.Context, r *automation.Registry, call automation.Call, v automation.DesktopShortcut) (automation.Outcome, error) {
	if a.Stopping() || a.Shortcut == nil {
		return automation.Outcome{}, shortcutAutomationError(launch.NewShortcutError(http.StatusServiceUnavailable, "desktop_unavailable", "err.app.node_stopping", nil))
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	state := operations.State{
		Identity: call.Identity,
		Instance: r.Instance,
		Updated:  r.Now().UnixMilli(),
		Data:     compactResult(map[string]bool{"enabled": v.Enabled}),
	}
	if err := a.Store.SaveAutomationState(state); err != nil {
		return automation.Outcome{}, err
	}
	st, err := a.Shortcut.Set(ctx, launch.ShortcutChange{Operation: call.Identity.NativeID(), Enabled: v.Enabled})
	if err == nil || isDefinitiveShortcutRejection(err) {
		state.Complete = true
		state.Updated = r.Now().UnixMilli()
		_ = a.Store.SaveAutomationState(state)
	}
	if err == nil {
		a.notifyRefresh("settings")
	}
	st = st.Localize(i18n.Effective())
	return automation.Outcome{
		Data:     st,
		Summary:  map[string]bool{"enabled": st.Enabled, "conflict": st.Conflict},
		Accepted: err == nil,
	}, shortcutAutomationError(err)
}

func isDefinitiveShortcutRejection(err error) bool {
	var se *launch.ShortcutError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Code {
	case "unsupported", "not_installed", "conflict", "invalid_parameters", "desktop_unavailable", "busy":
		return true
	default:
		return false
	}
}

func shortcutAutomationError(err error) error {
	if err == nil {
		return nil
	}
	e := automation.PublicError(err)
	var se *launch.ShortcutError
	if errors.As(err, &se) && se.Code != "" {
		e.Code = se.Code
	}
	return e
}

func (a *App) automationAutoStart(ctx context.Context, r *automation.Registry, call automation.Call, v automation.AutoStart) (automation.Outcome, error) {
	if a.Stopping() || a.AutoStart == nil {
		return automation.Outcome{}, autoStartAutomationError(launch.NewAutoStartError(http.StatusServiceUnavailable, "startup_unavailable", "err.app.node_stopping", nil))
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	data := map[string]any{"enabled": v.Enabled, "phase": "started"}
	state := operations.State{
		Identity: call.Identity,
		Instance: r.Instance,
		Updated:  r.Now().UnixMilli(),
		Data:     compactResult(data),
	}
	if err := a.Store.SaveAutomationState(state); err != nil {
		return automation.Outcome{}, err
	}
	authorize := func() error {
		if err := call.Check(); err != nil {
			return err
		}
		if a.Stopping() {
			return launch.NewAutoStartError(http.StatusServiceUnavailable, "startup_unavailable", "err.app.node_stopping", nil)
		}
		return nil
	}
	st, err := a.AutoStart.Set(ctx, launch.AutoStartChange{Operation: call.Identity.NativeID(), Enabled: v.Enabled, Authorize: authorize})
	unknown := false
	switch {
	case err == nil:
		data["phase"] = "applied"
		state.Complete = true
	case isDefinitiveAutoStartRejection(err):
		data["phase"] = "rejected"
		if pub, ok := autoStartAutomationError(err).(*automation.Error); ok && pub != nil && pub.Code != "" {
			data["code"] = pub.Code
		}
		state.Complete = true
	default:
		data["phase"] = "partial"
		unknown = true
	}
	state.Updated = r.Now().UnixMilli()
	state.Data = compactResult(data)
	_ = a.Store.SaveAutomationState(state)
	if err == nil {
		a.notifyRefresh("settings")
	}
	st = st.Localize(i18n.Effective())
	return automation.Outcome{
		Data:     st,
		Summary:  map[string]bool{"enabled": st.Enabled, "conflict": st.Conflict, "disabled_by_os": st.DisabledByOS},
		Accepted: err == nil,
		Unknown:  unknown,
	}, autoStartAutomationError(err)
}

func isDefinitiveAutoStartRejection(err error) bool {
	var autoErr *automation.Error
	if errors.As(err, &autoErr) {
		return true
	}
	var ae *launch.AutoStartError
	if !errors.As(err, &ae) || ae.Partial {
		return false
	}
	switch ae.Code {
	case "unsupported", "not_installed", "conflict", "invalid_parameters", "startup_unavailable", "busy", "io_error":
		return true
	default:
		return false
	}
}

func autoStartAutomationError(err error) error {
	if err == nil {
		return nil
	}
	e := automation.PublicError(err)
	var ae *launch.AutoStartError
	if errors.As(err, &ae) && ae.Code != "" {
		e.Code = ae.Code
	}
	return e
}
