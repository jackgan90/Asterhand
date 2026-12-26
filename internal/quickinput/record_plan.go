package quickinput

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

// The capture page can only choose an index in the list shown for this edit.
// Device identifiers and output paths stay in the native process.
type recordingOptions struct {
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

type recordingEndpoint struct{ name, id string }
type recordingDevices struct{ systems, mics []recordingEndpoint }

type recordingPlan struct {
	rect        image.Rectangle
	display     captureDisplay
	format      string
	fps, cursor int
	system, mic string
}

func recordingDevice(enabled bool, index int, list []recordingEndpoint) string {
	if !enabled {
		return "0"
	}
	if index == 0 {
		return "1"
	}
	if index < 1 || index > len(list) {
		return ""
	}
	return list[index-1].id
}

func planRecording(frame captureFrame, devices recordingDevices, x, y int, o recordingOptions) (recordingPlan, string) {
	var p recordingPlan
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
		x < 0 || y < 0 || x > frame.bounds.Dx()-w || y > frame.bounds.Dy()-h {
		return p, "region"
	}
	p.rect = image.Rect(x, y, x+w, y+h).Add(frame.bounds.Min)
	for _, d := range frame.displays {
		if p.rect.In(d.bounds()) {
			p.display = d
			break
		}
	}
	if p.display.Width == 0 {
		return p, "region"
	}
	p.system = recordingDevice(o.System, o.SystemIndex, devices.systems)
	p.mic = recordingDevice(o.Mic, o.MicIndex, devices.mics)
	if p.system == "" || p.mic == "" {
		return p, "device"
	}
	p.format, p.fps = o.Format, o.FPS
	if o.Cursor {
		p.cursor = 1
		if o.Highlight {
			p.cursor = 2
		}
	}
	return p, ""
}

func (p recordingPlan) args(path string) []string {
	n := strconv.Itoa
	return []string{"--record", n(p.rect.Min.X), n(p.rect.Min.Y), n(p.rect.Dx()), n(p.rect.Dy()),
		n(p.fps), p.format, n(p.cursor), p.system, p.mic, path}
}

func (p recordingPlan) limit() time.Duration {
	if p.format == "gif" {
		return time.Minute
	}
	return time.Hour
}

type recordingResult struct {
	path, url, format string
	elapsed, size     int64
}

const recordingCache = "recording-temp"

func (r recordingResult) validTarget(target string) bool {
	if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Ext(target), "."+r.format) {
		return false
	}
	// Resolve both directories, including a user-selected junction. The entire
	// private recording tree is ineligible for manually saved copies.
	cache, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(r.path)))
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

// Only switch the destination after the full recording has been copied. The
// second file is created beside the destination, even on a different volume.
func (r recordingResult) publish(ctx context.Context, target string) error {
	if !r.validTarget(target) {
		return os.ErrInvalid
	}
	return r.copyTo(ctx, target)
}

func (r recordingResult) copyTo(ctx context.Context, target string) error {
	if r.size <= 0 {
		return os.ErrInvalid
	}
	src, err := os.Open(r.path)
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
	err = copyRecording(ctx, dst, src, r.size)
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
