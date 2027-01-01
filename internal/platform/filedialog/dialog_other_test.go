//go:build !windows

package filedialog

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestNativeDialogUnsupported(t *testing.T) {
	paths, err := Show(0, Options{Mode: Folder})
	key, _, ok := i18n.ErrorDetails(err)
	if paths != nil || !ok || key != "err.desktop.dialog_unsupported" {
		t.Fatalf("paths=%v key=%q err=%v", paths, key, err)
	}
	Cancel(0)
}
