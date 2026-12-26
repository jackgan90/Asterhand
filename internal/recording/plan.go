// Package recording owns screen-recording planning, native worker supervision,
// seekable preview streaming, export, and staging cache hygiene.
package recording

import (
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	CacheDir    = "recording-temp"
	SendError   = "quickinput.record.error.send"
	SendUnknown = "quickinput.record.error.send_unknown"
)

// Display describes one physical monitor rectangle and its effective DPI.
type Display struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	DPI    uint32 `json:"dpi"`
}

func (m Display) Bounds() image.Rectangle {
	return image.Rect(m.X, m.Y, m.X+m.Width, m.Y+m.Height)
}

// Frame provides the virtual desktop bounds and monitor geometry for planning.
type Frame struct {
	Bounds   image.Rectangle
	Displays []Display
}

// Options mirrors the recording settings selected in the capture overlay.
// Device identifiers and output paths stay in the native process.
type Options struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Format      string `json:"format"`
	FPS         int    `json:"fps"`
	Cursor      bool   `json:"cursor"`
	Highlight   bool   `json:"highlight"`
	System      bool   `json:"system"`
	Mic         bool   `json:"mic"`
	SystemIndex int    `json:"systemIndex"`
	MicIndex    int    `json:"micIndex"`
}

type Endpoint struct{ Name, ID string }
type Devices struct{ Systems, Mics []Endpoint }

type Plan struct {
	Rect        image.Rectangle
	Display     Display
	Format      string
	FPS, Cursor int
	System, Mic string
}

func recordingDevice(enabled bool, index int, list []Endpoint) string {
	if !enabled {
		return "0"
	}
	if index == 0 {
		return "1"
	}
	if index < 1 || index > len(list) {
		return ""
	}
	return list[index-1].ID
}

// PlanRecording validates the requested crop, format, framerate, and endpoints.
func PlanRecording(frame Frame, devices Devices, x, y int, o Options) (Plan, string) {
	var p Plan
	switch o.Format {
	case "mp4":
		if o.FPS != 30 && o.FPS != 60 && o.FPS != 120 {
			return p, "invalid"
		}
	case "gif":
		if o.System || o.Mic || (o.FPS != 10 && o.FPS != 15 && o.FPS != 20 && o.FPS != 30) {
			return p, "invalid"
		}
	default:
		return p, "invalid"
	}
	w, h := o.Width, o.Height
	if w < 64 || h < 64 || w > 4096 || h > 4096 || w%2 != 0 || h%2 != 0 || w*h > 3840*2160 ||
		x < 0 || y < 0 || x > frame.Bounds.Dx()-w || y > frame.Bounds.Dy()-h {
		return p, "region"
	}
	p.Rect = image.Rect(x, y, x+w, y+h).Add(frame.Bounds.Min)
	for _, d := range frame.Displays {
		if p.Rect.In(d.Bounds()) {
			p.Display = d
			break
		}
	}
	if p.Display.Width == 0 {
		return p, "region"
	}
	p.System = recordingDevice(o.System, o.SystemIndex, devices.Systems)
	p.Mic = recordingDevice(o.Mic, o.MicIndex, devices.Mics)
	if p.System == "" || p.Mic == "" {
		return p, "device"
	}
	p.Format, p.FPS = o.Format, o.FPS
	if o.Cursor {
		p.Cursor = 1
		if o.Highlight {
			p.Cursor = 2
		}
	}
	return p, ""
}

func (p Plan) Args(path string) []string {
	n := strconv.Itoa
	return []string{"--record", n(p.Rect.Min.X), n(p.Rect.Min.Y), n(p.Rect.Dx()), n(p.Rect.Dy()),
		n(p.FPS), p.Format, n(p.Cursor), p.System, p.Mic, path}
}

func (p Plan) Limit() time.Duration {
	if p.Format == "gif" {
		return time.Minute
	}
	return time.Hour
}

type Result struct {
	Path, URL, Format string
	Elapsed, Size     int64
}

func (r Result) ValidTarget(target string) bool {
	if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Ext(target), "."+r.Format) {
		return false
	}
	// Resolve both directories, including a user-selected junction. The entire
	// private recording tree is ineligible for manually saved copies.
	cache, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(r.Path)))
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(target))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(cache, parent)
	if err != nil {
		return !strings.EqualFold(filepath.VolumeName(cache), filepath.VolumeName(parent))
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Publish copies the finalized recording atomically to a validated destination.
func (r Result) Publish(ctx context.Context, target string) error {
	if !r.ValidTarget(target) {
		return os.ErrInvalid
	}
	return r.CopyTo(ctx, target)
}

func (r Result) CopyTo(ctx context.Context, target string) error {
	if r.Size <= 0 {
		return os.ErrInvalid
	}
	src, err := os.Open(r.Path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.CreateTemp(filepath.Dir(target), ".asterhand-record-*.tmp")
	if err != nil {
		return err
	}
	name := dst.Name()
	defer os.Remove(name)
	err = copyRecording(ctx, dst, src, r.Size)
	if err == nil {
		err = dst.Sync()
	}
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(name, target)
}

func copyRecording(ctx context.Context, dst io.Writer, src io.Reader, size int64) error {
	buf := make([]byte, 256*1024)
	for size > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := io.ReadFull(src, buf[:min(size, int64(len(buf)))])
		if err != nil {
			return err
		}
		written, err := dst.Write(buf[:n])
		if err != nil {
			return err
		}
		if written != n {
			return io.ErrShortWrite
		}
		size -= int64(n)
	}
	if n, err := src.Read(buf[:1]); n != 0 || !errors.Is(err, io.EOF) {
		return os.ErrInvalid
	}
	return nil
}
