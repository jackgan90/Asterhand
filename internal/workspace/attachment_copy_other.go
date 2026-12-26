//go:build !windows

package workspace

import (
	"context"
	"io"
)

func (s *Service) publishAttachment(context.Context, string, string, string, int64, io.Reader, func() error) (string, error) {
	return "", fail("unsupported_platform")
}
