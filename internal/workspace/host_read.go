package workspace

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
)

func resolveReadTarget(wsRoot, homeRoot, raw string, rootAllowed bool) (ReadTarget, error) {
	if !validHostReadPathText(raw) {
		return ReadTarget{}, fail("invalid_path")
	}
	name := strings.ReplaceAll(raw, "\\", "/")
	drive := hasLocalDrive(name)
	if strings.HasPrefix(name, "//") || (strings.Contains(name, ":") && (!drive || strings.Count(name, ":") > 1)) {
		return ReadTarget{}, fail("invalid_path")
	}
	home := name == "~" || strings.HasPrefix(name, "~/")
	if !home && !strings.HasPrefix(name, "~") && !filepath.IsAbs(name) && !strings.HasPrefix(name, "/") && !hasParentComponent(name) {
		return workspaceReadTarget(wsRoot, name, rootAllowed)
	}
	if strings.HasPrefix(name, "~") && !home {
		return ReadTarget{}, fail("invalid_path")
	}
	if err := validateReadComponents(name, drive, home); err != nil {
		return ReadTarget{}, err
	}
	abs, err := absoluteReadPath(wsRoot, name, home)
	if err != nil {
		return ReadTarget{}, err
	}
	wsReal := sandbox.ResolveRealishPath(wsRoot)
	for _, root := range []string{wsRoot, wsReal} {
		if root != "" && CoverageCoversPath(hostPathKey(root), CoverageSubtree, hostPathKey(abs)) {
			rel, err := filepath.Rel(root, abs)
			if err != nil {
				return ReadTarget{}, fail("invalid_path")
			}
			return workspaceReadTarget(wsRoot, filepath.ToSlash(rel), rootAllowed)
		}
	}
	boundary := newHostReadBoundary(wsReal, homeRoot)
	if boundary.isProtected(abs) {
		return ReadTarget{}, fail("sensitive_path_denied")
	}
	realish := sandbox.ResolveRealishPath(abs)
	if err := boundary.checkFinal(realish, "", ""); err != nil {
		return ReadTarget{}, err
	}
	return ReadTarget{Root: HostReadRoot, Key: hostPathKey(realish), Abs: filepath.ToSlash(abs), Canonical: filepath.ToSlash(realish)}, nil
}

func validHostReadPathText(name string) bool {
	return len(name) <= 1024 && utf8.ValidString(name) && !strings.ContainsFunc(name, func(r rune) bool {
		return r < 32 || r == 127
	})
}

func hasLocalDrive(name string) bool {
	if len(name) < 3 || name[1] != ':' || (name[2] != '/' && name[2] != '\\') {
		return false
	}
	letter := name[0] | 32
	return letter >= 'a' && letter <= 'z'
}

func hasParentComponent(name string) bool {
	return name == ".." || strings.HasPrefix(name, "../") || strings.HasSuffix(name, "/..") || strings.Contains(name, "/../")
}

