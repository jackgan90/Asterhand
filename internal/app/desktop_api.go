package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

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
		a.desktopShortcutAPI(w, r, reqLocale)
		return
	}
	if r.URL.Path == "/api/desktop/autostart" {
		a.desktopAutoStartAPI(w, r, reqLocale)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var result any
	var err error
	switch r.URL.Path {
	case "/api/desktop/settings":
		var change quickinput.Change
		if err = readDesktop(w, r, &change); err == nil {
			var st quickinput.Status
			st, err = a.Input.Apply(r.Context(), change)
			if err == nil {
				a.notifyRefresh()
				a.updateDesktopAppearance(st)
				outLocale := reqLocale
				if change.Locale != nil {
					outLocale = st.EffectiveLocale
				}
				result = desktopView(st).Localize(outLocale)
			}
		}
	case "/api/desktop/locale":
		var change quickinput.LocaleChange
		if err = readDesktop(w, r, &change); err == nil {
			var st quickinput.Status
			st, err = a.Input.SetLocale(r.Context(), change)
			if err == nil {
				a.notifyRefresh()
				a.updateDesktopAppearance(st)
				result = desktopView(st).Localize(st.EffectiveLocale)
			}
		}
	case "/api/desktop/check":
		var raw json.RawMessage
		if err = readDesktop(w, r, &raw); err == nil {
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
	case "/api/desktop/retry":
		var input struct{}
		if err = readDesktop(w, r, &input); err == nil {
			var st quickinput.Status
			st, err = a.Input.Retry()
			if err == nil {
				result = desktopView(st).Localize(reqLocale)
			}
		}
	case "/api/desktop/recording/start", "/api/desktop/recording/poll", "/api/desktop/recording/cancel":
		result, err = a.desktopRecordingAPI(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		a.sendDesktopError(w, reqLocale, err)
		return
	}
	send(w, http.StatusOK, result)
}

func (a *App) desktopRecordingAPI(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.URL.Path == "/api/desktop/recording/start" {
		var input struct {
			Page string `json:"page_id"`
		}
		if err := readDesktop(w, r, &input); err != nil {
			return nil, err
		}
		s, _ := a.authorize(r)
		if len(input.Page) < 8 || len(input.Page) > 100 {
			return nil, desktopErr(http.StatusBadRequest, "err.app.invalid_page_id")
		}
		return a.Input.StartRecording(s.csrf+":"+input.Page, s.expires)
	}
	var input struct {
		Page string `json:"page_id"`
		ID   string `json:"recording_id"`
	}
	if err := readDesktop(w, r, &input); err != nil {
		return nil, err
	}
	s, _ := a.authorize(r)
	return a.Input.Recording(input.ID, s.csrf+":"+input.Page, r.URL.Path == "/api/desktop/recording/cancel")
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
	if a.Stopping() || !spec.ready {
		sendErr(spec.stoppingErr())
		return
	}
	var req struct {
		Operation string `json:"operation_id"`
		Enabled   *bool  `json:"enabled"`
	}
	if err := readDesktop(w, r, &req); err != nil {
		sendErr(err)
		return
	}
	if req.Enabled == nil {
		sendErr(spec.invalidErr())
		return
	}
	authorize := func() error {
		if a.Stopping() {
			return spec.stoppingErr()
		}
		return nil
	}
	st, err := spec.set(r.Context(), req.Operation, *req.Enabled, authorize)
	if err != nil {
		sendErr(err)
		return
	}
	send(w, http.StatusOK, st.Localize(reqLocale))
}

func (a *App) desktopShortcutAPI(w http.ResponseWriter, r *http.Request, reqLocale string) {
	serveDesktopToggleAPI(a, w, r, reqLocale, desktopToggleHandler[launch.ShortcutStatus]{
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
	})
}

func (a *App) desktopAutoStartAPI(w http.ResponseWriter, r *http.Request, reqLocale string) {
	serveDesktopToggleAPI(a, w, r, reqLocale, desktopToggleHandler[launch.AutoStartStatus]{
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
	})
}

func (a *App) sendDesktopError(w http.ResponseWriter, reqLocale string, err error) {
	status := http.StatusServiceUnavailable
	var inputError *quickinput.Error
	var registrationError *quickinput.RegistrationError
	if errors.As(err, &inputError) {
		status = inputError.Status
	}
	if errors.As(err, &registrationError) && registrationError.Code == "conflict" {
		status = http.StatusConflict
	}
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
