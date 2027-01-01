package devtool

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

const iso8601UTC = "2006-01-02T15:04:05.0000000Z"

// AppReceipt represents the schema-1 local-build.json receipt written beside a built application.
type AppReceipt struct {
	Schema        int          `json:"schema"`
	Kind          string       `json:"kind"`
	Version       string       `json:"version"`
	SourceSHA256  string       `json:"source_sha256"`
	DependencyKey string       `json:"dependency_key"`
	Files         []FileDigest `json:"files"`
}

// AppIndexEntry tracks one cached application directory inside applications-index.json.
type AppIndexEntry struct {
	Directory   string `json:"directory"`
	SHA256      string `json:"sha256"`
	LastUsedUTC string `json:"last_used_utc"`
	LastUsedSeq int64  `json:"last_used_seq"`
}

// AppIndex represents the schema-2 applications-index.json file.
type AppIndex struct {
	Schema  int                      `json:"schema"`
	Seq     int64                    `json:"seq"`
	Entries map[string]AppIndexEntry `json:"entries"`
}

// FindAppResult is the structured result of FindApp.
type FindAppResult struct {
	Found          bool   `json:"found"`
	Directory      string `json:"directory"`
	Source         string `json:"source,omitempty"`
	RejectedReason string `json:"rejected_reason,omitempty"`
}

// SaveAppResult is the structured result of SaveApp.
type SaveAppResult struct {
	Saved     bool     `json:"saved"`
	Key       string   `json:"key"`
	Directory string   `json:"directory"`
	Seq       int64    `json:"seq"`
	Evicted   []string `json:"evicted"`
	Warnings  []string `json:"warnings"`
}

var appKeyRe = regexp.MustCompile(`^[a-fA-F0-9]{64}(?:[a-fA-F0-9]{64})?-[a-fA-F0-9]{64}$`)

// TestAppKey reports whether key matches the allowed local application cache key syntax.
func TestAppKey(key string) bool {
	return appKeyRe.MatchString(key)
}

// GetManagedAppDir validates key and returns the managed directory path under <workspace>/applications/<key>.
func GetManagedAppDir(workspace, key string) (string, error) {
	if !TestAppKey(key) {
		return "", fmt.Errorf("Invalid local application cache key: %s", key)
	}
	return AssertCacheSubpath(workspace, "applications/"+key, KindDirectory)
}

