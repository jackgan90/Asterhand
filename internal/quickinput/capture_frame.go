package quickinput

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/png"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

const captureOrigin = "https://screen-capture.asterhand.invalid"
const maxFramePixels = 1 << 25

type captureDisplay struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	DPI    uint32 `json:"dpi"`
}

func (m captureDisplay) bounds() image.Rectangle {
	return image.Rect(m.X, m.Y, m.X+m.Width, m.Y+m.Height)
}
func desktopBounds(monitors []captureDisplay) image.Rectangle {
	var bounds image.Rectangle
	for _, m := range monitors {
		bounds = bounds.Union(m.bounds())
	}
	return bounds
}
func validFrameSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 32767 && h <= 32767 && w <= maxFramePixels/h
}

type captureFrame struct {
	bounds   image.Rectangle
	displays []captureDisplay
	mime     string
	pixels   []byte
	windows  []captureWindow
}

// Coordinates are relative to the frozen bitmap, including for a desktop
// whose top left is on a monitor with negative screen coordinates.
type captureWindow struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Width   int  `json:"width"`
	Height  int  `json:"height"`
	Taskbar bool `json:"taskbar,omitempty"`
}

func pngBounds(data []byte) (image.Rectangle, bool) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validFrameSize(cfg.Width, cfg.Height) {
		return image.Rectangle{}, false
	}
	return image.Rect(0, 0, cfg.Width, cfg.Height), true
}

// DIBs have a 40-byte BITMAPINFOHEADER. A negative height selects top-down
// rows for the desktop. Clipboard readers expect positive, bottom-up rows.
func dibHeader(data []byte, width, height int) {
	binary.LittleEndian.PutUint32(data, 40)
	binary.LittleEndian.PutUint32(data[4:], uint32(width))
	binary.LittleEndian.PutUint32(data[8:], uint32(height))
	binary.LittleEndian.PutUint16(data[12:], 1)
	binary.LittleEndian.PutUint16(data[14:], 32)
}

func screenBitmap(width, height int) []byte {
	data := make([]byte, 54+4*width*height)
	copy(data, "BM")
	binary.LittleEndian.PutUint32(data[2:], uint32(len(data)))
	binary.LittleEndian.PutUint32(data[10:], 54)
	dibHeader(data[14:], width, -height)
	return data
}

func pngDIB(data []byte) []byte {
	bounds, ok := pngBounds(data)
	if !ok {
		return nil
	}
	source, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	width, height := bounds.Dx(), bounds.Dy()
	dib := make([]byte, 40+4*width*height)
	dibHeader(dib, width, height)
	// Flatten transparency against white for GDI only. The PNG keeps its alpha.
	row := image.NewRGBA(image.Rect(0, 0, width, 1))
	for y := range height {
		draw.Draw(row, row.Rect, image.White, image.Point{}, draw.Src)
		draw.Draw(row, row.Rect, source, image.Pt(0, y), draw.Over)
		dest := dib[40+(height-1-y)*row.Stride:]
		for i := 0; i < row.Stride; i += 4 {
			dest[i], dest[i+1], dest[i+2], dest[i+3] = row.Pix[i+2], row.Pix[i+1], row.Pix[i], 255
		}
	}
	return dib
}

// Both the viewer and the editor have one outstanding chunk at a time.
type captureStream struct {
	op            string
	total         int
	data          []byte
	started, last time.Time
}

func (b *captureStream) accept(op string, offset, total int, chunk []byte, now time.Time) bool {
	if total <= 0 || total > hostipc.CaptureLimit || offset != len(b.data) || len(chunk) == 0 ||
		len(chunk) > hostipc.CaptureChunk || offset > total-len(chunk) {
		return false
	}
	if b.total == 0 {
		b.op, b.total, b.started = op, total, now
		b.data = make([]byte, 0, total)
	} else if b.total != total || b.op != op || b.expired(now) {
		return false
	}
	b.data = append(b.data, chunk...)
	b.last = now
	return true
}
func (b *captureStream) expired(now time.Time) bool {
	return b.total != 0 && (now.Sub(b.started) > 90*time.Second || now.Sub(b.last) > 15*time.Second)
}
