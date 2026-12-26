package exec

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type ticketSnapshot struct {
	workdir      string
	externalDirs []string
	exePath      string
	exeSize      int64
	exeModNano   int64
	exeSHA256    string
	scriptHashes map[string]string
	absentPaths  map[string]bool
}

type codeCandidate struct {
	path       string
	exists     bool
	isScript   bool
	isExe      bool
	isExecuted bool
}

type openedCodeFile struct {
	file    *os.File
	canon   string
	size    int64
	modNano int64
	sha256  string
}

func isVerifiableScriptExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".ps1", ".psm1", ".psd1", ".bat", ".cmd", ".py", ".pyw",
		".mjs", ".cjs", ".js", ".ts", ".mts", ".cts",
		".sh", ".bash", ".zsh", ".rb", ".pl", ".php", ".lua",
		".vbs", ".vbe", ".jse", ".wsf", ".wsh", ".hta":
		return true
	default:
		return false
	}
}

func isVerifiableExeExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".exe", ".com", ".msi", ".msp", ".scr", ".cpl", ".dll":
		return true
	default:
		return false
	}
}

func resolveEffectiveWorkdirPath(wsRoot, rawWorkdir string) string {
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	wd := strings.TrimSpace(rawWorkdir)
	if wd == "" || wd == "." {
		return wsReal
	}
	if !filepath.IsAbs(wd) {
		wd = filepath.Join(wsReal, wd)
	}
	if canon, err := sandbox.CanonicalExistingPath(wd); err == nil {
		return canon
	}
	return sandbox.ResolveRealishPath(wd)
}

func buildExecSpawnSpec(wsRoot, tempRoot, homeRoot, nodeDir, sessionID string, req contract.ExecStartRequest, externalDirs []string, escalated bool, timeout time.Duration, verifiedInv commandInvocation, protected []sandbox.ProtectedDir) sandbox.SpawnSpec {
	jobName := ""
	if escalated {
		jobName = `Local\Asterhand.Exec.` + sessionID
	}
	spec := sandbox.SpawnSpec{
		WorkspaceRoot:  wsRoot,
		TempRoot:       tempRoot,
		HomeRoot:       homeRoot,
		Command:        req.Command,
		Workdir:        req.Workdir,
		Env:            req.Env,
		BundledNodeDir: nodeDir,
		Timeout:        timeout,
		ProtectedDirs:  protected,
		Escalated:      escalated,
		ExternalDirs:   externalDirs,
		JobName:        jobName,
	}
	if verifiedInv.canDirectExec() {
		spec.DirectExe = verifiedInv.resolvedExe
		spec.DirectArgs = append([]string(nil), verifiedInv.argv[1:]...)
		spec.DirectRawArgs = verifiedInv.rawArgsTail
	}
	return spec
}

func extractVerifiableCodeCandidates(wsRoot, workdir, command string) ([]codeCandidate, error) {
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	wdReal := resolveEffectiveWorkdirPath(wsRoot, workdir)
	execKeys := extractExecutedTargetKeys(wdReal, command)
	byKey := map[string]int{}
	var out []codeCandidate

	for _, raw := range collectCommandTokenStrings(command) {
		cand, ok := normalizeCandidatePathToken(raw)
		if !ok {
			continue
		}
		full := cand
		if !filepath.IsAbs(full) {
			full = filepath.Join(wdReal, full)
		}
		clean := filepath.Clean(full)
		cleanKey := strings.ToLower(filepath.ToSlash(clean))
		cleanExt := filepath.Ext(clean)
		if !execKeys[cleanKey] && !isVerifiableScriptExt(cleanExt) && !isVerifiableExeExt(cleanExt) {
			continue
		}
		lexInside := sandbox.PathWithin(clean, wsReal)
		realPath := sandbox.ResolveRealishPath(clean)
		realInside := sandbox.PathWithin(realPath, wsReal)
		if lexInside && !realInside {
			return nil, contract.Fail("unsafe_links_detected")
		}
		if linfo, lerr := os.Lstat(clean); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return nil, contract.Fail("unsafe_links_detected")
		}

		realKey := strings.ToLower(filepath.ToSlash(realPath))
		isExecuted := execKeys[cleanKey] || execKeys[realKey]
		ext := filepath.Ext(realPath)
		isExe := isVerifiableExeExt(ext)
		isScript := isVerifiableScriptExt(ext) || (isExecuted && !isExe)
		if !isScript && !isExe {
			continue
		}

		st, statErr := os.Lstat(realPath)
		exists := false
		if statErr != nil {
			if !os.IsNotExist(statErr) {
				continue
			}
			if !realInside && !isExecuted {
				continue
			}
			if strings.ContainsAny(cand, " \t'\"=;|&<>()*?{}`") {
				continue
			}
		} else {
			if st.Mode()&os.ModeSymlink != 0 {
				return nil, contract.Fail("unsafe_links_detected")
			}
			if !st.Mode().IsRegular() {
				continue
			}
			exists = true
		}

		if idx, seen := byKey[realKey]; seen {
			out[idx].isExecuted = out[idx].isExecuted || isExecuted
			out[idx].isScript = out[idx].isScript || isScript
			continue
		}
		byKey[realKey] = len(out)
		out = append(out, codeCandidate{
			path:       realPath,
			exists:     exists,
			isScript:   isScript,
			isExe:      isExe,
			isExecuted: isExecuted,
		})
	}
	return out, nil
}