// ListAppFiles recursively lists all regular files in dir except local-build.json, rejecting reparse points.
func ListAppFiles(dir string) ([]string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := TrimPathEnd(filepath.Clean(absDir))
	manifestPath := filepath.Join(root, "local-build.json")

	var files []string
	stack := []string{root}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(current)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			entryPath := filepath.Join(current, entry.Name())
			meta, err := lstatNoFollow(entryPath)
			if err != nil {
				return nil, err
			}
			if meta.isReparse {
				return nil, fmt.Errorf("Unexpected application reparse point: %s", entryPath)
			}
			if meta.isDir {
				stack = append(stack, entryPath)
				continue
			}
			if !PathEqual(entryPath, manifestPath) {
				files = append(files, entryPath)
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

// NewAppReceipt binds the management host to the input host's build identity
// before publishing local-build.json (schema 1).
func NewAppReceipt(dir, source, dependencyKey string) (*AppReceipt, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := TrimPathEnd(filepath.Clean(absDir))
	identityRaw, err := os.ReadFile(filepath.Join(root, bundleverify.InputHostManifest))
	if err != nil {
		return nil, err
	}
	var identity struct {
		Version      string `json:"version"`
		SourceSHA256 string `json:"source_sha256"`
	}
	if err := json.Unmarshal(identityRaw, &identity); err != nil {
		return nil, err
	}
	if identity.Version == "" || !strings.EqualFold(identity.SourceSHA256, source) {
		return nil, errors.New("Application source identity mismatch.")
	}
	filePaths, err := ListAppFiles(root)
	if err != nil {
		return nil, err
	}
	if err := checkAppManagementHost(root, identity.Version, source); err != nil {
		return nil, err
	}
	digests := make([]FileDigest, 0, len(filePaths))
	for _, p := range filePaths {
		d, err := ComputeFileDigest(root, p)
		if err != nil {
			return nil, err
		}
		digests = append(digests, d)
	}
	receipt := &AppReceipt{
		Schema:        1,
		Kind:          "local-application",
		Version:       identity.Version,
		SourceSHA256:  source,
		DependencyKey: dependencyKey,
		Files:         digests,
	}
	if err := WriteRecord(receipt, filepath.Join(root, "local-build.json")); err != nil {
		return nil, err
	}
	return receipt, nil
}

// ReadAppIndex loads applications-index.json (schema 2), adopts valid orphan directories
// under applications/, and compacts sequence numbers on near-wraparound.
func ReadAppIndex(workspace string) (*AppIndex, error) {
	appsDir, err := AssertCacheSubpath(workspace, "applications", KindDirectory)
	if err != nil {
		return nil, err
	}
	indexPath, err := AssertCacheSubpath(workspace, "applications-index.json", KindFile)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]AppIndexEntry)
	nextSeq := int64(0)

	if raw, readErr := os.ReadFile(indexPath); readErr == nil {
		var doc struct {
			Schema  int                        `json:"schema"`
			Seq     int64                      `json:"seq"`
			Entries map[string]json.RawMessage `json:"entries"`
		}
		if json.Unmarshal(stripUTF8BOM(raw), &doc) == nil && doc.Schema == 2 && doc.Entries != nil {
			nextSeq = doc.Seq
			for k, rawEntry := range doc.Entries {
				if !TestAppKey(k) {
					continue
				}
				var val AppIndexEntry
				if json.Unmarshal(rawEntry, &val) != nil {
					continue
				}
				if val.Directory == "" || !sha256HexRe.MatchString(val.SHA256) {
					continue
				}
				dirAbs, absErr := filepath.Abs(val.Directory)
				if absErr != nil {
					continue
				}
				dirFull := TrimPathEnd(filepath.Clean(dirAbs))
				if TestPathInside(dirFull, appsDir) {
					dirFull = TrimPathEnd(filepath.Join(appsDir, k))
				}
				if val.LastUsedSeq > nextSeq {
					nextSeq = val.LastUsedSeq
				}
				entries[k] = AppIndexEntry{
					Directory:   dirFull,
					SHA256:      strings.ToLower(val.SHA256),
					LastUsedUTC: val.LastUsedUTC,
					LastUsedSeq: val.LastUsedSeq,
				}
			}
		}
	}

	adoptOrphanAppDirs(appsDir, entries)
	nextSeq = compactSeqIfNeeded(entries, nextSeq)
	return &AppIndex{
		Schema:  2,
		Seq:     nextSeq,
		Entries: entries,
	}, nil
}

func adoptOrphanAppDirs(appsDir string, entries map[string]AppIndexEntry) {
	dirEntries, err := os.ReadDir(appsDir)
	if err != nil {
		return
	}
	for _, child := range dirEntries {
		name := child.Name()
		if !TestAppKey(name) {
			continue
		}
		if _, _, exists := lookupAppEntry(entries, name); exists {
			continue
		}
		childPath := filepath.Join(appsDir, name)
		meta, err := lstatNoFollow(childPath)
		if err != nil || meta.isReparse || !meta.isDir {
			continue
		}
		sha := strings.Repeat("0", 64)
		manifest := filepath.Join(childPath, "local-build.json")
		if mMeta, mErr := lstatNoFollow(manifest); mErr == nil && !mMeta.isDir && !mMeta.isReparse {
			if sum, _, hErr := hashFileSHA256(manifest); hErr == nil {
				sha = sum
			}
		}
		utc := ""
		if info, sErr := os.Stat(childPath); sErr == nil {
			utc = info.ModTime().UTC().Format(iso8601UTC)
		}
		entries[name] = AppIndexEntry{
			Directory:   TrimPathEnd(childPath),
			SHA256:      sha,
			LastUsedUTC: utc,
			LastUsedSeq: 0,
		}
	}
}

