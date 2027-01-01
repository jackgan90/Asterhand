package managementhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

const maxItems = 256
const referenceLifetime = 5 * time.Minute

type localSelection struct {
	paths   []string
	expires time.Time
}

// Paths remain in the ordinary user's process. Only the explicit script
// operation may return one to the node and subsequently to the editor.
type selections struct {
	roots   []string
	pending map[string]localSelection
	refs    map[string]localSelection
}

func inspectFile(roots []string, path string) (string, ipc.FileItem, error) {
	var item ipc.FileItem
	path = winfs.ExpandShortPath(filepath.Clean(winfs.StripExtendedPrefix(path)))
	if len(roots) == 0 || !filepath.IsAbs(path) || strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
		return "", item, i18n.Err("err.management.selection")
	}
	if privatedirs.Overlaps(path, roots) {
		return "", item, i18n.Err("err.management.protected")
	}
	real, err := winfs.ResolveExistingPath(path)
	if err != nil {
		return "", item, i18n.Wrap("err.management.selection", nil, err)
	}
	if privatedirs.Overlaps(real, roots) {
		return "", item, i18n.Err("err.management.protected")
	}
	file, err := os.Open(real)
	if err != nil {
		return "", item, i18n.Wrap("err.management.selection", nil, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", item, i18n.Err("err.management.selection")
	}
	return real, ipc.FileItem{Name: info.Name(), Size: info.Size(), Directory: info.IsDir()}, nil
}

func (s *selections) prune(now time.Time) {
	for _, entries := range []map[string]localSelection{s.pending, s.refs} {
		for id, entry := range entries {
			if !now.Before(entry.expires) {
				delete(entries, id)
			}
		}
	}
}

type inspectedSelection struct {
	message ipc.Message
	paths   []string
}

// The worker only sees immutable inputs, never the STA's pending/ref maps.
func inspectSelection(roots, paths []string, m ipc.Message, done <-chan struct{}) (inspectedSelection, error) {
	kind := ipc.FilePick
	if m.Type == ipc.NativeDrag {
		kind = ipc.NativeDrag
	}
	script := m.Op == "commands.pick_script"
	if len(paths) == 0 || len(paths) > maxItems || (script && (len(paths) != 1 || kind != ipc.FilePick)) {
		return inspectedSelection{}, i18n.Err("err.management.selection")
	}
	v := ipc.Selection{Script: script}
	var originals []string
	for _, path := range paths {
		select {
		case <-done:
			return inspectedSelection{}, i18n.Err("err.management.unavailable")
		default:
		}
		real, item, err := inspectFile(roots, path)
		if err != nil {
			return inspectedSelection{}, err
		}
		if script {
			if item.Directory {
				return inspectedSelection{}, i18n.Err("err.management.selection")
			}
			v.Path = real
		} else {
			v.Items = append(v.Items, item)
			originals = append(originals, real)
		}
	}
	return inspectedSelection{
		message: ipc.Message{Type: kind, ID: m.ID, Payload: ipc.Body(v)},
		paths:   originals,
	}, nil
}

func (s *selections) stage(v inspectedSelection, now time.Time) (ipc.Message, error) {
	s.prune(now)
	if s.pending == nil {
		s.pending = make(map[string]localSelection)
		s.refs = make(map[string]localSelection)
	}
	if _, exists := s.pending[v.message.ID]; exists {
		return ipc.Message{}, i18n.Err("err.management.selection")
	}
	if len(v.paths) != 0 {
		s.pending[v.message.ID] = localSelection{paths: v.paths, expires: now.Add(referenceLifetime)}
	}
	return v.message, nil
}

func (s *selections) bind(m ipc.Message, now time.Time) (ipc.Selection, error) {
	s.prune(now)
	entry, ok := s.pending[m.ID]
	delete(s.pending, m.ID)
	var v ipc.Selection
	if !ok || json.Unmarshal(m.Payload, &v) != nil || len(v.Items) != len(entry.paths) || v.Path != "" || v.Script {
		return ipc.Selection{}, i18n.Err("err.management.selection")
	}
	for i, item := range v.Items {
		if item.RefID == "" {
			return ipc.Selection{}, i18n.Err("err.management.selection")
		}
		s.refs[item.RefID] = localSelection{paths: entry.paths[i : i+1], expires: entry.expires}
	}
	if m.Type == ipc.NativeDrag && v.DropRefID != "" {
		s.refs[v.DropRefID] = entry
	}
	return v, nil
}
