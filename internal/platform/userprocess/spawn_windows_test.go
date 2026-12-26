//go:build windows

package userprocess

import (
	"errors"
	"testing"
)

func TestErrCmdLineTooLongIsDomainAgnosticSentinel(t *testing.T) {
	if ErrCmdLineTooLong == nil {
		t.Fatal("ErrCmdLineTooLong is nil")
	}
	if ErrCmdLineTooLong.Error() != "command line exceeds platform limit" {
		t.Fatalf("unexpected sentinel message: %q", ErrCmdLineTooLong.Error())
	}
	if !errors.Is(ErrCmdLineTooLong, ErrCmdLineTooLong) {
		t.Fatal("errors.Is failed for ErrCmdLineTooLong")
	}
	type i18nKeyed interface {
		I18nKey() (string, map[string]string)
	}
	if _, ok := ErrCmdLineTooLong.(i18nKeyed); ok {
		t.Fatal("ErrCmdLineTooLong must not carry domain i18n keys")
	}
}