func compactSeqIfNeeded(entries map[string]AppIndexEntry, nextSeq int64) int64 {
	if nextSeq < math.MaxInt64-1024 {
		return nextSeq
	}
	keys := sortedAppKeysByLRU(entries, "")
	var compacted int64
	for _, k := range keys {
		compacted++
		e := entries[k]
		e.LastUsedSeq = compacted
		entries[k] = e
	}
	return compacted
}

// WriteAppIndex atomically writes schema-2 applications-index.json.
func WriteAppIndex(workspace string, idx *AppIndex) error {
	indexPath, err := AssertCacheSubpath(workspace, "applications-index.json", KindFile)
	if err != nil {
		return err
	}
	doc := AppIndex{
		Schema:  2,
		Seq:     idx.Seq,
		Entries: idx.Entries,
	}
	if doc.Entries == nil {
		doc.Entries = map[string]AppIndexEntry{}
	}
	return WriteRecord(doc, indexPath)
}

// TestAppRecord verifies a cached application record against workspace boundaries,
// local-build.json digest, identity, file checksums, and exact inventory count.
func TestAppRecord(workspace string, record AppIndexEntry, source, dependencyKey string) (string, error) {
	if record.Directory == "" {
		return "", errors.New("Missing application cache directory.")
	}
	rootAbs, err := filepath.Abs(record.Directory)
	if err != nil {
		return "", err
	}
	wsAbs, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	root := TrimPathEnd(filepath.Clean(rootAbs))
	wsFull := TrimPathEnd(filepath.Clean(wsAbs))
	if PathEqual(root, wsFull) || !TestPathInside(root, wsFull) {
		return "", errors.New("Application cache is outside its workspace.")
	}
	if err := AssertNoReparseSegments(root); err != nil {
		return "", err
	}
	manifestPath, _, err := AssertPlainFile(root, "local-build.json")
	if err != nil {
		return "", err
	}
	actualHash, _, err := hashFileSHA256(manifestPath)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(actualHash, record.SHA256) {
		return "", errors.New("Application receipt changed.")
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", err
	}
	var receipt AppReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return "", err
	}
	if receipt.Schema != 1 || receipt.Kind != "local-application" || receipt.Version == "" ||
		!strings.EqualFold(receipt.SourceSHA256, source) ||
		!strings.EqualFold(receipt.DependencyKey, dependencyKey) {
		return "", nil
	}
	if err := checkAppInventory(root, receipt); err != nil {
		return "", err
	}
	return root, nil
}

// Pre-management builds can have a valid receipt and exact inventory. Require
// the helper pair independently for both index and legacy lookups.
func checkAppInventory(root string, receipt AppReceipt) error {
	if err := AssertFileDigests(root, receipt.Files); err != nil {
		return err
	}
	actualFiles, err := ListAppFiles(root)
	if err != nil {
		return err
	}
	if len(actualFiles) != len(receipt.Files) {
		return errors.New("Unexpected application files.")
	}
	return checkAppManagementHost(root, receipt.Version, receipt.SourceSHA256)
}

func checkAppManagementHost(root, version, source string) error {
	host, err := bundleverify.VerifyManagementHost(root, version, source)
	if err != nil {
		return err
	}
	return host.Close()
}