func validateReadComponents(name string, drive, home bool) error {
	switch {
	case drive:
		name = name[3:]
	case home:
		name = strings.TrimPrefix(name, "~")
	}
	for _, part := range strings.Split(strings.Trim(name, "/"), "/") {
		if part != "" && part != "." && part != ".." {
			if _, err := relative(part, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func absoluteReadPath(wsRoot, name string, home bool) (string, error) {
	if home {
		userHome, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(userHome) {
			return "", fail("invalid_path")
		}
		name = filepath.Join(userHome, strings.TrimPrefix(strings.TrimPrefix(name, "~"), "/"))
	} else if !filepath.IsAbs(name) {
		if strings.HasPrefix(name, "/") || wsRoot == "" {
			return "", fail("invalid_path")
		}
		name = filepath.Join(wsRoot, name)
	}
	abs := filepath.Clean(name)
	if !localHostAbsolute(abs) {
		return "", fail("invalid_path")
	}
	return abs, nil
}

func workspaceReadTarget(wsRoot, name string, rootAllowed bool) (ReadTarget, error) {
	rel, err := relative(name, rootAllowed)
	if err != nil {
		return ReadTarget{}, err
	}
	if err := rejectShortAliasInRoot(wsRoot, rel); err != nil {
		return ReadTarget{}, err
	}
	return ReadTarget{Root: DefaultRoot, Key: pathKey(rel), Rel: rel}, nil
}

func (t ReadTarget) path() string {
	if t.Root == HostReadRoot {
		return t.Abs
	}
	return t.Rel
}

func (t ReadTarget) matches(root, key string) bool { return t.Root == root && t.Key == key }

func hostPathKey(name string) string { return strings.TrimRight(pathKey(name), "/") }

type hostReadBoundary struct {
	workspaceKey string
	protected    []string
}

func defaultProtectedDirs(homeRoot string) []sandbox.ProtectedDir {
	return sandbox.DefaultProtectedDirs(homeRoot, devnodes.ProtectedRoots()...)
}

func newHostReadBoundary(wsReal, homeRoot string) hostReadBoundary {
	b := hostReadBoundary{workspaceKey: hostPathKey(wsReal)}
	for _, dir := range defaultProtectedDirs(homeRoot) {
		b.protected = append(b.protected, hostPathKey(dir.Path))
	}
	if homeRoot != "" {
		if abs, err := filepath.Abs(homeRoot); err == nil {
			b.protected = append(b.protected, hostPathKey(abs))
		}
	}
	return b
}

func (b hostReadBoundary) isProtected(name string) bool {
	key := hostPathKey(name)
	for _, protected := range b.protected {
		if protected != "" && CoverageCoversPath(protected, CoverageSubtree, key) {
			return true
		}
	}
	return false
}

func (b hostReadBoundary) checkFinal(name, expectedKey, subtreeRootKey string) error {
	if !localHostAbsolute(name) {
		return fail("sensitive_path_denied")
	}
	key := hostPathKey(name)
	if b.workspaceKey != "" && CoverageCoversPath(b.workspaceKey, CoverageSubtree, key) {
		return fail("unsafe_link")
	}
	if b.isProtected(name) {
		return fail("sensitive_path_denied")
	}
	if (expectedKey != "" && key != expectedKey) ||
		(subtreeRootKey != "" && !CoverageCoversPath(subtreeRootKey, CoverageSubtree, key)) {
		return fail("unsafe_link")
	}
	return nil
}

type readAccess struct {
	ReadTarget
	homeRoot string
}

func (s *Service) enterReadCall(id, name string, effect Effect, rootAllowed bool) (*call, *schedEntry, readAccess, error) {
	s.mu.Lock()
	var tool string
	if c := s.callsByID[id]; c != nil {
		tool = c.entry.tool
	}
	home := s.homeRoot
	s.mu.Unlock()
	var target ReadTarget
	var err error
	if isReadOnlyFileTool(tool) {
		target, err = resolveReadTarget(s.root, home, name, rootAllowed)
	} else {
		var rel string
		rel, err = relative(name, rootAllowed)
		target = ReadTarget{Root: DefaultRoot, Key: pathKey(rel), Rel: rel}
	}
	if err != nil {
		return nil, nil, readAccess{}, err
	}
	c, e, err := s.enterCallIO(id, target.Root, target.Key, effect, false)
	return c, e, readAccess{ReadTarget: target, homeRoot: home}, err
}

func (s *Service) readHostFile(access readAccess) ([]byte, error) {
	f, err := openHostReadFile(s.root, access.homeRoot, access.Abs, access.Key, "")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxFileBytes {
		return nil, fail("file_too_large")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if len(data) > MaxFileBytes {
		return nil, fail("file_too_large")
	}
	return data, err
}

func (s *Service) statHostRead(access readAccess) (*Entry, error) {
	b := newHostReadBoundary(sandbox.ResolveRealishPath(s.root), access.homeRoot)
	f, info, err := b.open(access.Abs, access.Key, "", hostReadStat)
	if Code(err) == "not_found" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return entry(access.Abs, info), nil
}

type hostOpenMode uint8

const (
	hostReadFile hostOpenMode = iota
	hostReadDir
	hostReadStat
)

func openHostReadFile(wsRoot, homeRoot, abs, expectedKey, subtreeRootKey string) (*os.File, error) {
	b := newHostReadBoundary(sandbox.ResolveRealishPath(wsRoot), homeRoot)
	f, _, err := b.open(abs, expectedKey, subtreeRootKey, hostReadFile)
	return f, err
}

func openHostReadDir(wsRoot, homeRoot, abs, expectedKey, subtreeRootKey string) (*os.File, error) {
	b := newHostReadBoundary(sandbox.ResolveRealishPath(wsRoot), homeRoot)
	f, _, err := b.open(abs, expectedKey, subtreeRootKey, hostReadDir)
	return f, err
}

func hostDirItems(f *os.File) ([]os.DirEntry, error) {
	items, err := f.ReadDir(MaxWorkspaceFiles + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(items) > MaxWorkspaceFiles {
		return nil, fail("directory_limit")
	}
	return items, nil
}

func (b hostReadBoundary) hostChildInfo(abs, expectedKey, subtree string, item os.DirEntry) (os.FileInfo, bool) {
	if !validHostReadPathText(abs) || b.isProtected(abs) || item.Type()&os.ModeSymlink != 0 {
		return nil, false
	}
	if _, err := relative(item.Name(), false); err != nil {
		return nil, false
	}
	if item.Type()&os.ModeIrregular != 0 && !hostCloudEntry(abs) {
		return nil, false
	}
	f, info, err := b.open(abs, expectedKey, subtree, hostReadStat)
	if err != nil {
		return nil, false
	}
	f.Close()
	return info, info.IsDir() == item.IsDir()
}

func (s *Service) directoryEntriesHost(access readAccess) ([]Entry, error) {
	f, err := openHostReadDir(s.root, access.homeRoot, access.Abs, access.Key, "")
	if err != nil {
		return nil, err
	}
	b := newHostReadBoundary(sandbox.ResolveRealishPath(s.root), access.homeRoot)
	defer f.Close()
	items, err := hostDirItems(f)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		child := filepath.ToSlash(filepath.Join(access.Abs, item.Name()))
		if info, ok := b.hostChildInfo(child, access.Key+"/"+pathKey(item.Name()), access.Key, item); ok {
			entries = append(entries, *entry(child, info))
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

const hostSearchBytes = 64 << 20

type hostSearchCursor struct {
	Base, RootKey, Query, After string
	Content, Recursive          bool
}

type hostSearch struct {
	boundary          hostReadBoundary
	rootKey           string
	checkpoint        hostSearchCursor
	checkCancelled    func() error
	deadline          time.Time
	needle, last      string
	scanned, bytesOut int
	bytesRead         int64
	page              Page
}

func (s *Service) searchHost(access readAccess, query, cursor string, content, recursive bool, checkCancelled func() error) (Page, error) {
	checkpoint := hostSearchCursor{Base: access.Abs, RootKey: access.Key, Query: query, Content: content, Recursive: recursive}
	if cursor != "" {
		var saved hostSearchCursor
		if len(cursor) > 4096 || json.Unmarshal([]byte(cursor), &saved) != nil {
			return Page{}, fail("invalid_cursor")
		}
		checkpoint.After = saved.After
		if saved != checkpoint {
			return Page{}, fail("invalid_cursor")
		}
	}
	search := hostSearch{
		boundary: newHostReadBoundary(sandbox.ResolveRealishPath(s.root), access.homeRoot),
		rootKey:  access.Key, checkpoint: checkpoint, checkCancelled: checkCancelled,
		deadline: time.Now().Add(5 * time.Second), last: checkpoint.After, needle: strings.ToLower(query),
		page: Page{Items: []Entry{}},
	}
	if err := search.visit(access.Abs, access.Key); err != nil {
		return Page{}, err
	}
	return search.result()
}

func (s *hostSearch) result() (Page, error) {
	if s.page.Truncated {
		if s.last == s.checkpoint.After {
			return Page{}, fail("timeout")
		}
		s.checkpoint.After = s.last
		data, _ := json.Marshal(s.checkpoint)
		s.page.Next = string(data)
	}
	return s.page, nil
}

func (s *hostSearch) visit(dir, expectedKey string) error {
	if err := s.checkCancelled(); err != nil {
		return err
	}
	if time.Now().After(s.deadline) {
		s.page.Truncated = true
		return nil
	}
	f, _, err := s.boundary.open(dir, expectedKey, s.rootKey, hostReadDir)
	if err != nil {
		if expectedKey != s.rootKey {
			return nil
		}
		return err
	}
	items, err := hostDirItems(f)
	f.Close()
	if err != nil {
		if expectedKey != s.rootKey && Code(err) != "directory_limit" {
			return nil
		}
		return err
	}
	keyFor := func(item os.DirEntry) string {
		if item.IsDir() {
			return item.Name() + "/"
		}
		return item.Name()
	}
	sort.Slice(items, func(i, j int) bool { return keyFor(items[i]) < keyFor(items[j]) })
	for _, item := range items {
		if err := s.checkCancelled(); err != nil {
			return err
		}
		child := filepath.ToSlash(filepath.Join(dir, item.Name()))
		key := child
		if item.IsDir() {
			key += "/"
		}
		after := key > s.checkpoint.After
		recurse := s.checkpoint.Recursive && item.IsDir() && (after || strings.HasPrefix(s.checkpoint.After, key))
		if !after && !recurse {
			continue
		}
		if time.Now().After(s.deadline) || s.scanned >= MaxWorkspaceFiles || s.bytesRead >= hostSearchBytes {
			s.page.Truncated = true
			return nil
		}
		childKey := expectedKey + "/" + pathKey(item.Name())
		info, visible := s.boundary.hostChildInfo(child, childKey, s.rootKey, item)
		if after && !s.consume(child, key, childKey, info, visible) {
			return nil
		}
		if visible && recurse {
			if err := s.visit(child, childKey); err != nil || s.page.Truncated {
				return err
			}
		}
	}
	return nil
}

func (s *hostSearch) consume(child, key, childKey string, info os.FileInfo, visible bool) bool {
	s.scanned++
	if visible {
		item := entry(child, info)
		match := strings.Contains(strings.ToLower(child), s.needle)
		if s.checkpoint.Content {
			if !info.IsDir() && !hostOffline(info) && info.Size() <= MaxFileBytes && info.Size() > hostSearchBytes-s.bytesRead {
				s.page.Truncated = true
				return false
			}
			match = s.matchContent(item, childKey, info)
			if s.page.Truncated {
				return false
			}
		}
		if match {
			data, _ := json.Marshal(item)
			if len(s.page.Items) == PageItems || s.bytesOut+len(data) > PageBytes {
				s.page.Truncated = true
				return false
			}
			s.page.Items = append(s.page.Items, *item)
			s.bytesOut += len(data)
		}
	}
	s.last = key
	return true
}

func (s *hostSearch) matchContent(item *Entry, expectedKey string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() || hostOffline(info) || info.Size() > MaxFileBytes {
		return false
	}
	f, opened, err := s.boundary.open(item.Path, expectedKey, s.rootKey, hostReadFile)
	if err != nil {
		return false
	}
	defer f.Close()
	if hostOffline(opened) || opened.Size() > MaxFileBytes {
		return false
	}
	limit := min(int64(MaxFileBytes), hostSearchBytes-s.bytesRead)
	if opened.Size() > limit {
		s.page.Truncated = true
		return false
	}
	readCap := min(limit, opened.Size()+1)
	data, err := io.ReadAll(io.LimitReader(f, readCap))
	s.bytesRead += int64(len(data))
	if err != nil || int64(len(data)) > opened.Size() {
		return false
	}
	item.Revision = revision(data)
	return strings.Contains(strings.ToLower(string(data)), s.needle)
}
