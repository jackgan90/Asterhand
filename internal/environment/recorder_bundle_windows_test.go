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
	"github.com/jackgan90/Asterhand/internal/quickinput/hostbundle"
)

func TestBundleRequiresRecorderBeforeRuntimeChecks(t *testing.T) {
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
	write(filepath.Join("packaging", "dependencies.json"), catalog)
	host := []byte("input host fixture")
	hash := sha256.Sum256(host)
	identity, err := json.Marshal(hostbundle.Identity{
		Schema: 1, Version: buildinfo.Version, Source: buildinfo.SourceDigest, SHA256: hex.EncodeToString(hash[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	write(hostbundle.Executable, host)
	write(hostbundle.Manifest, identity)
	check := func() {
		t.Helper()
		err := CheckBundle(t.Context(), base)
		if key, _, _ := i18n.ErrorDetails(err); key != "err.quickinput.recorder_bundle_invalid" {
			t.Fatalf("expected recorder diagnosis before runtime discovery, got %v", err)
		}
	}
	check()
	write(hostbundle.RecorderManifest, identity)
	write(hostbundle.RecorderExecutable, []byte("corrupted recorder"))
	check()
}
