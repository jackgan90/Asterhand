package capture

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestCaptureDesktopAndImagePacking(t *testing.T) {
	displays := []Display{{X: -1920, Y: 0, Width: 1920, Height: 1080, DPI: 120}, {X: 0, Y: -180, Width: 2400, Height: 1800, DPI: 144}}
	if got := DesktopBounds(displays); got != image.Rect(-1920, -180, 2400, 1620) {
		t.Fatal(got)
	}
	if ValidFrameSize(0, 1) || ValidFrameSize(1, 1<<30) || ValidFrameSize(8192, 4097) || !ValidFrameSize(8192, 4096) {
		t.Fatal("pixel budget")
	}
	bmp := ScreenBitmap(2, 3)
	if len(bmp) != 78 || string(bmp[:2]) != "BM" || int32(binary.LittleEndian.Uint32(bmp[22:])) != -3 {
		t.Fatal("desktop orientation")
	}
	img := image.NewNRGBA(image.Rect(0, 0, 1, 3))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	img.Set(0, 2, color.NRGBA{B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dib := PNGDIB(buf.Bytes())
	if !bytes.Equal(dib[40:], []byte{255, 0, 0, 255, 255, 255, 255, 255, 0, 0, 255, 255}) {
		t.Fatal("clipboard DIB should be bottom-up BGR with white background", dib[40:])
	}
	if PNGDIB(buf.Bytes()[:36]) != nil {
		t.Fatal("truncated PNG")
	}
}

func TestCaptureStreamContinuityAndLifetime(t *testing.T) {
	var stream Stream
	start := time.Now()
	chunk := []byte{1, 2}
	if stream.Accept("pin", 1, 4, chunk, start) || stream.Accept("pin", 0, hostipc.CaptureLimit+1, chunk, start) ||
		!stream.Accept("pin", 0, 4, chunk, start) {
		t.Fatal("first chunk")
	}
	if stream.Accept("view", 2, 4, chunk, start) || stream.Accept("pin", 0, 4, chunk, start) || stream.Accept("pin", 2, 5, chunk, start) ||
		stream.Accept("pin", 2, 4, chunk, start.Add(16*time.Second)) {
		t.Fatal("mixed, repeated or stale chunk")
	}
	if !stream.Accept("pin", 2, 4, chunk, start.Add(time.Second)) || len(stream.data) != 4 {
		t.Fatal("last chunk")
	}
	stream.last = start.Add(89 * time.Second)
	if !stream.Expired(start.Add(91 * time.Second)) {
		t.Fatal("total time limit")
	}
}
