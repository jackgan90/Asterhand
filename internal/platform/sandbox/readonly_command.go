package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultReadOnlyCommandTimeout = 60 * time.Second
	MaxReadOnlyCommandTimeout     = 180 * time.Second
	DefaultReadOnlyMaxOutputBytes = 64 << 10
)

// ReadOnlyCommandSpec defines one OS-write-restricted read-only command run.
// Unlike workspace-write runs, project directories are never granted write ACLs.
type ReadOnlyCommandSpec struct {
	Command        string
	WorkspaceRoot  string
	Workdir        string
	HomeRoot       string
	ExtraEnv       map[string]string
	Timeout        time.Duration
	MaxOutputBytes int
}

// ReadOnlyCommandResult captures bounded output and terminal status of one run.
type ReadOnlyCommandResult struct {
	Output     string
	ExitCode   int
	TimedOut   bool
	Truncated  bool
	DurationMs int64
}

func normalizeReadOnlySpec(spec ReadOnlyCommandSpec) (ReadOnlyCommandSpec, string, []ProtectedDir, error) {
	spec.Command = strings.TrimSpace(spec.Command)
	if spec.Command == "" {
		return ReadOnlyCommandSpec{}, "", nil, fail("invalid_request")
	}
	if CheckElevationVerbs(spec.Command) {
		return ReadOnlyCommandSpec{}, "", nil, fail("elevation_verb_denied")
	}
	if spec.Timeout <= 0 {
		spec.Timeout = DefaultReadOnlyCommandTimeout
	}
	if spec.Timeout > MaxReadOnlyCommandTimeout {
		spec.Timeout = MaxReadOnlyCommandTimeout
	}
	if spec.MaxOutputBytes <= 0 || spec.MaxOutputBytes > MaxOutputSessionBytes {
		spec.MaxOutputBytes = DefaultReadOnlyMaxOutputBytes
	}

	wsRoot := strings.TrimSpace(spec.WorkspaceRoot)
	if wsRoot == "" || !filepath.IsAbs(wsRoot) {
		return ReadOnlyCommandSpec{}, "", nil, fail("invalid_request")
	}
	wsRoot = filepath.Clean(wsRoot)
	spec.WorkspaceRoot = wsRoot

	protected := DefaultProtectedDirs(spec.HomeRoot)
	workdir, err := resolveReadOnlyWorkdir(wsRoot, spec.Workdir, protected)
	if err != nil {
		return ReadOnlyCommandSpec{}, "", nil, err
	}
	if _, bad := CheckSensitiveReferencesAt(spec.Command, wsRoot, "", workdir, protected); bad {
		return ReadOnlyCommandSpec{}, "", nil, fail("sensitive_path_denied")
	}
	return spec, workdir, protected, nil
}

func resolveReadOnlyWorkdir(workspaceRoot, requested string, protected []ProtectedDir) (string, error) {
	target := workspaceRoot
	if raw := strings.TrimSpace(requested); raw != "" {
		if filepath.IsAbs(raw) {
			target = filepath.Clean(raw)
		} else {
			target = filepath.Clean(filepath.Join(workspaceRoot, raw))
		}
	}
	norms := prenormalizeProtected(protected)
	wsNorm := normalizeForCompare(ResolveRealishPath(workspaceRoot))
	if _, bad := protectedTarget(target, ResolveRealishPath(target), wsNorm, "", norms); bad {
		return "", fail("sensitive_path_denied")
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fail("invalid_workdir")
	}
	if _, bad := protectedTarget(target, resolved, wsNorm, "", norms); bad {
		return "", fail("sensitive_path_denied")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fail("invalid_workdir")
	}
	return resolved, nil
}
