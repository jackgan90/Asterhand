package privatedirs

import (
	"os"
	"path/filepath"
	"strings"
)

// SelectionRoots augments node and development homes with credential and
// harness locations. Unlike a workspace grant, a picker has no exceptions.
func SelectionRoots(home string, extraHomes ...string) []string {
	var paths []string
	for _, r := range Common(home, extraHomes...) {
		paths = append(paths, r.Path)
	}
	if user, err := os.UserHomeDir(); err == nil {
		for _, name := range HarnessHomes() {
			paths = append(paths, filepath.Join(user, name))
		}
	}
	// Resolve aliases once per root rather than for every item in a multi-select.
	for _, path := range paths {
		if real, err := filepath.EvalSymlinks(path); err == nil && !strings.EqualFold(real, path) {
			paths = append(paths, real)
		}
	}
	return paths
}

// Overlaps compares a selected path against both private roots and (for a
// directory selection) their ancestors. Callers check both the original
// spelling and the resolved target.
func Overlaps(path string, roots []string) bool {
	for _, root := range roots {
		if root == "" {
			continue
		}
		if within(path, root) || within(root, path) {
			return true
		}
	}
	return false
}

func within(path, root string) bool {
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(path))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
