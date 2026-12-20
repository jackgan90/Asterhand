package automation

import "github.com/jackgan90/Asterhand/internal/quickinput"

type SettingsPatch struct {
	Settings string              `json:"settings" enum:"node,desktop,capture" description:"One object per patch. For capture supply enabled, binding or hide_chat (no nulls), or reset=true alone."`
	Revision string              `json:"expected_revision"`
	Name     *string             `json:"name,omitempty"`
	Model    *string             `json:"model,omitempty"`
	Enabled  *bool               `json:"enabled,omitempty" description:"Enable the selected global shortcut. Disabling capture leaves the chat scissors available."`
	Binding  *quickinput.Binding `json:"binding,omitempty" description:"Shortcut on this node. Use ctrl or alt, optional shift and a key such as KeyS."`
	HideChat *bool               `json:"hide_chat,omitempty" nonnull:"true" description:"Capture only. Temporarily hide this node's chat window while selecting a screen region."`
	Theme    *string             `json:"theme_id,omitempty"`
	Locale   *string             `json:"locale,omitempty"`
	Reset    bool                `json:"reset,omitempty"`
}

type ModelSelect struct {
	Model    string `json:"model"`
	Revision string `json:"expected_revision"`
}
type HotkeyCheck struct {
	Action  OptionalString     `json:"action,omitempty,omitzero" enum:"quick_input,capture" description:"Defaults to quick_input. Check capture for the screen capture shortcut."`
	Binding quickinput.Binding `json:"binding"`
}

func (h HotkeyCheck) TargetAction() string {
	if !h.Action.Set {
		return "quick_input"
	}
	return h.Action.Value
}

type DesktopShortcut struct {
	Enabled bool `json:"enabled" description:"Show (true) or remove (false) this node's desktop icon"`
}
type AutoStart struct {
	Enabled bool `json:"enabled" description:"Enable (true) or disable (false) automatic startup when signing in to this user account"`
}
