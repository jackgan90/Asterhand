package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

// Management recording ownership comes from the private connection. A page
// supplied ID alone cannot poll or cancel another window's recording.
func (a *App) managementDesktop(ctx context.Context, action string, raw json.RawMessage) (any, error) {
	locale := a.requestLocale(nil)
	switch action {
	case "capture_get":
		return a.Input.CaptureStatus(), nil
	case "settings_get":
		return desktopView(a.Input.Status()).Localize(locale), nil
	}
	select {
	case a.desktopRequests <- struct{}{}:
		defer func() { <-a.desktopRequests }()
	default:
		return nil, i18n.Err("err.app.desktop_rate_limited")
	}
	decode := func(dst any) error { return decodeManagement(raw, dst) }
	switch action {
	case "shortcut_get":
		return a.shortcutStatus().Localize(locale), nil
	case "autostart_get":
		return a.autoStartStatus().Localize(locale), nil
	case "shortcut_save":
		return setDesktopToggle(a, ctx, locale, decode, a.shortcutSpec())
	case "autostart_save":
		return setDesktopToggle(a, ctx, locale, decode, a.autostartSpec())
	}
	session, _ := ctx.Value(managementSessionKey{}).(string)
	if session == "" && strings.HasPrefix(action, "record_") {
		return nil, i18n.Err("err.app.invalid_page_id")
	}
	return a.changeDesktop(ctx, action, locale, decode, session, time.Now().Add(30*time.Second))
}