// FindApp looks up a verified cached application in schema-2 index (updating LRU state)
// and falls back to legacy application.json when not present in the index.
func FindApp(workspace, source, dependencyKey string) (FindAppResult, error) {
	key := source + "-" + dependencyKey
	idx, err := ReadAppIndex(workspace)
	if err != nil {
		return FindAppResult{}, err
	}
	if existingKey, entry, ok := lookupAppEntry(idx.Entries, key); ok {
		root, testErr := TestAppRecord(workspace, entry, source, dependencyKey)
		if testErr != nil {
			delete(idx.Entries, existingKey)
			_ = WriteAppIndex(workspace, idx)
			return FindAppResult{Found: false, RejectedReason: testErr.Error()}, nil
		}
		if root != "" {
			idx.Seq++
			entry.LastUsedUTC = time.Now().UTC().Format(iso8601UTC)
			entry.LastUsedSeq = idx.Seq
			idx.Entries[existingKey] = entry
			if err := WriteAppIndex(workspace, idx); err != nil {
				return FindAppResult{}, err
			}
			return FindAppResult{Found: true, Directory: root, Source: "index"}, nil
		}
		return FindAppResult{Found: false}, nil
	}

	legacyPath, err := AssertCacheSubpath(workspace, "application.json", KindFile)
	if err != nil {
		return FindAppResult{}, err
	}
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		if winfs.IsNotExist(err) {
			return FindAppResult{Found: false}, nil
		}
		return FindAppResult{Found: false, RejectedReason: err.Error()}, nil
	}
	var legacyRecord AppIndexEntry
	if err := json.Unmarshal(raw, &legacyRecord); err != nil {
		return FindAppResult{Found: false, RejectedReason: err.Error()}, nil
	}
	root, testErr := TestAppRecord(workspace, legacyRecord, source, dependencyKey)
	if testErr != nil {
		return FindAppResult{Found: false, RejectedReason: testErr.Error()}, nil
	}
	if root != "" {
		return FindAppResult{Found: true, Directory: root, Source: "legacy"}, nil
	}
	return FindAppResult{Found: false}, nil
}

// SaveApp registers a built application directory in applications-index.json and performs
// LRU eviction of key-derived directories under applications/ while protecting retainedDirs.
func SaveApp(workspace, directory string, maxEntries int) (SaveAppResult, error) {
	dirAbs, err := filepath.Abs(directory)
	if err != nil {
		return SaveAppResult{}, err
	}
	dirFull := TrimPathEnd(filepath.Clean(dirAbs))
	if err := AssertNoReparseSegments(dirFull); err != nil {
		return SaveAppResult{}, err
	}
	manifestPath, _, err := AssertPlainFile(dirFull, "local-build.json")
	if err != nil {
		return SaveAppResult{}, err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return SaveAppResult{}, err
	}
	var receipt AppReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return SaveAppResult{}, err
	}
	key := receipt.SourceSHA256 + "-" + receipt.DependencyKey
	if !TestAppKey(key) {
		return SaveAppResult{}, fmt.Errorf("Invalid local application key: %s", key)
	}
	if err := checkAppInventory(dirFull, receipt); err != nil {
		return SaveAppResult{}, err
	}
	hash, _, err := hashFileSHA256(manifestPath)
	if err != nil {
		return SaveAppResult{}, err
	}

	idx, err := ReadAppIndex(workspace)
	if err != nil {
		return SaveAppResult{}, err
	}
	if existingKey, _, ok := lookupAppEntry(idx.Entries, key); ok && existingKey != key {
		delete(idx.Entries, existingKey)
	}
	idx.Seq++
	idx.Entries[key] = AppIndexEntry{
		Directory:   dirFull,
		SHA256:      hash,
		LastUsedUTC: time.Now().UTC().Format(iso8601UTC),
		LastUsedSeq: idx.Seq,
	}

	res := SaveAppResult{
		Saved:     true,
		Key:       key,
		Directory: dirFull,
		Seq:       idx.Seq,
		Evicted:   []string{},
		Warnings:  []string{},
	}

	if maxEntries > 0 && len(idx.Entries) > maxEntries {
		evicted, warnings, err := evictStaleApps(workspace, idx, key, dirFull, maxEntries)
		if err != nil {
			return SaveAppResult{}, err
		}
		res.Evicted = evicted
		res.Warnings = warnings
	}
	if err := WriteAppIndex(workspace, idx); err != nil {
		return SaveAppResult{}, err
	}
	return res, nil
}

