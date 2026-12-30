package workers

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/platform/commandtext"
)

func literalGitDir(path string) bool {
	return path != "" && path == strings.TrimSpace(path) && !commandtext.HasDotDotSegment(path) &&
		!strings.ContainsAny(path, "\x00\r\n`$%*?~|;&<>@{}()\"'") &&
		!strings.HasPrefix(filepath.ToSlash(path), "//")
}

// applyReadOnlyGitEnv injects child-process-only read-only Git trust settings
// for verified local repositories without altering global or repo Git configs.
func applyReadOnlyGitEnv(accessMode, workspaceRoot, nodeHome string, env []string) []string {
	if accessMode != harnesses.AccessReadOnly {
		return env
	}
	return appendReadOnlyGitEnv(env, trustedReadOnlyGitRoot(workspaceRoot, nodeHome))
}

// readOnlyGitExtraEnv returns child-process-only Git trust environment entries
// for OS-sandboxed readonly_exec runs.
func readOnlyGitExtraEnv(workspaceRoot, nodeHome string) map[string]string {
	out := map[string]string{"GIT_OPTIONAL_LOCKS": "0"}
	if root := trustedReadOnlyGitRoot(workspaceRoot, nodeHome); root != "" {
		out["GIT_CONFIG_COUNT"] = "1"
		out["GIT_CONFIG_KEY_0"] = "safe.directory"
		out["GIT_CONFIG_VALUE_0"] = filepath.ToSlash(root)
	}
	return out
}

func appendReadOnlyGitEnv(env []string, root string) []string {
	out := make([]string, 0, len(env)+4)
	count := 0
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "GIT_OPTIONAL_LOCKS") {
			continue
		}
		if root != "" && strings.EqualFold(key, "GIT_CONFIG_COUNT") {
			n, err := strconv.Atoi(value)
			if value == "" {
				n, err = 0, nil
			}
			if err == nil && n >= 0 && n < 4096 {
				count = n
				continue
			}
			root = "" // Do not reinterpret malformed inherited Git settings.
		}
		out = append(out, entry)
	}
	out = append(out, "GIT_OPTIONAL_LOCKS=0")
	if root == "" {
		return out
	}
	index := strconv.Itoa(count)
	return append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(count+1),
		"GIT_CONFIG_KEY_"+index+"=safe.directory", "GIT_CONFIG_VALUE_"+index+"="+filepath.ToSlash(root))
}
