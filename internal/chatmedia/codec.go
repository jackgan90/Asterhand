// Package chatmedia owns local snapshots and display codecs. Standard web
// formats decode in-process while professional texture/HDR formats (DDS, EXR,
// RGBE, TGA) run inside the isolated AsterhandMediaDecoder subprocess.
package chatmedia

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"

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

// decode handles standard web image formats (png, jpeg, webp, gif, bmp) fast in-process.
func (job *decodeJob) decode(data []byte, _ string) (image.Image, string, error) {
	if len(data) > MaxBytes {
		return nil, "", limit()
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

func straightColor(c color.Color) color.NRGBA {
	if v, ok := c.(color.NRGBA64); ok {
		return color.NRGBA{R: uint8(v.R >> 8), G: uint8(v.G >> 8), B: uint8(v.B >> 8), A: uint8(v.A >> 8)}
	}
	return color.NRGBAModel.Convert(c).(color.NRGBA)
}

// NRGBA is required here. Premultiplied RGBA would erase RGB in a fully
// transparent region, including independent information in packed textures.
func isolate(src image.Image, channel string) image.Image {
	if channel == "" || channel == "rgba" {
		return src
	}
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := straightColor(src.At(x, y))
			if channel != "rgb" {
				v := c.R
				switch channel {
				case "g":
					v = c.G
				case "b":
					v = c.B
				case "a":
					v = c.A
				}
				c.R, c.G, c.B = v, v, v
			}
			c.A = 255
			dst.SetNRGBA(x, y, c)
		}
	}
	return dst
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