func openVerifyAndHashCodeFile(path string, isScript bool, insideWS bool) (*openedCodeFile, []byte, error) {
	f, canon, size, modNano, err := sandbox.OpenSharedReadLocked(path)
	if err != nil {
		return nil, nil, err
	}
	maxBytes := int64(contract.MaxVerifiableExeBytes)
	overErr := "approval_tampered"
	if isScript {
		maxBytes = contract.MaxVerifiableScriptBytes
		overErr = "script_unverifiable"
	} else if !insideWS && size > maxBytes {
		_ = f.Close()
		return &openedCodeFile{canon: canon, size: size, modNano: modNano}, nil, nil
	}
	if size > maxBytes {
		_ = f.Close()
		return nil, nil, contract.Fail(overErr)
	}
	if isScript {
		data, rErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if rErr != nil {
			_ = f.Close()
			return nil, nil, contract.Fail("io_error")
		}
		if int64(len(data)) > maxBytes {
			_ = f.Close()
			return nil, nil, contract.Fail(overErr)
		}
		sum := sha256.Sum256(data)
		return &openedCodeFile{
			file: f, canon: canon, size: int64(len(data)), modNano: modNano, sha256: hex.EncodeToString(sum[:]),
		}, data, nil
	}
	h := sha256.New()
	n, cErr := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if cErr != nil {
		_ = f.Close()
		return nil, nil, contract.Fail("io_error")
	}
	if n > maxBytes {
		_ = f.Close()
		return nil, nil, contract.Fail(overErr)
	}
	return &openedCodeFile{
		file: f, canon: canon, size: n, modNano: modNano, sha256: hex.EncodeToString(h.Sum(nil)),
	}, nil, nil
}

func inspectReferencedScripts(wsRoot, tempRoot, workdir, command string, protected []sandbox.ProtectedDir) error {
	cands, err := extractVerifiableCodeCandidates(wsRoot, workdir, command)
	if err != nil {
		return err
	}
	for _, c := range cands {
		if !c.exists || !c.isScript {
			continue
		}
		opened, data, err := openVerifyAndHashCodeFile(c.path, true, sandbox.PathWithin(c.path, wsRoot))
		if opened != nil && opened.file != nil {
			_ = opened.file.Close()
		}
		if err != nil {
			return err
		}
		text := string(data)
		if sandbox.CheckElevationVerbs(text) {
			return contract.Fail("elevation_verb_denied")
		}
		if _, bad := sandbox.CheckSensitiveReferencesAt(text, wsRoot, tempRoot, workdir, protected); bad {
			return contract.Fail("sensitive_path_denied")
		}
	}
	return nil
}

func captureTicketSnapshot(wsRoot string, req contract.ExecStartRequest, extDirs []string, inv commandInvocation) (ticketSnapshot, error) {
	snap := ticketSnapshot{
		workdir:      resolveEffectiveWorkdirPath(wsRoot, req.Workdir),
		externalDirs: canonicalSortedDirs(extDirs),
		scriptHashes: map[string]string{},
		absentPaths:  map[string]bool{},
	}
	if inv.resolvedExe != "" {
		opened, _, err := openVerifyAndHashCodeFile(inv.resolvedExe, false, inv.insideWS)
		if opened != nil && opened.file != nil {
			_ = opened.file.Close()
		}
		if err != nil {
			return ticketSnapshot{}, contract.Fail("approval_tampered")
		}
		snap.exePath = opened.canon
		snap.exeSize = opened.size
		snap.exeModNano = opened.modNano
		snap.exeSHA256 = opened.sha256
	}
	cands, err := extractVerifiableCodeCandidates(wsRoot, snap.workdir, req.Command)
	if err != nil {
		return ticketSnapshot{}, err
	}
	for _, c := range cands {
		if !c.exists {
			snap.absentPaths[filepath.Clean(c.path)] = true
			continue
		}
		opened, _, err := openVerifyAndHashCodeFile(c.path, c.isScript, sandbox.PathWithin(c.path, wsRoot))
		if opened != nil && opened.file != nil {
			_ = opened.file.Close()
		}
		if err != nil {
			return ticketSnapshot{}, err
		}
		if opened != nil && opened.sha256 != "" {
			snap.scriptHashes[opened.canon] = opened.sha256
		}
	}
	return snap, nil
}

