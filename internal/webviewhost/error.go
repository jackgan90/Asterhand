// Package webviewhost provides the Windows WebView2 and Win32 STA surface host
// core shared by isolated desktop GUI roles without business-domain coupling.
package webviewhost

import "github.com/jackgan90/Asterhand/internal/i18n"

// Error describes a typed native host error with a stable wire code and
// optional localization key/arguments.
type Error struct {
	Code   string
	Detail string
	Key    string
	Args   map[string]string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return i18n.LocalizeMessage(i18n.Effective(), e.Key, e.Args, e.Detail)
	}
	if e.Detail != "" {
		return e.Detail
	}
	return e.Code
}

func (e *Error) I18nKey() (string, map[string]string) {
	if e == nil {
		return "", nil
	}
	return e.Key, i18n.CloneArgs(e.Args)
}
