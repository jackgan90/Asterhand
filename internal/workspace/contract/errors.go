// Package contract holds core workspace value types, error codes, limits, and
// wire framing structs shared across internal/workspace and its subpackages.
package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

type Error struct {
	Code string `json:"code"`
	Hint string `json:"-"`
}

func (e *Error) Error() string { return "workspace: " + e.Code }

func (e *Error) I18nKey() (string, map[string]string) {
	return "err.workspace.operation", map[string]string{"code": e.Code}
}

func Fail(code string) error { return &Error{Code: code} }

func Code(err error) string {
	if os.IsNotExist(err) {
		return "not_found"
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	var se *sandbox.Error
	if errors.As(err, &se) && se.Code != "" {
		return se.Code
	}
	return "io_error"
}

func Revision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
