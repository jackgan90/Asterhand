package managementipc

import "encoding/json"

// Chrome is expressed in device-independent pixels, not native window handles.
type Chrome struct {
	ControlsPosition  string `json:"controls_position"`
	TitlebarInsetLeft int    `json:"titlebar_inset_left"`
}

type AppearanceInfo struct {
	Name   string `json:"name"` // Empty selects the localized default node name.
	Theme  string `json:"theme"`
	Locale string `json:"locale"`
}

// PageInfo is the public part of initialize. Only this subset reaches the page.
type PageInfo struct {
	AppearanceInfo
	Version         string   `json:"version"`
	WebView2Version string   `json:"webview2_version,omitempty"`
	Source          string   `json:"source"`
	Instance        string   `json:"instance,omitempty"`
	Platform        string   `json:"platform"`
	Chrome          Chrome   `json:"chrome"`
	Capabilities    []string `json:"capabilities"`
	Layout          Layout   `json:"layout"`
}

type Initialization struct {
	PageInfo
	Home           string    `json:"home"`
	ProtectedRoots []string  `json:"protected_roots"`
	Placement      Placement `json:"placement"`
}

// Layout is the user's preference in DIP. Temporary focus mode and the
// automatically collapsed navigation never overwrite the preference.
type Layout struct {
	Expanded bool `json:"expanded"`
	Nodes    int  `json:"nodes"`
	Commands int  `json:"commands"`
	Workers  int  `json:"workers"`
}

func (v Layout) Valid() bool {
	return v.Nodes >= 220 && v.Nodes <= 340 && v.Commands >= 194 && v.Commands <= 360 &&
		v.Workers >= 270 && v.Workers <= 300
}

// Placement is the restore rectangle in DIP relative to Monitor's work area.
type Placement struct {
	Monitor   string `json:"monitor"`
	X         int32  `json:"x"`
	Y         int32  `json:"y"`
	Width     int32  `json:"width"`
	Height    int32  `json:"height"`
	Maximized bool   `json:"maximized"`
	Layout    Layout `json:"layout"`
}

type WindowCommand struct {
	Action    string     `json:"action"`
	Placement *Placement `json:"placement,omitempty"`
	Layout    *Layout    `json:"layout,omitempty"`
}

type Decision struct {
	Allow bool `json:"allow"`
}

// FileItem never contains a filesystem path. The ordinary-user process owns
// the local selection. The node grants an opaque reference per item.
type FileItem struct {
	RefID     string `json:"ref_id,omitempty"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory"`
}

type Selection struct {
	Script    bool       `json:"script,omitempty"`
	Path      string     `json:"path,omitempty"`
	Cancelled bool       `json:"cancelled,omitempty"`
	Items     []FileItem `json:"items,omitempty"`
	DropRefID string     `json:"drop_ref_id,omitempty"`
	ErrorKey  string     `json:"error_key,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// Body encodes typed protocol payloads containing only JSON primitives.
func Body[T PageInfo | Initialization | WindowCommand | Selection | Decision | AppearanceInfo](v T) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}
