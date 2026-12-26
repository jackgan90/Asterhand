//go:build !windows

package recording

import (
	"os"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func OpenSource(string, string, string) (*os.File, int64, error) {
	return nil, 0, i18n.Err("quickinput.capture.native.unavailable")
}
