package environment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
)

func TestBundleRequiresRecorderAndMediaDecoderBeforeRuntimeChecks(t *testing.T) {
	base := t.TempDir()
	catalog, err := os.ReadFile(filepath.Join("..", "..", "packaging", "dependencies.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "packaging"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(base, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifestFor := func(data []byte) []byte {
		t.Helper()
		hash := sha256.Sum256(data)
		identity, err := json.Marshal(bundleverify.Identity{
			Schema: 1, Version: buildinfo.Version, Source: buildinfo.SourceDigest, SHA256: hex.EncodeToString(hash[:]),
		})
		if err != nil {
			t.Fatal(err)
		}
		return identity
	}
	checkKey := func(want string) {
		t.Helper()
		err := CheckBundle(t.Context(), base)
		if key, _, _ := i18n.ErrorDetails(err); key != want {
			t.Fatalf("expected %q diagnosis before runtime discovery, got %v", want, err)
		}
	}

	write(filepath.Join("packaging", "dependencies.json"), catalog)
	host := []byte("input host fixture")
	write(bundleverify.InputHostExecutable, host)
	write(bundleverify.InputHostManifest, manifestFor(host))

	// Validate the management host before probing any bundled runtime.
	checkKey("err.management.bundle_invalid")
	management := []byte("management host fixture")
	write(bundleverify.ManagementHostManifest, manifestFor(management))
	checkKey("err.management.bundle_invalid")
	write(bundleverify.ManagementHostExecutable, []byte("corrupted management host"))
	checkKey("err.management.bundle_invalid")
	write(bundleverify.ManagementHostExecutable, management)

	// Missing and corrupted recorder rejected before runtime discovery.
	checkKey("err.quickinput.recorder_bundle_invalid")
	recorder := []byte("recorder fixture")
	write(bundleverify.RecorderManifest, manifestFor(recorder))
	write(bundleverify.RecorderExecutable, []byte("corrupted recorder"))
	checkKey("err.quickinput.recorder_bundle_invalid")

	// Valid recorder, then missing and corrupted media decoder rejected.
	write(bundleverify.RecorderExecutable, recorder)
	checkKey("err.chatimage.decoder_bundle_invalid")
	decoder := []byte("media decoder fixture")
	write(bundleverify.MediaDecoderManifest, manifestFor(decoder))
	write(bundleverify.MediaDecoderExecutable, []byte("corrupted decoder"))
	checkKey("err.chatimage.decoder_bundle_invalid")
}