func canonicalSortedDirs(dirs []string) []string {
	out := make([]string, len(dirs))
	for i, d := range dirs {
		if canon, err := sandbox.CanonicalExistingPath(d); err == nil {
			out[i] = canon
		} else {
			out[i] = sandbox.ResolveRealishPath(d)
		}
	}
	sort.Strings(out)
	return out
}

func closeLockedHandles(closers []io.Closer) {
	for _, c := range closers {
		if c != nil {
			_ = c.Close()
		}
	}
}

func (m *Manager) verifyAndLockPreSpawn(req contract.ExecStartRequest, extDirs []string, escalated bool, expectedExe string, tk *approvalTicket, skipStaticCmdScan bool, homeRoot, nodeDir string) (commandInvocation, []io.Closer, error) {
	wsRoot := m.host.WorkspaceRoot()
	protected := m.host.ProtectedDirs(homeRoot)
	var locked []io.Closer
	failCode := func(err error) error {
		closeLockedHandles(locked)
		if tk != nil {
			return contract.Fail("approval_tampered")
		}
		return err
	}
	if !skipStaticCmdScan {
		if sandbox.CheckElevationVerbs(req.Command) {
			return commandInvocation{}, nil, failCode(contract.Fail("elevation_verb_denied"))
		}
		if _, bad := sandbox.CheckSensitiveReferencesAt(req.Command, wsRoot, m.tempRoot, req.Workdir, protected); bad {
			return commandInvocation{}, nil, failCode(contract.Fail("sensitive_path_denied"))
		}
		if err := checkEnvProtectedPaths(req.Env, wsRoot, m.tempRoot, req.Workdir, protected); err != nil {
			return commandInvocation{}, nil, failCode(err)
		}
	}

	nowInv := parseCommandInvocation(req.Command, req.Workdir, wsRoot, nodeDir)
	wdReal := resolveEffectiveWorkdirPath(wsRoot, req.Workdir)
	curHashes, exeMeta, candLocks, err := m.verifyAndLockCandidates(wsRoot, req.Command, wdReal, nowInv.resolvedExe, tk != nil, skipStaticCmdScan, protected)
	locked = append(locked, candLocks...)
	if err != nil {
		return commandInvocation{}, nil, failCode(err)
	}
	exeMeta, exeLock, err := lockResolvedExeIfNeeded(nowInv, exeMeta)
	if exeLock != nil {
		locked = append(locked, exeLock)
	}
	if err != nil {
		return commandInvocation{}, nil, failCode(err)
	}

	if tk != nil {
		if err := m.verifyTicketSnapshotAgainstCurrent(wsRoot, tk, nowInv, wdReal, exeMeta, curHashes, protected); err != nil {
			closeLockedHandles(locked)
			return commandInvocation{}, nil, err
		}
	}
	if escalated {
		if err := m.verifyEscalatedSpawnTarget(wsRoot, req, extDirs, expectedExe, nowInv, protected); err != nil {
			closeLockedHandles(locked)
			return commandInvocation{}, nil, err
		}
	}
	return nowInv, locked, nil
}

func (m *Manager) verifyAndLockCandidates(wsRoot, command, wdReal, resolvedExe string, fromTicket, skipStaticCmdScan bool, protected []sandbox.ProtectedDir) (map[string]string, *openedCodeFile, []io.Closer, error) {
	cands, err := extractVerifiableCodeCandidates(wsRoot, wdReal, command)
	if err != nil {
		return nil, nil, nil, err
	}
	curHashes := map[string]string{}
	var exeMeta *openedCodeFile
	var locked []io.Closer
	failAndClose := func(err error) (map[string]string, *openedCodeFile, []io.Closer, error) {
		closeLockedHandles(locked)
		return nil, nil, nil, err
	}
	for _, c := range cands {
		if !c.exists {
			continue
		}
		opened, data, err := openVerifyAndHashCodeFile(c.path, c.isScript, sandbox.PathWithin(c.path, wsRoot))
		if err != nil {
			if opened != nil && opened.file != nil {
				_ = opened.file.Close()
			}
			return failAndClose(err)
		}
		if opened != nil && opened.sha256 != "" {
			curHashes[opened.canon] = opened.sha256
		}
		if c.isScript && len(data) > 0 && (!skipStaticCmdScan || c.isExecuted || fromTicket) {
			text := string(data)
			if sandbox.CheckElevationVerbs(text) {
				if opened.file != nil {
					_ = opened.file.Close()
				}
				return failAndClose(contract.Fail("elevation_verb_denied"))
			}
			if _, bad := sandbox.CheckSensitiveReferencesAt(text, wsRoot, m.tempRoot, wdReal, protected); bad {
				if opened.file != nil {
					_ = opened.file.Close()
				}
				return failAndClose(contract.Fail("sensitive_path_denied"))
			}
		}
		isExeMatch := resolvedExe != "" && opened != nil && pathsEqualOS(opened.canon, resolvedExe)
		shouldHoldLock := opened != nil && opened.file != nil && !isSystemCriticalOrRoot(filepath.Dir(opened.canon)) && (c.isExecuted || isExeMatch)
		if isExeMatch {
			exeMeta = opened
		}
		if shouldHoldLock {
			locked = append(locked, opened.file)
		} else if opened != nil && opened.file != nil {
			_ = opened.file.Close()
		}
	}
	return curHashes, exeMeta, locked, nil
}

