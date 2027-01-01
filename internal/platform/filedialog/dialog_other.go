//go:build !windows

package filedialog

import "github.com/jackgan90/Asterhand/internal/i18n"

func Show(owner uintptr, opts Options) ([]string, error) {
	return nil, i18n.Err("err.desktop.dialog_unsupported")
}

func Cancel(owner uintptr) {}
