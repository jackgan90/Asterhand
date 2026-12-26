package mediadecoder

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"

	dds "github.com/kaiser-chris/dds-go"
	"golang.org/x/image/draw"
)

func render(src image.Image, ev int) image.Image {
	if floats, ok := src.(*dds.FloatImage); ok {
		return toneMap(floats, ev)
	}
	return src
}

func resize(src image.Image, side int) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if max(w, h) <= side {
		return src
	}
	d := max(w, h)
	im := image.NewNRGBA(image.Rect(0, 0, max(1, w*side/d), max(1, h*side/d)))
	draw.ApproxBiLinear.Scale(im, im.Bounds(), src, src.Bounds(), draw.Src, nil)
	return im
}

func straightColor(c color.Color) color.NRGBA {
	if v, ok := c.(color.NRGBA64); ok {
		return color.NRGBA{R: uint8(v.R >> 8), G: uint8(v.G >> 8), B: uint8(v.B >> 8), A: uint8(v.A >> 8)}
	}
	return color.NRGBAModel.Convert(c).(color.NRGBA)
}

// isolate preserves RGB in transparent pixels using straight NRGBA.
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

func sampleFormat(src image.Image) string {
	switch src.(type) {
	case *dds.FloatImage:
		return "float"
	case *image.NRGBA64, *image.RGBA64, *image.Gray16:
		return "unorm16"
	}
	return "unorm8"
}

func samplePixel(src image.Image, x, y int) ([]float64, error) {
	p := image.Pt(x, y)
	if !p.In(src.Bounds()) {
		return nil, errInvalid()
	}
	if f, ok := src.(*dds.FloatImage); ok {
		c := f.Float32(x, y)
		out := make([]float64, 4)
		for i, v := range c {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return nil, errInvalid()
			}
			out[i] = float64(v)
		}
		return out, nil
	}
	if raw, ok := src.At(x, y).(color.NRGBA); ok {
		return []float64{float64(raw.R) / 255, float64(raw.G) / 255, float64(raw.B) / 255, float64(raw.A) / 255}, nil
	}
	c := color.NRGBA64Model.Convert(src.At(x, y)).(color.NRGBA64)
	return []float64{float64(c.R) / 65535, float64(c.G) / 65535, float64(c.B) / 65535, float64(c.A) / 65535}, nil
}

func writePNGFile(path string, src image.Image) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return errInvalid()
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	encErr := enc.Encode(f, src)
	closeErr := f.Close()
	if encErr != nil || closeErr != nil {
		return errInvalid()
	}
	return nil
}