func lockResolvedExeIfNeeded(nowInv commandInvocation, exeMeta *openedCodeFile) (*openedCodeFile, io.Closer, error) {
	if nowInv.resolvedExe == "" || exeMeta != nil {
		return exeMeta, nil, nil
	}
	openedExe, _, err := openVerifyAndHashCodeFile(nowInv.resolvedExe, false, nowInv.insideWS)
	if err != nil {
		if openedExe != nil && openedExe.file != nil {
			_ = openedExe.file.Close()
		}
		return nil, nil, err
	}
	if openedExe != nil && openedExe.file != nil && (nowInv.insideWS || !isSystemCriticalOrRoot(filepath.Dir(openedExe.canon))) {
		return openedExe, openedExe.file, nil
	}
	if openedExe != nil && openedExe.file != nil {
		_ = openedExe.file.Close()
	}
	return openedExe, nil, nil
}

func (m *Manager) verifyEscalatedSpawnTarget(wsRoot string, req contract.ExecStartRequest, extDirs []string, expectedExe string, nowInv commandInvocation, protected []sandbox.ProtectedDir) error {
	if expectedExe != "" && !pathsEqualOS(expectedExe, nowInv.resolvedExe) {
		return contract.Fail("approval_tampered")
	}
	nowDirs, err := deriveExternalDirectories(wsRoot, m.tempRoot, req, nowInv, protected)
	if err != nil {
		return err
	}
	if extDirs != nil && !allDirsWithin(nowDirs, extDirs) {
		return contract.Fail("approval_tampered")
	}
	_, err = sandbox.ResolveEscalatedWorkdir(wsRoot, req.Workdir, extDirs, extDirs == nil, protected)
	return err
}

func (m *Manager) verifyTicketSnapshotAgainstCurrent(wsRoot string, tk *approvalTicket, nowInv commandInvocation, curWorkdir string, exeMeta *openedCodeFile, curHashes map[string]string, protected []sandbox.ProtectedDir) error {
	nowDirs, err := deriveExternalDirectories(wsRoot, m.tempRoot, tk.req, nowInv, protected)
	if err != nil {
		return contract.Fail("approval_tampered")
	}
	curDirs := canonicalSortedDirs(nowDirs)
	expected := tk.snapshot
	if !pathsEqualOS(expected.workdir, curWorkdir) || len(expected.externalDirs) != len(curDirs) {
		return contract.Fail("approval_tampered")
	}
	for i := range expected.externalDirs {
		if !pathsEqualOS(expected.externalDirs[i], curDirs[i]) {
			return contract.Fail("approval_tampered")
		}
	}
	if expected.exePath != "" {
		if exeMeta == nil || !pathsEqualOS(expected.exePath, exeMeta.canon) ||
			expected.exeSize != exeMeta.size || expected.exeModNano != exeMeta.modNano || expected.exeSHA256 != exeMeta.sha256 {
			return contract.Fail("approval_tampered")
		}
	} else if nowInv.resolvedExe != "" {
		return contract.Fail("approval_tampered")
	}
	if len(expected.scriptHashes) != len(curHashes) {
		return contract.Fail("approval_tampered")
	}
	for path, wantHash := range expected.scriptHashes {
		if curHashes[path] != wantHash {
			return contract.Fail("approval_tampered")
		}
	}
	for path := range expected.absentPaths {
		if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
			return contract.Fail("approval_tampered")
		}
	}
	return nil
}

func allDirsWithin(dirs, allowed []string) bool {
	for _, d := range dirs {
		covered := false
		for _, a := range allowed {
			if sandbox.PathWithin(d, a) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func PathsEqualOS(a, b string) bool { return pathsEqualOS(a, b) }

func pathsEqualOS(a, b string) bool {
	if a == "" && b == "" {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
