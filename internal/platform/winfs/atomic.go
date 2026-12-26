package winfs

import (
	"os"
	"path/filepath"
)

// ReplaceMode controls how AtomicWriteFile commits the synced temporary file
// onto the destination path.
type ReplaceMode int

const (
	// ReplaceRename commits via os.Rename after fsync (default).
	ReplaceRename ReplaceMode = iota
	// ReplaceWriteThrough commits via Windows MoveFileExW with
	// MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH, falling back to
	// os.Rename on non-Windows platforms.
	ReplaceWriteThrough
)

type atomicWriteConfig struct {
	tempDir     string
	tempPattern string
	replaceMode ReplaceMode
}

// AtomicWriteOption configures AtomicWriteFile.
type AtomicWriteOption func(*atomicWriteConfig)

// WithTempDir places the staging temporary file in dir instead of filepath.Dir(path).
func WithTempDir(dir string) AtomicWriteOption {
	return func(c *atomicWriteConfig) { c.tempDir = dir }
}

// WithTempPattern overrides the temporary filename pattern passed to os.CreateTemp.
func WithTempPattern(pattern string) AtomicWriteOption {
	return func(c *atomicWriteConfig) { c.tempPattern = pattern }
}

// WithReplaceMode selects how the synced temporary file replaces the target path.
func WithReplaceMode(mode ReplaceMode) AtomicWriteOption {
	return func(c *atomicWriteConfig) { c.replaceMode = mode }
}

// AtomicWriteFile stages data in a temporary file, applies perm, fsyncs, closes,
// and atomically commits it to path according to the configured ReplaceMode.
func AtomicWriteFile(path string, data []byte, perm os.FileMode, opts ...AtomicWriteOption) error {
	cfg := atomicWriteConfig{
		tempDir:     filepath.Dir(path),
		tempPattern: ".asterhand-*",
		replaceMode: ReplaceRename,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.tempDir == "" {
		cfg.tempDir = filepath.Dir(path)
	}
	if cfg.tempPattern == "" {
		cfg.tempPattern = ".asterhand-*"
	}
	f, err := os.CreateTemp(cfg.tempDir, cfg.tempPattern)
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(perm); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceFile(tmp, path, cfg.replaceMode)
}
