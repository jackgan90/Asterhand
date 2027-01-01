// Package bundleverify verifies sibling helper executables and their schema-1
// manifests beside a node executable, holding a platform read-guard until
// process launch completes.
package bundleverify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

const (
	ManagementHostExecutable = "AsterhandManagementHost.exe"
	ManagementHostManifest   = "management-host.json"
	InputHostExecutable      = "AsterhandInputHost.exe"
	InputHostManifest        = "input-host.json"
	RecorderExecutable       = "AsterhandRecorder.exe"
	RecorderManifest         = "recorder.json"
	MediaDecoderExecutable   = "AsterhandMediaDecoder.exe"
	MediaDecoderManifest     = "media-decoder.json"
)

// Identity is the schema-1 manifest written beside each verified helper binary.
type Identity struct {
	Schema  int    `json:"schema"`
	Version string `json:"version"`
	Source  string `json:"source_sha256"`
	SHA256  string `json:"sha256"`
}

// ErrorKeys allows callers to supply domain-specific i18n keys. Empty fields
// fall back to DefaultErrorKeys.
type ErrorKeys struct {
	ManifestMissing string
	VersionMismatch string
	DigestInvalid   string
	ExeMissing      string
	WrongDir        string
	IntegrityFailed string
	Wrap            string
}

// DefaultErrorKeys returns the standard bundle verification error keys.
func DefaultErrorKeys() ErrorKeys {
	return ErrorKeys{
		ManifestMissing: "err.quickinput.bundle_manifest_missing",
		VersionMismatch: "err.quickinput.bundle_version_mismatch",
		DigestInvalid:   "err.quickinput.bundle_digest_invalid",
		ExeMissing:      "err.quickinput.bundle_exe_missing",
		WrongDir:        "err.quickinput.bundle_wrong_dir",
		IntegrityFailed: "err.quickinput.bundle_integrity_failed",
	}
}

func (k ErrorKeys) withDefaults() ErrorKeys {
	d := DefaultErrorKeys()
	if k.ManifestMissing == "" {
		k.ManifestMissing = d.ManifestMissing
	}
	if k.VersionMismatch == "" {
		k.VersionMismatch = d.VersionMismatch
	}
	if k.DigestInvalid == "" {
		k.DigestInvalid = d.DigestInvalid
	}
	if k.ExeMissing == "" {
		k.ExeMissing = d.ExeMissing
	}
	if k.WrongDir == "" {
		k.WrongDir = d.WrongDir
	}
	if k.IntegrityFailed == "" {
		k.IntegrityFailed = d.IntegrityFailed
	}
	return k
}

// VerifyManagementHost binds the management GUI to this node build. Keep the
// returned read guard open until process creation completes.
func VerifyManagementHost(directory, version, source string) (*os.File, error) {
	return VerifyHelper(directory, version, source, ManagementHostManifest, ManagementHostExecutable, ErrorKeys{
		Wrap: "err.management.bundle_invalid",
	})
}

// VerifyInputHost opens AsterhandInputHost.exe, verifies input-host.json and
// its SHA-256 digest, and returns a read-guard denying replacement on Windows.
func VerifyInputHost(directory, version, source string) (*os.File, error) {
	return VerifyHelper(directory, version, source, InputHostManifest, InputHostExecutable, ErrorKeys{})
}

// VerifyRecorder verifies AsterhandRecorder.exe and recorder.json independently
// of other sibling helpers.
func VerifyRecorder(directory, version, source string) (*os.File, error) {
	return VerifyHelper(directory, version, source, RecorderManifest, RecorderExecutable, ErrorKeys{
		Wrap: "err.quickinput.recorder_bundle_invalid",
	})
}

// VerifyMediaDecoder verifies AsterhandMediaDecoder.exe and media-decoder.json
// independently of UI and recording helpers.
func VerifyMediaDecoder(directory, version, source string) (*os.File, error) {
	return VerifyHelper(directory, version, source, MediaDecoderManifest, MediaDecoderExecutable, ErrorKeys{
		Wrap: "err.chatimage.decoder_bundle_invalid",
	})
}

// VerifyHelper validates a sibling manifest and executable inside directory and
// returns an open read-guard handle. Retain the handle until process creation
// finishes so the binary cannot be replaced between verification and launch.
func VerifyHelper(directory, version, source, record, executable string, keys ErrorKeys) (*os.File, error) {
	k := keys.withDefaults()
	file, err := verifyHelper(directory, version, source, record, executable, k)
	if err != nil && k.Wrap != "" {
		return nil, i18n.Wrap(k.Wrap, nil, err)
	}
	return file, err
}

func verifyHelper(directory, version, source, record, executable string, k ErrorKeys) (*os.File, error) {
	directory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	manifest, err := os.Open(filepath.Join(directory, record))
	if err != nil {
		return nil, i18n.Wrap(k.ManifestMissing, map[string]string{"err": err.Error()}, err)
	}
	defer manifest.Close()
	if info, err := manifest.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, i18n.Err(k.VersionMismatch)
	}
	d := json.NewDecoder(io.LimitReader(manifest, 4097))
	d.DisallowUnknownFields()
	var identity Identity
	if d.Decode(&identity) != nil || d.Decode(new(any)) != io.EOF || identity.Schema != 1 || identity.Version != version || identity.Source != source {
		return nil, i18n.Err(k.VersionMismatch)
	}
	expected, err := hex.DecodeString(identity.SHA256)
	if err != nil || len(expected) != sha256.Size {
		return nil, i18n.Err(k.DigestInvalid)
	}
	path, err := filepath.EvalSymlinks(filepath.Join(directory, executable))
	if err != nil {
		return nil, i18n.Wrap(k.ExeMissing, map[string]string{"err": err.Error()}, err)
	}
	// Compare filesystem identity, not locale-dependent spelling or casing.
	dirInfo, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	parentInfo, err := os.Stat(filepath.Dir(path))
	if err != nil || !os.SameFile(dirInfo, parentInfo) {
		return nil, i18n.Err(k.WrongDir)
	}
	file, err := openGuard(path)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil || hex.EncodeToString(hash.Sum(nil)) != identity.SHA256 {
		file.Close()
		return nil, i18n.Err(k.IntegrityFailed)
	}
	return file, nil
}
