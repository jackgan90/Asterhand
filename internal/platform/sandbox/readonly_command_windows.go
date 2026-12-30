//go:build windows

package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/winacl"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"golang.org/x/sys/windows"
)

// RunReadOnlyCommand executes a single shell command under a Windows
// WRITE_RESTRICTED token whose only granted writable directory is an ephemeral
// per-invocation temp root. Standard-ACL project and global directories are
// write-protected (explicit Everyone/logon-writable descendants are outside the
// token boundary; see ADR-011).
func RunReadOnlyCommand(ctx context.Context, spec ReadOnlyCommandSpec) (ReadOnlyCommandResult, error) {
	if ctx.Err() != nil {
		return ReadOnlyCommandResult{}, fail("cancelled")
	}
	norm, workdir, protected, err := normalizeReadOnlySpec(spec)
	if err != nil {
		return ReadOnlyCommandResult{}, err
	}

	tempRoot, sid, cleanupTemp, err := createReadOnlyTempRoot(norm.HomeRoot)
	if err != nil {
		return ReadOnlyCommandResult{}, err
	}
	defer cleanupTemp()

	if err := verifyReadOnlyDirectories(norm.WorkspaceRoot, workdir, sid); err != nil {
		return ReadOnlyCommandResult{}, err
	}

	tok, err := CreateWriteRestrictedToken(sid)
	if err != nil {
		return ReadOnlyCommandResult{}, err
	}
	defer func() { _ = tok.Close() }()
	if tok == 0 || tok.IsElevated() {
		return ReadOnlyCommandResult{}, fail("sandbox_token_invalid")
	}

	spawnSpec := SpawnSpec{
		WorkspaceRoot: norm.WorkspaceRoot,
		TempRoot:      tempRoot,
		HomeRoot:      norm.HomeRoot,
		Command:       norm.Command,
		Workdir:       workdir,
		Timeout:       norm.Timeout,
		ProtectedDirs: protected,
	}
	env, err := BuildEnvironment(spawnSpec)
	if err != nil {
		return ReadOnlyCommandResult{}, err
	}
	env = appendReadOnlyExtraEnv(env, norm.ExtraEnv)

	sess, err := spawnWindowsSession(ctx, tok, "", nil, spawnSpec, workdir, env)
	if err != nil {
		return ReadOnlyCommandResult{}, err
	}
	defer func() { _ = sess.Close() }()

	<-sess.Done()
	slice := sess.OutputSnapshot(0, norm.MaxOutputBytes)
	info := sess.ExitInfo()
	return ReadOnlyCommandResult{
		Output:     slice.Output,
		ExitCode:   info.ExitCode,
		TimedOut:   info.Reason == "timeout",
		Truncated:  slice.Truncated || slice.NextOffset < slice.TotalBytes,
		DurationMs: info.DurationMs,
	}, nil
}

func verifyReadOnlyDirectories(workspaceRoot, workdir string, sid *windows.SID) error {
	dirs := []string{workspaceRoot}
	if !strings.EqualFold(filepath.Clean(workdir), filepath.Clean(workspaceRoot)) {
		dirs = append(dirs, workdir)
	}
	for _, dir := range dirs {
		if err := CheckReadOnlyDirectory(dir, sid); err != nil {
			return fail("readonly_acl_unsafe")
		}
		gitDir := filepath.Join(dir, ".git")
		if _, err := os.Lstat(gitDir); err == nil {
			if err := CheckReadOnlyDirectory(gitDir, sid); err != nil {
				return fail("readonly_acl_unsafe")
			}
		} else if !os.IsNotExist(err) {
			return fail("io_error")
		}
	}
	return nil
}

