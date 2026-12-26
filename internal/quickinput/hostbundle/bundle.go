// Package hostbundle is a backward-compatible facade over
// internal/platform/bundleverify for Quick Input host and recorder helpers.
package hostbundle

import (
	"os"

	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
)

const (
	Executable         = bundleverify.InputHostExecutable
	Manifest           = bundleverify.InputHostManifest
	RecorderExecutable = bundleverify.RecorderExecutable
	RecorderManifest   = bundleverify.RecorderManifest
)

type Identity = bundleverify.Identity

var inputHostKeys = bundleverify.ErrorKeys{
	ManifestMissing: "err.quickinput.bundle_manifest_missing",
	VersionMismatch: "err.quickinput.bundle_version_mismatch",
	DigestInvalid:   "err.quickinput.bundle_digest_invalid",
	ExeMissing:      "err.quickinput.bundle_exe_missing",
	WrongDir:        "err.quickinput.bundle_wrong_dir",
	IntegrityFailed: "err.quickinput.bundle_integrity_failed",
}

// Verify opens the fixed sibling path, checks its digest, and returns a read
// guard. On Windows the guard denies replacement until process creation ends.
func Verify(directory, version, source string) (*os.File, error) {
	return bundleverify.VerifyHelper(directory, version, source, Manifest, Executable, inputHostKeys)
}

// VerifyRecorder keeps recording independent of the chat and screenshot paths.
// Launch the returned file's Name and retain the guard until Start completes.
func VerifyRecorder(directory, version, source string) (*os.File, error) {
	keys := inputHostKeys
	keys.Wrap = "err.quickinput.recorder_bundle_invalid"
	return bundleverify.VerifyHelper(directory, version, source, RecorderManifest, RecorderExecutable, keys)
}
