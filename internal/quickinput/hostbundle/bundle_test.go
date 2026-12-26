package hostbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHostIdentityAndDigestAreRequired(t *testing.T) {
	dir := t.TempDir()
	contents := []byte("fixture binary")
	digest := sha256.Sum256(contents)
	manifest, _ := json.Marshal(Identity{Schema: 1, Version: "test-version", Source: "test-source", SHA256: hex.EncodeToString(digest[:])})
	if err := os.WriteFile(filepath.Join(dir, Executable), contents, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Manifest), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := Verify(dir, "test-version", "test-source")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if f, err = Verify(dir, "test-version", "other-source"); err == nil {
		f.Close()
		t.Fatal("mixed builds accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, Executable), []byte("different binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err = Verify(dir, "test-version", "test-source"); err == nil {
		f.Close()
		t.Fatal("modified binary accepted")
	}
}

func TestRecorderIsIndependentlyVerifiedAndLocked(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RecorderExecutable)
	data := []byte("recording fixture")
	digest := sha256.Sum256(data)
	manifest, _ := json.Marshal(Identity{Schema: 1, Version: "v", Source: "source", SHA256: hex.EncodeToString(digest[:])})
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(version, source string) {
		t.Helper()
		if f, err := VerifyRecorder(dir, version, source); err == nil {
			f.Close()
			t.Fatal("invalid recorder accepted")
		}
	}
	write(Executable, data)
	write(Manifest, manifest)
	reject("v", "source")
	write(RecorderManifest, manifest)
	reject("v", "source")
	write(RecorderExecutable, data)
	write(RecorderManifest, append(manifest, bytes.Repeat([]byte(" "), 4097)...))
	reject("v", "source")
	write(RecorderManifest, manifest)
	reject("old", "source")
	reject("v", "other")
	file, err := VerifyRecorder(dir, "v", "source")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if filepath.Base(file.Name()) != RecorderExecutable {
		t.Fatal("returned wrong executable")
	}
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(path, nil, 0600); err == nil {
			t.Fatal("recorder was writable while starting")
		}
	}
	file.Close()
	write(RecorderExecutable, []byte("modified"))
	reject("v", "source")
	host, err := Verify(dir, "v", "source")
	if err != nil {
		t.Fatal("a broken recorder prevented normal input", err)
	}
	host.Close()
}
