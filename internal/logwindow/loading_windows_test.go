//go:build windows

package logwindow

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestLogLoadingCaptionHitAndClose(t *testing.T) {
	for _, dpi := range []uint32{96, 120, 144, 192} {
		for _, failed := range []bool{false, true} {
			name := fmt.Sprintf("dpi_%d/failed_%t", dpi, failed)
			t.Run(name, func(t *testing.T) {
				s, l := &webviewhost.Surface{}, &logSurface{}
				l.failed.Store(failed)
				s.SetPageInitialized(failed) // A renderer can also fail after initialization.
				if !l.loadingOwnsPointer(s) {
					t.Fatal("placeholder must own caption gestures")
				}
				client := webviewhost.NativeRect{Right: 1280, Bottom: 800}
				g := newLoadingLayout(client, dpi)
				height := webviewhost.Scaled(36, dpi)
				closeLeft := client.Right - webviewhost.Scaled(46, dpi)
				if g.header.Bottom != height || g.button.Left != closeLeft {
					t.Fatalf("header/button geometry: %+v", g)
				}
				for _, tc := range []struct {
					x, y  int32
					want  uintptr
					close bool
				}{
					{50, 18, 2, false}, // HTCAPTION on the title
					{closeLeft - 1, height - 1, 2, false},
					{closeLeft, height - 1, webviewhost.HtClient, true},
					{closeLeft, height, webviewhost.HtClient, false},
					{50, height, webviewhost.HtClient, false},
				} {
					p := webviewhost.NativePoint{X: tc.x, Y: tc.y}
					if got := g.hit(p); got != tc.want || inside(g.button, p) != tc.close {
						t.Fatalf("hit at %+v = %d, close=%t", p, got, inside(g.button, p))
					}
				}
				p := webviewhost.NativePoint{X: closeLeft + 20, Y: height / 2}
				onButton := inside(g.button, p)
				if _, click := l.loading.pointer(webviewhost.WmMouseMove, onButton); !l.loading.hover || click {
					t.Fatal("enter should only highlight the button")
				}
				if handled, click := l.loading.pointer(webviewhost.WmLButtonDown, onButton); !handled || click || !l.loading.pressed {
					t.Fatal("button down should start capture without closing")
				}
				s.SetPageInitialized(true)
				if !l.loadingOwnsPointer(s) {
					t.Fatal("page initialization interrupted the click")
				}
				if handled, click := l.loading.pointer(webviewhost.WmLButtonUp, onButton); !handled || !click || l.loading.pressed {
					t.Fatal("button up should request close and release capture")
				}
				if _, click := l.loading.pointer(webviewhost.WmLButtonUp, true); click {
					t.Fatal("duplicate release requested close twice")
				}
				if l.loadingOwnsPointer(s) != failed {
					t.Fatal("only failed page keeps handling native caption clicks after initialization")
				}
			})
		}
	}
}

func TestLogLoadingCloseCancellation(t *testing.T) {
	var bar loadingBar
	bar.pointer(webviewhost.WmMouseMove, true)
	bar.pointer(wmMouseLeave, false)
	if bar.hover {
		t.Fatal("hover stuck after leaving window")
	}
	bar.pointer(webviewhost.WmLButtonDown, false)
	if _, clicked := bar.pointer(webviewhost.WmLButtonUp, true); clicked {
		t.Fatal("press outside button must not close")
	}
	bar.pointer(webviewhost.WmLButtonDown, true)
	bar.pointer(webviewhost.WmMouseMove, false)
	if bar.hover || !bar.pressed {
		t.Fatal("cursor left button before release")
	}
	if handled, clicked := bar.pointer(webviewhost.WmLButtonUp, false); !handled || clicked || bar.pressed {
		t.Fatal("release outside button must cancel")
	}
	for _, cancel := range []uint32{wmCancelMode, webviewhost.WmCaptureChanged} {
		bar.pointer(webviewhost.WmLButtonDown, true)
		bar.pointer(cancel, false)
		if _, clicked := bar.pointer(webviewhost.WmLButtonUp, true); clicked || bar != (loadingBar{}) {
			t.Fatalf("close after capture was cancelled by %#x", cancel)
		}
	}
}

func TestLogLoadingPaletteMatchesTokens(t *testing.T) {
	css, err := os.ReadFile("../../web/sharedassets/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	star, frost, found := strings.Cut(string(css), `:root[data-theme="frost"] {`)
	if !found {
		t.Fatal("frost tokens missing")
	}
	for theme, block := range map[string]string{"star": star, "frost": frost} {
		block, _, _ = strings.Cut(block, "}")
		c := loadingPalette(theme)
		for name, rgb := range map[string]uintptr{"bg": c.background, "fg": c.foreground, "line": c.line} {
			if !strings.Contains(block, fmt.Sprintf("--%s: #%06x;", name, rgb)) {
				t.Errorf("%s %s: native #%06x differs from tokens.css", theme, name, rgb)
			}
		}
	}
	if colorRef(0x172f49) != 0x492f17 {
		t.Fatal("GDI COLORREF requires BGR byte order")
	}
}