func createReadOnlyTempRoot(homeRoot string) (string, *windows.SID, func(), error) {
	owner, err := winacl.CurrentUserSID()
	if err != nil {
		return "", nil, nil, err
	}
	var randBytes [12]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return "", nil, nil, err
	}
	leafName := "ro-" + hex.EncodeToString(randBytes[:])

	var (
		baseDir string
		pins    []*os.File
	)
	if cleanHome := strings.TrimSpace(homeRoot); cleanHome != "" && filepath.IsAbs(cleanHome) {
		pins, err = winfs.PinDirChain(filepath.Clean(cleanHome), windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
		if err != nil {
			return "", nil, nil, err
		}
		privateSD, sdErr := winacl.CurrentUserDirectorySecurity(false)
		if sdErr != nil {
			winfs.CloseFiles(pins)
			return "", nil, nil, sdErr
		}
		parentFile, openErr := openPinnedChildDir(pins[len(pins)-1], "readonly-exec-temp", privateSD)
		if openErr != nil {
			winfs.CloseFiles(pins)
			return "", nil, nil, openErr
		}
		pins = append(pins, parentFile)
		baseDir = filepath.Join(filepath.Clean(cleanHome), "readonly-exec-temp")
	} else {
		baseDir = os.TempDir()
		pins, err = winfs.PinDirChain(baseDir, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
		if err != nil {
			return "", nil, nil, err
		}
	}

	tempPath := filepath.Join(baseDir, leafName)
	sid, err := DeriveSandboxSID(tempPath)
	if err != nil {
		winfs.CloseFiles(pins)
		return "", nil, nil, err
	}
	writableSD, err := windows.SecurityDescriptorFromString(fmt.Sprintf(
		"O:%sD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;%s)(A;OICI;0x1301bf;;;%s)",
		owner.String(), owner.String(), sid.String(),
	))
	if err != nil {
		winfs.CloseFiles(pins)
		return "", nil, nil, err
	}
	leafFile, err := openPinnedChildDir(pins[len(pins)-1], leafName, writableSD)
	if err != nil {
		winfs.CloseFiles(pins)
		return "", nil, nil, err
	}
	pins = append(pins, leafFile)

	cleanup := func() {
		winfs.CloseFiles(pins)
		removeReadOnlyTempDir(tempPath)
	}
	return tempPath, sid, cleanup, nil
}

func openPinnedChildDir(parent *os.File, name string, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	h, err := winfs.OpenRelative(windows.Handle(parent.Fd()), name, winfs.RelativeOpenSpec{
		Access:         windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE,
		Share:          windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE,
		Disposition:    windows.FILE_OPEN_IF,
		Options:        windows.FILE_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT,
		CreateSecurity: sd,
	})
	if err != nil {
		return nil, err
	}
	info, err := winfs.InspectHandle(h)
	if err != nil || info.IsReparsePoint() || !info.IsDir() {
		_ = windows.CloseHandle(h)
		return nil, errors.New("unsafe read-only temp directory")
	}
	if _, err := winacl.VerifyHandleOwnedByCurrentUser(h); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), filepath.Join(parent.Name(), name)), nil
}

func removeReadOnlyTempDir(dir string) {
	if dir == "" {
		return
	}
	for attempt := 0; attempt < 5; attempt++ {
		_ = clearTempContents(dir, 0)
		err := os.Remove(dir)
		if err == nil || os.IsNotExist(err) || attempt == 4 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isAllowedReadOnlyExtraEnvKey(upper string) bool {
	return upper == "GIT_OPTIONAL_LOCKS" ||
		upper == "GIT_CONFIG_COUNT" ||
		strings.HasPrefix(upper, "GIT_CONFIG_KEY_") ||
		strings.HasPrefix(upper, "GIT_CONFIG_VALUE_")
}

func appendReadOnlyExtraEnv(env []string, extra map[string]string) []string {
	merged := make(map[string]string, len(extra)+1)
	origKey := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		if !isValidEnvKey(k) {
			continue
		}
		u := strings.ToUpper(strings.TrimSpace(k))
		if !isAllowedReadOnlyExtraEnvKey(u) {
			continue
		}
		merged[u] = v
		origKey[u] = k
	}
	merged["ASTERHAND_MANAGED_WORKER"] = "1"
	origKey["ASTERHAND_MANAGED_WORKER"] = "ASTERHAND_MANAGED_WORKER"

	out := make([]string, 0, len(env)+len(merged))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, replace := merged[strings.ToUpper(k)]; replace {
				continue
			}
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(merged))
	for u := range merged {
		keys = append(keys, u)
	}
	sort.Strings(keys)
	for _, u := range keys {
		out = append(out, origKey[u]+"="+merged[u])
	}
	return out
}
