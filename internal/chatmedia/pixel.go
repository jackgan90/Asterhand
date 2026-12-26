package chatmedia

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
)

func sampleFormat(src image.Image) string {
	switch src.(type) {
	case *image.NRGBA64, *image.RGBA64, *image.Gray16:
		return "unorm16"
	}
	return "unorm8"
}

func pixel(src image.Image, x, y int) ([]float64, error) {
	p := image.Pt(x, y)
	if !p.In(src.Bounds()) {
		return nil, invalid()
	}
	if raw, ok := src.At(x, y).(color.NRGBA); ok {
		return []float64{float64(raw.R) / 255, float64(raw.G) / 255, float64(raw.B) / 255, float64(raw.A) / 255}, nil
	}
	c := color.NRGBA64Model.Convert(src.At(x, y)).(color.NRGBA64)
	return []float64{float64(c.R) / 65535, float64(c.G) / 65535, float64(c.B) / 65535, float64(c.A) / 65535}, nil
}

// Previews are reproducible and offset reads may regenerate evicted PNGs.
// Keep original snapshots and pending uploads separate from this budget.
func (s *Store) trimCache() {
	dir := filepath.Join(s.root, "cache")
	entries, _ := os.ReadDir(dir)
	var total int64
	var images []os.FileInfo
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".png" {
			continue
		}
		if info, err := entry.Info(); err == nil {
			total += info.Size()
			images = append(images, info)
		}
	}
	if total <= 512<<20 {
		return
	}
	sort.Slice(images, func(i, j int) bool { return images[i].ModTime().Before(images[j].ModTime()) })
	for _, f := range images {
		if os.Remove(filepath.Join(dir, f.Name())) == nil {
			total -= f.Size()
		}
		if total < 384<<20 {
			return
		}
	}
}
