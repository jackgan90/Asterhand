package devtool

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// GoToolchainReceipt is the schema-2 toolchain-receipt.json persisted for a cached Go toolchain.
type GoToolchainReceipt struct {
	Schema        int          `json:"schema"`
	Version       string       `json:"version"`
	ArchiveSHA256 string       `json:"archive_sha256"`
	Files         []FileDigest `json:"files"`
}

// FindGoResult is the structured result of FindGoToolchain.
type FindGoResult struct {
	Found      bool   `json:"found"`
	Executable string `json:"executable"`
}

// ImportGoResult is the structured result of ImportLegacyGo.
type ImportGoResult struct {
	Imported   bool     `json:"imported"`
	Executable string   `json:"executable"`
	SourceZip  string   `json:"source_zip,omitempty"`
	Warnings   []string `json:"warnings"`
}

// ImportCacheResult is the structured result of ImportLegacyGoCache.
type ImportCacheResult struct {
	Imported    bool     `json:"imported"`
	Source      string   `json:"source,omitempty"`
	Destination string   `json:"destination,omitempty"`
	Warnings    []string `json:"warnings"`
}

// ResolveLegacyRepoRoots discovers the current repository root plus (when running inside
// a git worktree) its main worktree root, excluding sibling worktrees and raw separate git dirs.
func ResolveLegacyRepoRoots(repository string) []string {
	absRepo, err := filepath.Abs(repository)
	if err != nil {
		absRepo = repository
	}
	primary := TrimPathEnd(filepath.Clean(absRepo))
	seen := map[string]bool{PathKey(primary): true}
	roots := []string{primary}

	gitExe, err := exec.LookPath("git")
	if err != nil {
		return roots
	}
	commonCanon := gitCanonicalCommonDir(gitExe, primary)
	if commonCanon == "" {
		return roots
	}

	tryAddMain := func(candidate string) bool {
		if candidate == "" {
			return false
		}
		candAbs, err := filepath.Abs(candidate)
		if err != nil {
			return false
		}
		candFull := TrimPathEnd(filepath.Clean(candAbs))
		if PathEqual(candFull, commonCanon) {
			return false
		}
		meta, err := lstatNoFollow(candFull)
		if err != nil || !meta.isDir {
			return false
		}
		if _, err := lstatNoFollow(filepath.Join(candFull, ".git")); err != nil {
			return false
		}
		if err := AssertNoReparseSegments(candFull); err != nil {
			return false
		}
		candCommon := gitCanonicalCommonDir(gitExe, candFull)
		if candCommon == "" || !PathEqual(candCommon, commonCanon) {
			return false
		}
		key := PathKey(candFull)
		if !seen[key] {
			seen[key] = true
			roots = append(roots, candFull)
		}
		return true
	}

	if wtVal, ok := gitFirstOutputLine(gitExe, primary, "config", "--get", "core.worktree"); ok {
		wtPath := wtVal
		if !filepath.IsAbs(wtPath) {
			wtPath = filepath.Join(commonCanon, wtPath)
		}
		if tryAddMain(wtPath) {
			return roots
		}
	}

	out, err := exec.Command(gitExe, "-C", primary, "worktree", "list", "--porcelain").Output()
	if err == nil {
		lines := append(strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "")
		firstPath := ""
		firstBare := false
		for _, line := range lines {
			if strings.HasPrefix(line, "worktree ") {
				firstPath = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
				firstBare = false
			} else if line == "bare" {
				firstBare = true
			} else if line == "" {
				if firstPath != "" && !firstBare {
					tryAddMain(firstPath)
				}
				break
			}
		}
	}
	return roots
}

func gitCanonicalCommonDir(gitExe, worktreePath string) string {
	line, ok := gitFirstOutputLine(gitExe, worktreePath, "rev-parse", "--git-common-dir")
	if !ok {
		return ""
	}
	abs := line
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(worktreePath, abs)
	}
	canon, err := CanonicalPath(abs)
	if err != nil {
		return ""
	}
	return canon
}

func gitFirstOutputLine(gitExe, dir string, args ...string) (string, bool) {
	cmdArgs := append([]string{"-C", dir}, args...)
	out, err := exec.Command(gitExe, cmdArgs...).Output()
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed, true
		}
	}
	return "", false
}

