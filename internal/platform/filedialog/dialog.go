// Package filedialog selects file system paths through native common item
// dialogs. Callers enforce their own path and file type policies.
package filedialog

type Mode uint8

const (
	Open Mode = iota
	OpenMultiple
	Folder
	Save
)

type Filter struct {
	Name    string // Localized display name.
	Pattern string // Semicolon-separated wildcards, e.g. "*.cmd;*.ps1".
}

type Options struct {
	Mode             Mode
	Title            string
	FileName         string
	DefaultExtension string // Without a leading dot.
	Filters          []Filter
}
