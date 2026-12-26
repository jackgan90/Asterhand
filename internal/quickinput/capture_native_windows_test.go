//go:build windows

package quickinput

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestCaptureResourceOrigin(t *testing.T) {
	const id = "capture-1234"
	c := &captureSurface{id: id, frame: captureFrame{mime: "image/png", pixels: []byte{8}}}
	const epoch = "page-1234"
	for _, name := range []string{"capture.html?epoch=" + epoch, "capture-bridge.mjs", "capture-overlay.mjs", "capture.css", "i18n.mjs", "web/i18n-runtime.mjs", "frame-" + epoch} {
		if data, _, status := c.resource("GET", captureOrigin+"/"+name, epoch); status != 200 || len(data) == 0 {
			t.Fatal(name)
		}
	}
	for _, url := range []string{
		surfaceURL,
		captureOrigin + "/input.js",
		captureOrigin + "/frame-" + id,
		captureOrigin + "/frame-" + epoch + "?x",
		captureOrigin + "/../capture.html",
		captureOrigin + "/capture.html?epoch=other",
		captureOrigin + "/web/app.js",
		captureOrigin + "/web/i18n.mjs",
		captureOrigin + "/web/worker-interaction-model.mjs",
		captureOrigin + "/web/i18n-runtime.mjs?x",
	} {
		if _, _, status := c.resource("GET", url, epoch); status != 403 {
			t.Fatal(url)
		}
	}
	c.closed = true
	if _, _, status := c.resource("GET", captureOrigin+"/frame-"+epoch, epoch); status != 403 {
		t.Fatal("expired frame")
	}
	if _, _, status := c.resource("GET", captureOrigin+"/web/i18n-runtime.mjs", epoch); status != 403 {
		t.Fatal("closed capture surface allowed shared i18n-runtime.mjs")
	}
}

func TestCapturePublishCanceled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.png")
	if err := publishCapture(context.Background(), path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := publishCapture(ctx, path, []byte("new")); err == nil {
		t.Fatal("published canceled output")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "old" {
		t.Fatal("changed previous output", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("leaked temporary file", err)
	}
}

// No actual desktop content, node data, clipboard or file picker is used.
func TestCaptureNativeEditorAndPin(t *testing.T) {
	requireNativeDesktop(t)
	img := image.NewNRGBA(image.Rect(0, 0, 240, 160))
	random := rand.New(rand.NewPCG(7, 9))
	for i := range img.Pix {
		img.Pix[i] = byte(random.Uint32())
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	events := make(chan captureEvent, 8)
	s := newWindowSurface(t.TempDir(), nil, func(err error) { t.Errorf("renderer: %v", err) }, nil, nil)
	frame := captureFrame{bounds: image.Rect(40, 40, 940, 620), displays: []captureDisplay{{40, 40, 900, 580, 96}}, mime: "image/png", pixels: buffer.Bytes()}
	s.capture = &captureSurface{id: "synthetic-frame", mode: "edit", frame: frame, events: events}
	go s.run()
	defer s.Close()
	select {
	case err := <-s.ready:
		if err != nil {
			t.Fatal(err)
		}
	case e := <-events:
		t.Fatal("startup", e.action)
	case <-time.After(12 * time.Second):
		t.Fatal("capture page timeout")
	}
	evaluate(t, s, `document.querySelector('[data-action=pin]').click();true`)
	select {
	case e := <-events:
		if e.action != "pin" || len(e.png) <= hostipc.CaptureChunk {
			t.Fatal(e.action, len(e.png))
		}
		got, err := png.Decode(bytes.NewReader(e.png))
		if err != nil || got.Bounds() != img.Bounds() {
			t.Fatal("bad export", err)
		}
		for _, pt := range []image.Point{{0, 0}, {40, 68}, {239, 159}} {
			r, g, b, _ := got.At(pt.X, pt.Y).RGBA()
			want := img.NRGBAAt(pt.X, pt.Y)
			if byte(r>>8) != want.R || byte(g>>8) != want.G || byte(b>>8) != want.B {
				t.Fatal("pixel", pt)
			}
		}
		// Let the host create the pin before retiring the active editor.
		// The pin must keep keyboard focus without another mouse click.
		h := captureHost{
			peer:   &hostPeer{ctx: t.Context(), out: make(chan hostDelivery, 2), failures: make(chan error, 1)},
			pins:   newPinCollection(t.Context()),
			editor: s,
		}
		defer h.pins.closeAll()
		h.newJob(e.id, "view", "").screen = s
		h.event(e)
		if h.active != nil || len(h.pins.windows) != 1 {
			t.Fatal("editor did not hand off to a single pin")
		}
		p := h.pins.windows[0]
		requirePinFocus(t, p.hwnd, false)
		requirePinBorder(t, p.hwnd, pinFocusedBorderColor)
		closePinByEscape(t, &h.pins, p)
	case <-time.After(8 * time.Second):
		t.Fatal("capture output timeout", evaluate(t, s, `document.querySelector('#feedback').textContent`))
	}
}