// TestGoVersion runs `<executable> version` with GOTOOLCHAIN=local and checks for expectedVersion.
func TestGoVersion(executable, expectedVersion string) bool {
	if executable == "" || expectedVersion == "" {
		return false
	}
	cmd := exec.Command(executable, "version")
	cmd.Env = withEnvVar(os.Environ(), "GOTOOLCHAIN", "local")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	pattern := `go` + regexp.QuoteMeta(expectedVersion) + `\s`
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return re.Match(out)
}

func withEnvVar(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	prefix := key + "="
	replaced := false
	for _, entry := range env {
		match := strings.HasPrefix(entry, prefix)
		if runtime.GOOS == "windows" {
			match = len(entry) >= len(prefix) && strings.EqualFold(entry[:len(prefix)], prefix)
		}
		if match {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

// GoToolchainCriticalFiles lists VERSION, go.env (when present), and all regular files
// under bin/ and pkg/tool/ inside goRoot, rejecting any reparse points.
func GoToolchainCriticalFiles(goRoot string) ([]string, error) {
	absRoot, err := filepath.Abs(goRoot)
	if err != nil {
		return nil, err
	}
	root := TrimPathEnd(filepath.Clean(absRoot))
	var files []string
	for _, rel := range []string{"VERSION", "go.env"} {
		p := filepath.Join(root, rel)
		meta, err := lstatNoFollow(p)
		if err != nil {
			if winfs.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if meta.isReparse {
			return nil, fmt.Errorf("Unexpected reparse point in Go toolchain: %s", p)
		}
		if !meta.isDir {
			files = append(files, p)
		}
	}
	for _, sub := range []string{"bin", filepath.Join("pkg", "tool")} {
		dir := filepath.Join(root, sub)
		meta, err := lstatNoFollow(dir)
		if err != nil {
			if winfs.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if meta.isReparse {
			return nil, fmt.Errorf("Unexpected reparse point in Go toolchain: %s", dir)
		}
		if !meta.isDir {
			continue
		}
		stack := []string{dir}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			entries, err := os.ReadDir(cur)
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				entryPath := filepath.Join(cur, entry.Name())
				eMeta, err := lstatNoFollow(entryPath)
				if err != nil {
					return nil, err
				}
				if eMeta.isReparse {
					return nil, fmt.Errorf("Unexpected reparse point in Go toolchain: %s", entryPath)
				}
				if eMeta.isDir {
					stack = append(stack, entryPath)
				} else {
					files = append(files, entryPath)
				}
			}
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if runtime.GOOS == "windows" {
			li, lj := strings.ToLower(files[i]), strings.ToLower(files[j])
			if li != lj {
				return li < lj
			}
		}
		return files[i] < files[j]
	})
	return files, nil
}

// WriteGoToolchainReceipt creates schema-2 toolchain-receipt.json for toolchainDir.
func WriteGoToolchainReceipt(toolchainDir, version, archiveSHA256 string) (*GoToolchainReceipt, error) {
	absDir, err := filepath.Abs(toolchainDir)
	if err != nil {
		return nil, err
	}
	root := TrimPathEnd(filepath.Clean(absDir))
	goRoot := filepath.Join(root, "toolchain", "go")
	criticalPaths, err := GoToolchainCriticalFiles(goRoot)
	if err != nil {
		return nil, err
	}
	if len(criticalPaths) == 0 {
		return nil, errors.New("Go toolchain contains no verifiable critical files.")
	}
	digests := make([]FileDigest, 0, len(criticalPaths))
	for _, p := range criticalPaths {
		d, err := ComputeFileDigest(root, p)
		if err != nil {
			return nil, err
		}
		digests = append(digests, d)
	}
	receipt := &GoToolchainReceipt{
		Schema:        2,
		Version:       version,
		ArchiveSHA256: strings.ToLower(archiveSHA256),
		Files:         digests,
	}
	if err := WriteRecord(receipt, filepath.Join(root, "toolchain-receipt.json")); err != nil {
		return nil, err
	}
	return receipt, nil
}

// FindGoToolchain verifies a cached Go toolchain inside workspace and returns its go.exe path.
func FindGoToolchain(workspace, version, archiveSHA256 string, testVersionFn func(exe, ver string) bool) FindGoResult {
	if testVersionFn == nil {
		testVersionFn = TestGoVersion
	}
	relDir := "toolchains/go/" + version
	dir, err := AssertCacheSubpath(workspace, relDir, KindDirectory)
	if err != nil {
		return FindGoResult{}
	}
	if meta, err := lstatNoFollow(dir); err != nil || !meta.isDir || meta.isReparse {
		return FindGoResult{}
	}
	receiptPath, err := AssertCacheSubpath(workspace, relDir+"/toolchain-receipt.json", KindFile)
	if err != nil {
		return FindGoResult{}
	}
	exePath, err := AssertCacheSubpath(workspace, relDir+"/toolchain/go/bin/go.exe", KindFile)
	if err != nil {
		return FindGoResult{}
	}
	if meta, err := lstatNoFollow(receiptPath); err != nil || meta.isDir || meta.isReparse {
		return FindGoResult{}
	}
	if meta, err := lstatNoFollow(exePath); err != nil || meta.isDir || meta.isReparse {
		return FindGoResult{}
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return FindGoResult{}
	}
	var receipt GoToolchainReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return FindGoResult{}
	}
	expectedArchive := strings.ToLower(archiveSHA256)
	if receipt.Schema != 2 || receipt.Version != version || !strings.EqualFold(receipt.ArchiveSHA256, expectedArchive) {
		return FindGoResult{}
	}
	if err := AssertFileDigests(dir, receipt.Files); err != nil {
		return FindGoResult{}
	}
	criticalPaths, err := GoToolchainCriticalFiles(filepath.Join(dir, "toolchain", "go"))
	if err != nil || len(criticalPaths) != len(receipt.Files) {
		return FindGoResult{}
	}
	if !samePathSet(dir, criticalPaths, receipt.Files) {
		return FindGoResult{}
	}
	if !testVersionFn(exePath, version) {
		return FindGoResult{}
	}
	return FindGoResult{Found: true, Executable: exePath}
}

func samePathSet(root string, actualFullPaths []string, expected []FileDigest) bool {
	if len(actualFullPaths) != len(expected) {
		return false
	}
	actualSet := make(map[string]bool, len(actualFullPaths))
	for _, p := range actualFullPaths {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return false
		}
		key := filepath.ToSlash(rel)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		actualSet[key] = true
	}
	for _, d := range expected {
		key := d.Path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !actualSet[key] {
			return false
		}
	}
	return true
}

// CopyAndVerifyZipStream copies srcZip to a newly created dstZip in a single pass while verifying SHA-256.
func CopyAndVerifyZipStream(srcZip, dstZip, expectedSHA256 string) (bool, error) {
	in, err := os.Open(srcZip)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dstZip, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, hasher), in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstZip)
		return false, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstZip)
		return false, closeErr
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	return strings.EqualFold(actual, expectedSHA256), nil
}

