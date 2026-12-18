package chatmedia

import (
	"os"
	"path/filepath"
)

// DeleteGCItem executes one durable physical cleanup entry from SQLite chat_media_gc.
// For "object" entries, it serializes against persist() via objectMu and re-verifies
// via canDeleteObject that the SQLite refcount is still zero and not retained.
func (s *Store) DeleteGCItem(kind, pathKey, objectHash string, canDeleteObject func(hash string) (bool, error)) error {
	if s == nil || pathKey == "" {
		return nil
	}
	switch kind {
	case "ref":
		err := os.Remove(filepath.Join(s.root, "refs", pathKey))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	case "turn":
		err := os.Remove(filepath.Join(s.root, "turns", pathKey))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	case "object":
		hash := objectHash
		if hash == "" {
			hash = pathKey
		}
		s.objectMu.Lock()
		defer s.objectMu.Unlock()
		if canDeleteObject != nil {
			ok, err := canDeleteObject(hash)
			if err != nil || !ok {
				return err
			}
		}
		err := os.Remove(s.object(hash))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	default:
		return nil
	}
}
