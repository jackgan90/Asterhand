//go:build !windows

package capture

import (
	"io"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func ServeHost(io.Reader, io.Writer, hostipc.Message) error {
	return i18n.Err("err.quickinput.host_platform_unsupported")
}

func ReportError(string) {}
