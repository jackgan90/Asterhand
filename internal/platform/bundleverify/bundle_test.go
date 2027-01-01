package bundleverify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func writeBundleFixture(t *testing.T, dir, exe, manifestName, version, source string, data []byte) {
	t.Helper()
	digest := sha256.Sum256(data)
	manifest, err := json.Marshal(Identity{
		Schema:  1,
		Version: version,
		Source:  source,
		SHA256:  hex.EncodeToString(digest[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, exe), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestName), manifest, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyHelpersIndependentlyAndLocked(t *testing.T) {
	dir := t.TempDir()
	writeBundleFixture(t, dir, ManagementHostExecutable, ManagementHostManifest, "v1", "src1", []byte("management-bin"))
	writeBundleFixture(t, dir, InputHostExecutable, InputHostManifest, "v1", "src1", []byte("host-bin"))
	writeBundleFixture(t, dir, RecorderExecutable, RecorderManifest, "v1", "src1", []byte("rec-bin"))
	writeBundleFixture(t, dir, MediaDecoderExecutable, MediaDecoderManifest, "v1", "src1", []byte("dec-bin"))

	checks := []struct {
		name     string
		exe      string
		manifest string
		wrapKey  string
		verify   func(string, string, string) (*os.File, error)
	}{
		{"management-host", ManagementHostExecutable, ManagementHostManifest, "err.management.bundle_invalid", VerifyManagementHost},
		{"input-host", InputHostExecutable, InputHostManifest, "", VerifyInputHost},
		{"recorder", RecorderExecutable, RecorderManifest, "err.quickinput.recorder_bundle_invalid", VerifyRecorder},
		{"media-decoder", MediaDecoderExecutable, MediaDecoderManifest, "err.chatimage.decoder_bundle_invalid", VerifyMediaDecoder},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			f, err := tc.verify(dir, "v1", "src1")
			if err != nil {
				t.Fatalf("valid %s rejected: %v", tc.name, err)
			}
			if filepath.Base(f.Name()) != tc.exe {
				f.Close()
				t.Fatalf("unexpected executable name: %s", f.Name())
			}
			if runtime.GOOS == "windows" {
				if err := os.WriteFile(filepath.Join(dir, tc.exe), []byte("overwrite"), 0600); err == nil {
					f.Close()
					t.Fatalf("%s was writable while read-guard was held", tc.name)
				}
			}
			f.Close()

			// Wrong source digest rejected.
			if bad, err := tc.verify(dir, "v1", "other"); err == nil {
				bad.Close()
				t.Fatalf("%s accepted mismatched source", tc.name)
			} else if tc.wrapKey != "" {
				if key, _, _ := i18n.ErrorDetails(err); key != tc.wrapKey {
					t.Fatalf("%s error key = %q, want %q", tc.name, key, tc.wrapKey)
				}
			}

			// Oversized manifest rejected.
			origManifest, err := os.ReadFile(filepath.Join(dir, tc.manifest))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.manifest), append(origManifest, bytes.Repeat([]byte(" "), 4097)...), 0600); err != nil {
				t.Fatal(err)
			}
			if bad, err := tc.verify(dir, "v1", "src1"); err == nil {
				bad.Close()
				t.Fatalf("%s accepted oversized manifest", tc.name)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.manifest), origManifest, 0600); err != nil {
				t.Fatal(err)
			}

			// Corrupted executable rejected, while siblings stay valid.
			origExe, err := os.ReadFile(filepath.Join(dir, tc.exe))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.exe), []byte("tampered"), 0600); err != nil {
				t.Fatal(err)
			}
			if bad, err := tc.verify(dir, "v1", "src1"); err == nil {
				bad.Close()
				t.Fatalf("%s accepted corrupted binary", tc.name)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.exe), origExe, 0600); err != nil {
				t.Fatal(err)
			}
		})
	}
}