// ExpandSafeZip extracts archivePath into destination, rejecting rooted paths, drive prefixes,
// symlinks, and directory-traversal entries.
func ExpandSafeZip(archivePath, destination string) error {
	destAbs, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	destFull := TrimPathEnd(filepath.Clean(destAbs))
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if err := extractZipEntry(entry, destFull); err != nil {
			return err
		}
	}
	return nil
}

func extractZipEntry(entry *zip.File, destFull string) error {
	name := entry.Name
	if strings.ContainsRune(name, ':') || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.IsAbs(name) {
		return errors.New("Unsafe path in Go archive.")
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Unsafe symlink entry in Go archive: %s", name)
	}
	normalized := strings.ReplaceAll(name, `\`, "/")
	target := filepath.Clean(filepath.Join(destFull, filepath.FromSlash(normalized)))
	if !TestPathInside(target, destFull) {
		return fmt.Errorf("Archive entry escapes destination: %s", name)
	}
	if strings.HasSuffix(normalized, "/") || entry.FileInfo().IsDir() {
		return os.MkdirAll(target, 0o755)
	}
	if PathEqual(target, destFull) {
		return fmt.Errorf("Archive entry escapes destination: %s", name)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, rc)
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// FindLegacyGoArchiveCandidates locates candidate go.zip files under out/local-install across legacyRoots.
func FindLegacyGoArchiveCandidates(version string, legacyRoots []string) []string {
	var candidates []string
	seen := make(map[string]bool)
	addCandidate := func(zipPath string) {
		meta, err := lstatNoFollow(zipPath)
		if err != nil || meta.isDir || meta.isReparse {
			return
		}
		k := PathKey(zipPath)
		if !seen[k] {
			seen[k] = true
			candidates = append(candidates, zipPath)
		}
	}
	for _, root := range legacyRoots {
		legacyLocal := filepath.Join(root, "out", "local-install")
		meta, err := lstatNoFollow(legacyLocal)
		if err != nil || !meta.isDir || meta.isReparse {
			continue
		}
		if err := AssertNoReparseSegments(legacyLocal); err != nil {
			continue
		}
		checkLegacyGoJSONHint(legacyLocal, version, addCandidate)
		entries, err := os.ReadDir(legacyLocal)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasPrefix(strings.ToLower(entry.Name()), "go-") {
				continue
			}
			dirPath := filepath.Join(legacyLocal, entry.Name())
			dMeta, err := lstatNoFollow(dirPath)
			if err != nil || !dMeta.isDir || dMeta.isReparse {
				continue
			}
			addCandidate(filepath.Join(dirPath, "go.zip"))
		}
	}
	return candidates
}

func checkLegacyGoJSONHint(legacyLocal, version string, addCandidate func(string)) {
	legacyRecord := filepath.Join(legacyLocal, "go.json")
	meta, err := lstatNoFollow(legacyRecord)
	if err != nil || meta.isDir || meta.isReparse {
		return
	}
	raw, err := os.ReadFile(legacyRecord)
	if err != nil {
		return
	}
	var cached struct {
		Version    string `json:"version"`
		Executable string `json:"executable"`
	}
	if json.Unmarshal(raw, &cached) != nil || cached.Version != version || cached.Executable == "" {
		return
	}
	exeFull, err := filepath.Abs(cached.Executable)
	if err != nil || !TestPathInside(exeFull, legacyLocal) {
		return
	}
	goDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(exeFull))))
	if goDir != "" && TestPathInside(goDir, legacyLocal) {
		addCandidate(filepath.Join(goDir, "go.zip"))
	}
}

// ImportLegacyGo imports a SHA-256-verified legacy go.zip archive into workspace/toolchains/go/<version>
// only when the versioned target directory does not already exist.
func ImportLegacyGo(workspace, version, archiveSHA256 string, legacyRoots []string, testVersionFn func(exe, ver string) bool) (ImportGoResult, error) {
	if testVersionFn == nil {
		testVersionFn = TestGoVersion
	}
	res := ImportGoResult{Warnings: []string{}}
	toolchainParent, err := AssertCacheSubpath(workspace, "toolchains/go", KindDirectory)
	if err != nil {
		return res, err
	}
	target, err := AssertCacheSubpath(workspace, "toolchains/go/"+version, KindDirectory)
	if err != nil {
		return res, err
	}
	if _, err := lstatNoFollow(target); err == nil {
		return res, nil
	}
	candidates := FindLegacyGoArchiveCandidates(version, legacyRoots)
	if len(candidates) == 0 {
		return res, nil
	}
	if err := os.MkdirAll(toolchainParent, 0o755); err != nil {
		return res, err
	}
	expectedHash := strings.ToLower(archiveSHA256)
	for _, zipPath := range candidates {
		exe, warn := tryImportOneLegacyGo(toolchainParent, target, zipPath, version, expectedHash, testVersionFn)
		if exe != "" {
			res.Imported = true
			res.Executable = exe
			res.SourceZip = zipPath
			return res, nil
		}
		if warn != "" {
			res.Warnings = append(res.Warnings, warn)
		}
	}
	return res, nil
}

func tryImportOneLegacyGo(toolchainParent, target, zipPath, version, expectedHash string, testVersionFn func(string, string) bool) (string, string) {
	staging := filepath.Join(toolchainParent, ".importing-"+version+"-"+randomHex16())
	cleanup := true
	defer func() {
		if cleanup {
			_ = RemoveCacheTree(staging, toolchainParent)
		}
	}()
	if err := AssertNoReparseSegments(zipPath); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	stagedZip := filepath.Join(staging, "go.zip")
	ok, err := CopyAndVerifyZipStream(zipPath, stagedZip, expectedHash)
	if err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	if !ok {
		return "", ""
	}
	if err := ExpandSafeZip(stagedZip, filepath.Join(staging, "toolchain")); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	if err := os.Remove(stagedZip); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	stagedExe := filepath.Join(staging, "toolchain", "go", "bin", "go.exe")
	if !testVersionFn(stagedExe, version) {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': Imported Go archive failed version check.", zipPath)
	}
	if _, err := WriteGoToolchainReceipt(staging, version, expectedHash); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	if _, err := lstatNoFollow(target); err == nil {
		return "", ""
	}
	if err := MoveDirectoryWithRetry(staging, target, "legacy Go toolchain"); err != nil {
		return "", fmt.Sprintf("Skipping legacy Go import from '%s': %v", zipPath, err)
	}
	cleanup = false
	return filepath.Join(target, "toolchain", "go", "bin", "go.exe"), ""
}

// ImportLegacyGoCache copies a non-empty legacy Go build or module cache into workspace
// while holding legacy out/local-install/.run.lock and preserving the original source directory.
func ImportLegacyGoCache(workspace, relativeTarget, relativeLegacy string, legacyRoots []string, label string) (ImportCacheResult, error) {
	if label == "" {
		label = "Go cache"
	}
	res := ImportCacheResult{Warnings: []string{}}
	destination, err := AssertCacheSubpath(workspace, relativeTarget, KindDirectory)
	if err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Skipping legacy %s import: %v", label, err))
		return res, nil
	}
	if _, err := lstatNoFollow(destination); err == nil {
		return res, nil
	}
	for _, root := range legacyRoots {
		imported, src, warn := tryImportLegacyCacheFromRoot(workspace, destination, root, relativeLegacy, label)
		if imported {
			res.Imported = true
			res.Source = src
			res.Destination = destination
			return res, nil
		}
		if warn != "" {
			res.Warnings = append(res.Warnings, warn)
		}
	}
	return res, nil
}

func tryImportLegacyCacheFromRoot(workspace, destination, root, relativeLegacy, label string) (bool, string, string) {
	legacyLocal := filepath.Join(root, "out", "local-install")
	if meta, err := lstatNoFollow(legacyLocal); err != nil || !meta.isDir || meta.isReparse {
		return false, "", ""
	}
	source := filepath.Join(root, filepath.FromSlash(relativeLegacy))
	if meta, err := lstatNoFollow(source); err != nil || !meta.isDir || meta.isReparse {
		return false, "", ""
	}
	if err := AssertNoReparseSegments(legacyLocal); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	if err := AssertNoReparseSegments(source); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	if !dirHasAnyEntry(source) {
		return false, "", ""
	}
	lockPath := filepath.Join(legacyLocal, ".run.lock")
	if err := AssertNoReparseSegments(lockPath); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	lockFile, err := openExclusiveLock(lockPath)
	if err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	defer lockFile.Close()

	if meta, err := lstatNoFollow(source); err != nil || !meta.isDir || meta.isReparse {
		return false, "", ""
	}
	if err := AssertNoReparseSegments(source); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	if !dirHasAnyEntry(source) {
		return false, "", ""
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	staging := destination + ".importing-" + randomHex16()
	cleanup := true
	defer func() {
		if cleanup {
			_ = RemoveCacheTree(staging, workspace)
		}
	}()
	if _, err := CopyCacheTree(source, staging, workspace); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	if _, err := lstatNoFollow(destination); err == nil {
		return false, "", ""
	}
	if err := MoveDirectoryWithRetry(staging, destination, "legacy "+label); err != nil {
		return false, "", fmt.Sprintf("Skipping legacy %s import from '%s': %v", label, root, err)
	}
	cleanup = false
	return true, source, ""
}

func dirHasAnyEntry(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return err == nil && len(names) > 0
}

func randomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
