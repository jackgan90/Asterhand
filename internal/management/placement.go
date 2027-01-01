package management

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

func placementPath(home string) string {
	return filepath.Join(home, "ui", "management", "window-placement.json")
}

func validPlacement(p managementipc.Placement) bool {
	return p.Width > 0 && p.Height > 0 && p.Width <= 32768 && p.Height <= 32768
}

func loadPlacement(home string) managementipc.Placement {
	var p managementipc.Placement
	data, err := os.ReadFile(placementPath(home))
	if err != nil || json.Unmarshal(data, &p) != nil || !validPlacement(p) {
		return managementipc.Placement{}
	}
	return p
}

func savePlacement(home string, p managementipc.Placement) error {
	if !validPlacement(p) {
		return os.ErrInvalid
	}
	path := placementPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return winfs.AtomicWriteFile(path, data, 0600)
}
