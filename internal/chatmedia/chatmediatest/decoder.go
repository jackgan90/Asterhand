// Package chatmediatest builds cmd/asterhand-media-decoder once for Go test
// binaries that exercise out-of-process professional texture decoding.
package chatmediatest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const binaryEnv = "ASTERHAND_MEDIA_DECODER_BINARY"

// BuildDecoderBinary compiles cmd/asterhand-media-decoder into dir with
// CGO_ENABLED=0 and returns the resulting executable path.
func BuildDecoderBinary(dir string) (string, error) {
	root, err := findRepoRoot()
	if err != nil {
		return "", err
	}
	name := "AsterhandMediaDecoder"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	outPath := filepath.Join(dir, name)
	cmd := exec.Command(resolveGoBinary(), "build", "-o", outPath, "./cmd/asterhand-media-decoder")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build asterhand-media-decoder: %w\n%s", err, output)
	}
	return outPath, nil
}

// EnsureEnv builds AsterhandMediaDecoder once into a temporary directory and
// sets ASTERHAND_MEDIA_DECODER_BINARY when the env var is not already set.
func EnsureEnv() (func(), error) {
	if os.Getenv(binaryEnv) != "" {
		return func() {}, nil
	}
	dir, err := os.MkdirTemp("", "asterhand-media-decoder-test-*")
	if err != nil {
		return func() {}, err
	}
	binPath, err := BuildDecoderBinary(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return func() {}, err
	}
	if err := os.Setenv(binaryEnv, binPath); err != nil {
		_ = os.RemoveAll(dir)
		return func() {}, err
	}
	return func() {
		_ = os.Unsetenv(binaryEnv)
		_ = os.RemoveAll(dir)
	}, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

func resolveGoBinary() string {
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	if goroot := os.Getenv("GOROOT"); goroot != "" {
		candidate := filepath.Join(goroot, "bin", exe)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "go"
}
