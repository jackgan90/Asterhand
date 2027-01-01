package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func desktopErr(status int, key string) *quickinput.Error {
	return &quickinput.Error{Status: status, Message: i18n.T(i18n.Effective(), key), Key: key}
}

// This router inherits local Host, session, Origin and CSRF checks. It never
// routes through general node settings or peer metadata.
func (a *App) desktopAPI(w http.ResponseWriter, r *http.Request) {
	reqLocale := a.requestLocale(r)
	if r.URL.Path == "/api/desktop/capture" && r.Method == http.MethodGet {
		send(w, http.StatusOK, a.Input.CaptureStatus())
		return
	}
	if r.URL.Path == "/api/desktop/settings" && r.Method == http.MethodGet {
		send(w, http.StatusOK, desktopView(a.Input.Status()).Localize(reqLocale))
		return
	}
	select {
	case a.desktopRequests <- struct{}{}:
		defer func() { <-a.desktopRequests }()
	default:
		a.fail(w, r, http.StatusTooManyRequests, i18n.Err("err.app.desktop_rate_limited"))
		return
	}
	if r.URL.Path == "/api/desktop/shortcut" {
		serveDesktopToggleAPI(a, w, r, reqLocale, a.shortcutSpec())
		return
	}
	if r.URL.Path == "/api/desktop/autostart" {
		serveDesktopToggleAPI(a, w, r, reqLocale, a.autostartSpec())
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	action, ok := desktopPosts[r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s, _ := a.authorize(r)
	result, err := a.changeDesktop(r.Context(), action, reqLocale, func(dst any) error { return readDesktop(w, r, dst) }, s.csrf, s.expires)
	if err != nil {
		a.sendDesktopError(w, reqLocale, err)
		return
	}
	send(w, http.StatusOK, result)
}

var desktopPosts = map[string]string{
	"/api/desktop/settings":         "settings_save",
	"/api/desktop/check":            "hotkey_check",
	"/api/desktop/locale":           "locale_save",
	"/api/desktop/retry":            "retry",
	"/api/desktop/recording/start":  "record_start",
	"/api/desktop/recording/poll":   "record_poll",
	"/api/desktop/recording/cancel": "record_cancel",
}

func (a *App) changeDesktop(ctx context.Context, action, reqLocale string, decode func(any) error, owner string, expires time.Time) (any, error) {
	var result any
	var err error
	switch action {
	case "settings_save":
		var change quickinput.Change
		if err = decode(&change); err == nil {
			var st quickinput.Status
			st, err = a.Input.Apply(ctx, change)
			if err == nil {
				a.notifyRefresh("settings")
				a.updateDesktopAppearance(st)
				outLocale := reqLocale
				if change.Locale != nil {
					outLocale = st.EffectiveLocale
				}
				result = desktopView(st).Localize(outLocale)
			}
		}
	case "locale_save":
		var change quickinput.LocaleChange
		if err = decode(&change); err == nil {
			var st quickinput.Status
			st, err = a.Input.SetLocale(ctx, change)
			if err == nil {
				a.notifyRefresh("settings")
				a.updateDesktopAppearance(st)
				result = desktopView(st).Localize(st.EffectiveLocale)
			}
		}
	case "hotkey_check":
		var raw json.RawMessage
		if err = decode(&raw); err == nil {
			input, decodeErr := automation.Decode[automation.HotkeyCheck](raw)
			if decodeErr != nil {
				err = desktopErr(http.StatusBadRequest, "err.quickinput.hotkey_action")
				break
			}
			err = a.Input.CheckHotkey(input.TargetAction(), input.Binding)
			if input.TargetAction() == "capture" {
				result = a.Input.CaptureStatus()
			} else {
				result = desktopView(a.Input.Status()).Localize(reqLocale)
			}
		}
	case "retry":
		var input struct{}
		if err = decode(&input); err == nil {
			var st quickinput.Status
			st, err = a.Input.Retry()
			if err == nil {
				result = desktopView(st).Localize(reqLocale)
			}
		}
	case "record_start", "record_poll", "record_cancel":
		result, err = a.desktopRecording(action, decode, owner, expires)
	default:
		return nil, i18n.Err("err.management.protocol")
	}
	return result, err
}

func (a *App) desktopRecording(action string, decode func(any) error, owner string, expires time.Time) (any, error) {
	if action == "record_start" {
		var input struct {
			Page string `json:"page_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if len(input.Page) < 8 || len(input.Page) > 100 {
			return nil, desktopErr(http.StatusBadRequest, "err.app.invalid_page_id")
		}
		return a.Input.StartRecording(owner+":"+input.Page, expires)
	}
	var input struct {
		Page string `json:"page_id"`
		ID   string `json:"recording_id"`
	}
	if err := decode(&input); err != nil {
		return nil, err
	}
	return a.Input.Recording(input.ID, owner+":"+input.Page, action == "record_cancel")
}

type localizableStatus[S any] interface {
	Localize(locale string) S
}

type desktopToggleHandler[S localizableStatus[S]] struct {
	field       string
	ready       bool
	status      func() S
	set         func(ctx context.Context, opID string, enabled bool, authorize func() error) (S, error)
	stoppingErr func() error
	invalidErr  func() error
	errStatus   func(error) (int, bool)
}

func serveDesktopToggleAPI[S localizableStatus[S]](a *App, w http.ResponseWriter, r *http.Request, reqLocale string, spec desktopToggleHandler[S]) {
	if r.Method == http.MethodGet {
		send(w, http.StatusOK, spec.status().Localize(reqLocale))
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sendErr := func(err error) {
		status := http.StatusServiceUnavailable
		var inputError *quickinput.Error
		if s, ok := spec.errStatus(err); ok {
			status = s
		} else if errors.As(err, &inputError) {
			status = inputError.Status
		}
		payload := errorPayload(reqLocale, err)
		payload[spec.field] = spec.status().Localize(reqLocale)
		send(w, status, payload)
	}
	out, err := setDesktopToggle(a, r.Context(), reqLocale, func(dst any) error { return readDesktop(w, r, dst) }, spec)
	if err != nil {
		sendErr(err)
		return
	}
	send(w, http.StatusOK, out)
}

func setDesktopToggle[S localizableStatus[S]](a *App, ctx context.Context, reqLocale string, decode func(any) error, spec desktopToggleHandler[S]) (any, error) {
	if a.Stopping() || !spec.ready {
		return nil, spec.stoppingErr()
	}
	var req struct {
		Operation string `json:"operation_id"`
		Enabled   *bool  `json:"enabled"`
	}
	if err := decode(&req); err != nil {
		return nil, err
	}
	if req.Enabled == nil {
		return nil, spec.invalidErr()
	}
	authorize := func() error {
		if a.Stopping() {
			return spec.stoppingErr()
		}
		return nil
	}
	st, err := spec.set(ctx, req.Operation, *req.Enabled, authorize)
	if err != nil {
		return nil, err
	}
	a.notifyRefresh("settings")
	return st.Localize(reqLocale), nil
}

func (a *App) shortcutSpec() desktopToggleHandler[launch.ShortcutStatus] {
	return desktopToggleHandler[launch.ShortcutStatus]{
		field:  "shortcut",
		ready:  a.Shortcut != nil,
		status: a.shortcutStatus,
		set: func(ctx context.Context, opID string, enabled bool, authorize func() error) (launch.ShortcutStatus, error) {
			return a.Shortcut.Set(ctx, launch.ShortcutChange{Operation: opID, Enabled: enabled, Authorize: authorize})
		},
		stoppingErr: func() error {
			return launch.NewShortcutError(http.StatusServiceUnavailable, "node_stopping", "err.app.node_stopping", nil)
		},
		invalidErr: func() error {
			return launch.NewShortcutError(http.StatusBadRequest, "invalid_parameters", "err.launch.autostart_invalid_enabled", nil)
		},
		errStatus: func(err error) (int, bool) {
			var se *launch.ShortcutError
			if errors.As(err, &se) {
				return se.Status, true
			}
			return 0, false
		},
	}
}

func (a *App) autostartSpec() desktopToggleHandler[launch.AutoStartStatus] {
	return desktopToggleHandler[launch.AutoStartStatus]{
		field:  "autostart",
		ready:  a.AutoStart != nil,
		status: a.autoStartStatus,
		set: func(ctx context.Context, opID string, enabled bool, authorize func() error) (launch.AutoStartStatus, error) {
			return a.AutoStart.Set(ctx, launch.AutoStartChange{Operation: opID, Enabled: enabled, Authorize: authorize})
		},
		stoppingErr: func() error {
			return launch.NewAutoStartError(http.StatusServiceUnavailable, "node_stopping", "err.app.node_stopping", nil)
		},
		invalidErr: func() error {
			return launch.NewAutoStartError(http.StatusBadRequest, "invalid_parameters", "err.launch.autostart_invalid_enabled", nil)
		},
		errStatus: func(err error) (int, bool) {
			var ae *launch.AutoStartError
			if errors.As(err, &ae) {
				return ae.Status, true
			}
			return 0, false
		},
	}
}

func desktopErrorStatus(err error) int {
	status := http.StatusServiceUnavailable
	var inputError *quickinput.Error
	var registrationError *quickinput.RegistrationError
	if errors.As(err, &inputError) {
		status = inputError.Status
	}
	if errors.As(err, &registrationError) && registrationError.Code == "conflict" {
		status = http.StatusConflict
	}
	return status
}

func (a *App) sendDesktopError(w http.ResponseWriter, reqLocale string, err error) {
	status := desktopErrorStatus(err)
	payload := errorPayload(reqLocale, err)
	payload["desktop"] = desktopView(a.Input.Status()).Localize(reqLocale)
	send(w, status, payload)
}

func readDesktop(w http.ResponseWriter, r *http.Request, value any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return &quickinput.Error{Status: http.StatusBadRequest, Message: err.Error()}
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return desktopErr(http.StatusBadRequest, "err.http.extra_body")
	}
	return nil
}
