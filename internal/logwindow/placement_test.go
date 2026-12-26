package logwindow

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestLogWindowFitsPhysicalWorkArea(t *testing.T) {
	for _, tc := range []struct {
		name   string
		work   webviewhost.WindowBounds
		dpi    uint32
		size   webviewhost.WindowPoint
		origin *webviewhost.WindowPoint
	}{
		{"negative", webviewhost.WindowBounds{Left: -2560, Top: -600, Right: 0, Bottom: 840}, 144, webviewhost.WindowPoint{}, nil},
		{"taskbar", webviewhost.WindowBounds{Left: 0, Top: 40, Right: 1920, Bottom: 1080}, 96, webviewhost.WindowPoint{}, nil},
		{"small", webviewhost.WindowBounds{Left: -600, Top: 0, Right: 0, Bottom: 400}, 192, webviewhost.WindowPoint{}, nil},
		{"tiny", webviewhost.WindowBounds{Left: 0, Top: 0, Right: 1, Bottom: 1}, 96, webviewhost.WindowPoint{}, nil},
		{"offscreen", webviewhost.WindowBounds{Left: 1920, Top: 0, Right: 3840, Bottom: 1080}, 96, webviewhost.WindowPoint{X: 920, Y: 640}, &webviewhost.WindowPoint{X: -5000, Y: -5000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := FitWindow(tc.work, tc.dpi, tc.size, tc.origin)
			if got.Left < tc.work.Left || got.Top < tc.work.Top || got.Right > tc.work.Right || got.Bottom > tc.work.Bottom || got.Right <= got.Left || got.Bottom <= got.Top {
				t.Fatalf("%+v outside %+v", got, tc.work)
			}
		})
	}
	work := webviewhost.WindowBounds{Left: 0, Top: 0, Right: 2560, Bottom: 1440}
	want := webviewhost.WindowBounds{Left: 120, Top: 100, Right: 1040, Bottom: 740}
	if got := FitWindow(work, 96, webviewhost.WindowPoint{X: 920, Y: 640}, &webviewhost.WindowPoint{X: 120, Y: 100}); got != want {
		t.Fatalf("same monitor position changed: %+v", got)
	}
	got := FitWindow(work, 144, webviewhost.WindowPoint{}, nil)
	if got.Right-got.Left != 1380 || got.Bottom-got.Top != 960 {
		t.Fatalf("DPI dimensions: %+v", got)
	}
}