func evictStaleApps(workspace string, idx *AppIndex, currentKey, currentDir string, maxEntries int) ([]string, []string, error) {
	appsDir, err := AssertCacheSubpath(workspace, "applications", KindDirectory)
	if err != nil {
		return nil, nil, err
	}
	ordered := sortedAppKeysByLRU(idx.Entries, currentKey)
	toEvictCount := len(idx.Entries) - maxEntries
	if toEvictCount > len(ordered) {
		toEvictCount = len(ordered)
	}
	evictKeys := ordered[:toEvictCount]
	evictSet := make(map[string]bool, len(evictKeys))
	for _, k := range evictKeys {
		evictSet[k] = true
	}

	retainedDirs := map[string]bool{
		PathKey(currentDir):                         true,
		PathKey(filepath.Join(appsDir, currentKey)): true,
	}
	for keepKey, entry := range idx.Entries {
		if evictSet[keepKey] {
			continue
		}
		retainedDirs[PathKey(filepath.Join(appsDir, keepKey))] = true
		if abs, absErr := filepath.Abs(entry.Directory); absErr == nil {
			retainedDirs[PathKey(filepath.Clean(abs))] = true
		}
	}

	evicted := []string{}
	warnings := []string{}
	for _, evictKey := range evictKeys {
		derivedDir, err := GetManagedAppDir(workspace, evictKey)
		if err != nil {
			e := idx.Entries[evictKey]
			e.LastUsedSeq = 0
			idx.Entries[evictKey] = e
			warnings = append(warnings, fmt.Sprintf("Could not evict stale application cache for '%s' (retained for retry): %v", evictKey, err))
			continue
		}
		derivedDir = TrimPathEnd(derivedDir)
		if retainedDirs[PathKey(derivedDir)] {
			delete(idx.Entries, evictKey)
			evicted = append(evicted, evictKey)
			continue
		}
		if _, statErr := lstatNoFollow(derivedDir); statErr == nil {
			if rmErr := RemoveCacheTree(derivedDir, appsDir); rmErr != nil {
				e := idx.Entries[evictKey]
				e.LastUsedSeq = 0
				idx.Entries[evictKey] = e
				warnings = append(warnings, fmt.Sprintf("Could not evict stale application cache for '%s' (retained for retry): %v", evictKey, rmErr))
				continue
			}
		} else if !winfs.IsNotExist(statErr) {
			e := idx.Entries[evictKey]
			e.LastUsedSeq = 0
			idx.Entries[evictKey] = e
			warnings = append(warnings, fmt.Sprintf("Could not evict stale application cache for '%s' (retained for retry): %v", evictKey, statErr))
			continue
		}
		delete(idx.Entries, evictKey)
		evicted = append(evicted, evictKey)
	}
	return evicted, warnings, nil
}

func lookupAppEntry(entries map[string]AppIndexEntry, key string) (string, AppIndexEntry, bool) {
	if entry, ok := entries[key]; ok {
		return key, entry, true
	}
	for k, v := range entries {
		if strings.EqualFold(k, key) {
			return k, v, true
		}
	}
	return "", AppIndexEntry{}, false
}

func sortedAppKeysByLRU(entries map[string]AppIndexEntry, excludeKey string) []string {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		if excludeKey != "" && strings.EqualFold(k, excludeKey) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ei, ej := entries[keys[i]], entries[keys[j]]
		if ei.LastUsedSeq != ej.LastUsedSeq {
			return ei.LastUsedSeq < ej.LastUsedSeq
		}
		if ei.LastUsedUTC != ej.LastUsedUTC {
			return ei.LastUsedUTC < ej.LastUsedUTC
		}
		return keys[i] < keys[j]
	})
	return keys
}
