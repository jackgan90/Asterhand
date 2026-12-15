// Package chatmedia owns local snapshots and display codecs. Runtime adapters
// decide whether and how to convert decoded pixels for a model request.
package chatmedia

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const MaxBytes = 80 << 20
const MaxTotal = 160 << 20
const MaxPixels = 25_000_000

func invalid() error          { return wire.FailKey("invalid_image", "err.chatimage.invalid") }
func limit() error            { return wire.FailKey("image_too_large", "err.chatimage.limit") }
func validSize(w, h int) bool { return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= MaxPixels }

func (job *decodeJob) decode(data []byte, name string) (image.Image, string, error) {
	if len(data) > MaxBytes {
		return nil, "", limit()
	}
	if bytes.HasPrefix(data, []byte("DDS ")) || isFloatFormat(data) {
		src, kind, err := job.rawTexture(data, wire.ImageTransfer{})
		if err != nil {
			return nil, "", err
		}
		return render(src, 0), kind, nil
	}
	if strings.EqualFold(filepath.Ext(name), ".tga") {
		im, err := decodeTGA(data)
		return im, "tga", err
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", invalid()
	}
	switch kind {
	case "png", "jpeg", "webp", "gif", "bmp":
	default:
		return nil, "", invalid()
	}
	if !validSize(cfg.Width, cfg.Height) {
		return nil, "", limit()
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	canvas := image.Rect(0, 0, cfg.Width, cfg.Height)
	if err != nil || !im.Bounds().In(canvas) || im.Bounds().Empty() {
		return nil, "", invalid()
	}
	if kind == "gif" && im.Bounds() != canvas {
		// gif.Decode returns only the first frame, in logical screen coordinates.
		// A transparent palette leaves the uncovered canvas transparent too.
		frame := im.(*image.Paletted)
		out := image.NewNRGBA(canvas)
		palette, _ := cfg.ColorModel.(color.Palette)
		if len(data) > 11 && int(data[11]) < len(palette) && !hasTransparentColor(frame.Palette) {
			bg := image.NewUniform(palette[data[11]]) // Logical screen background index.
			draw.Draw(out, canvas, bg, image.Point{}, draw.Src)
		}
		draw.Draw(out, frame.Bounds(), frame, frame.Bounds().Min, draw.Src)
		im = out
	}
	if im.Bounds() != canvas {
		return nil, "", invalid()
	}
	return im, kind, nil
}

func hasTransparentColor(p color.Palette) bool {
	for _, c := range p {
		if _, _, _, a := c.RGBA(); a == 0 {
			return true
		}
	}
	return false
}

// Decode the first image only. TGA lacks a reliable signature so both the
// filename and the color map, packing, origin and depth fields are checked.
func decodeTGA(b []byte) (image.Image, error) {
	if len(b) < 18 || b[1] != 0 || b[17]&0xc0 != 0 {
		return nil, invalid()
	}
	typ, depth := b[2], int(b[16])
	gray := typ == 3 || typ == 11
	if !(gray && depth == 8 || (typ == 2 || typ == 10) && (depth == 24 || depth == 32)) {
		return nil, invalid()
	}
	w, h := int(binary.LittleEndian.Uint16(b[12:])), int(binary.LittleEndian.Uint16(b[14:]))
	if !validSize(w, h) {
		return nil, limit()
	}
	pos, stride := 18+int(b[0]), depth/8
	if pos > len(b) || typ < 9 && len(b)-pos < w*h*stride {
		return nil, invalid()
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	var c color.NRGBA
	for i := 0; i < w*h; {
		count, repeat := 1, false
		if typ >= 9 {
			if pos >= len(b) {
				return nil, invalid()
			}
			count, repeat = int(b[pos]&127)+1, b[pos]&128 != 0
			pos++
		}
		if count > w*h-i {
			return nil, invalid()
		}
		for n := 0; n < count; n++ {
			if n == 0 || !repeat {
				if pos+stride > len(b) {
					return nil, invalid()
				}
				if gray {
					c = color.NRGBA{b[pos], b[pos], b[pos], 255}
				} else {
					c = color.NRGBA{b[pos+2], b[pos+1], b[pos], 255}
					if stride == 4 {
						c.A = b[pos+3]
					}
				}
				pos += stride
			}
			x, y := i%w, i/w
			if b[17]&16 != 0 {
				x = w - 1 - x
			}
			if b[17]&32 == 0 {
				y = h - 1 - y
			}
			out.SetNRGBA(x, y, c)
			i++
		}
	}
	return out, nil
}

func Resize(src image.Image, side int) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if max(w, h) <= side {
		return src
	}
	d := max(w, h)
	im := image.NewNRGBA(image.Rect(0, 0, max(1, w*side/d), max(1, h*side/d)))
	draw.ApproxBiLinear.Scale(im, im.Bounds(), src, src.Bounds(), draw.Src, nil)
	return im
}

func PNG(src image.Image) ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&b, src); err != nil {
		return nil, invalid()
	}
	return b.Bytes(), nil
}
