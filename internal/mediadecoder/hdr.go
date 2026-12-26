package mediadecoder

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"strings"

	dds "github.com/kaiser-chris/dds-go"
	exr "github.com/mrjoshuak/go-openexr/exr"
)

// decodeEXR decodes a single-part flat EXR directly into interleaved floats so
// large textures avoid duplicate RGBA and interleaved float buffers.
func decodeEXR(data []byte) (*dds.FloatImage, error) {
	f, err := exr.OpenReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || f.IsMultiPart() || f.IsDeep() {
		return nil, errInvalid()
	}
	h := f.Header(0)
	dw := h.DataWindow()
	w := int(dw.Max.X) - int(dw.Min.X) + 1
	n := int(dw.Max.Y) - int(dw.Min.Y) + 1
	ch := h.Channels()
	if ch == nil || !validSize(w, n) || ch.Len() > 16 || int64(w)*int64(n)*int64(ch.Len()) > 100_000_000 {
		return nil, errTooLarge()
	}
	if h.IsTiled() {
		td := h.TileDescription()
		if td == nil || !validSize(int(td.XSize), int(td.YSize)) || int64(td.XSize)*int64(td.YSize)*int64(ch.Len()) > 16_777_216 {
			return nil, errTooLarge()
		}
	}
	out := dds.NewFloatImage(image.Rect(0, 0, w, n))
	for i := 3; i < len(out.Pix); i += 4 {
		out.Pix[i] = 1
	}
	fb, gray, err := buildEXRFrameBuffer(ch, dw, out, w, n)
	if err != nil {
		return nil, err
	}
	if err := readEXRPixels(f, h, dw, fb); err != nil {
		return nil, errInvalid()
	}
	if gray {
		for i := 0; i < len(out.Pix); i += 4 {
			out.Pix[i+1], out.Pix[i+2] = out.Pix[i], out.Pix[i]
		}
	}
	return out, nil
}

func buildEXRFrameBuffer(ch *exr.ChannelList, dw exr.Box2i, out *dds.FloatImage, w, n int) (*exr.FrameBuffer, bool, error) {
	fb := exr.NewFrameBuffer()
	rgb, gray := false, false
	for i := 0; i < ch.Len(); i++ {
		c := ch.At(i)
		component := map[string]int{"R": 1, "G": 2, "B": 3, "A": 4, "Y": 5}[strings.ToUpper(c.Name)]
		if component == 0 {
			continue
		}
		if c.XSampling != 1 || c.YSampling != 1 {
			return nil, false, errInvalid()
		}
		if component == 5 {
			gray = true
			component = 1
		} else if component < 4 {
			rgb = true
		}
		sl := exr.NewSliceFromFloat32(out.Pix[component-1:], w, n)
		sl.OriginX, sl.OriginY = int(dw.Min.X), int(dw.Min.Y)
		sl.XStride, sl.YStride = 16, w*16
		fb.Set(c.Name, sl)
	}
	if rgb == gray {
		return nil, false, errInvalid()
	}
	return fb, gray, nil
}

func readEXRPixels(f *exr.File, h *exr.Header, dw exr.Box2i, fb *exr.FrameBuffer) error {
	if h.IsTiled() {
		r, err := exr.NewTiledReader(f)
		if err != nil {
			return err
		}
		r.SetFrameBuffer(fb)
		return r.ReadTiles(0, 0, r.NumXTilesAtLevel(0)-1, r.NumYTilesAtLevel(0)-1)
	}
	r, err := exr.NewScanlineReader(f)
	if err != nil {
		return err
	}
	r.SetFrameBuffer(fb)
	return r.ReadPixels(int(dw.Min.Y), int(dw.Max.Y))
}

func parseRGBEHeader(data []byte) (rest []byte, w, h int, axisX, axisY string, err error) {
	line := func() string {
		i := bytes.IndexByte(data, '\n')
		if i < 0 || i > 4096 {
			return ""
		}
		b := data[:i]
		data = data[i+1:]
		return strings.TrimSpace(string(b))
	}
	if magic := line(); magic != "#?RADIANCE" && magic != "#?RGBE" {
		return nil, 0, 0, "", "", errInvalid()
	}
	format := false
	for range 128 {
		l := line()
		if l == "" {
			break
		}
		if l == "FORMAT=32-bit_rle_rgbe" {
			format = true
		}
	}
	if _, scanErr := fmt.Sscan(line(), &axisY, &h, &axisX, &w); scanErr != nil || !format || !validSize(w, h) ||
		(axisY != "-Y" && axisY != "+Y") || (axisX != "-X" && axisX != "+X") {
		return nil, 0, 0, "", "", errInvalid()
	}
	return data, w, h, axisX, axisY, nil
}

func decodeRGBENewRLE(data, row []byte, w int) ([]byte, error) {
	if int(data[2])*256+int(data[3]) != w {
		return nil, errInvalid()
	}
	data = data[4:]
	for c := 0; c < 4; c++ {
		for x := 0; x < w; {
			if len(data) < 2 {
				return nil, errInvalid()
			}
			n := int(data[0])
			data = data[1:]
			run := n > 128
			if run {
				n -= 128
			}
			if n == 0 || x+n > w || !run && len(data) < n {
				return nil, errInvalid()
			}
			for k := 0; k < n; k++ {
				row[(x+k)*4+c] = data[0]
				if !run {
					data = data[1:]
				}
			}
			if run {
				data = data[1:]
			}
			x += n
		}
	}
	return data, nil
}

func decodeRGBE(data []byte) (*dds.FloatImage, error) {
	data, w, h, axisX, axisY, err := parseRGBEHeader(data)
	if err != nil {
		return nil, err
	}
	out := dds.NewFloatImage(image.Rect(0, 0, w, h))
	row := make([]byte, 4*w)
	var previous [4]byte
	repeat, shift := 0, 0
	for y := 0; y < h; y++ {
		if repeat == 0 && w >= 8 && len(data) >= 4 && data[0] == 2 && data[1] == 2 && data[2]&128 == 0 {
			data, err = decodeRGBENewRLE(data, row, w)
			if err != nil {
				return nil, err
			}
		} else {
			for x := 0; x < w; x++ {
				for repeat == 0 {
					if len(data) < 4 {
						return nil, errInvalid()
					}
					p := [4]byte(data[:4])
					data = data[4:]
					if p[0] == 1 && p[1] == 1 && p[2] == 1 {
						if shift > 24 || x+y*w == 0 {
							return nil, errInvalid()
						}
						repeat = int(p[3]) << shift
						shift += 8
					} else {
						previous = p
						shift = 0
						repeat = 1
					}
				}
				copy(row[x*4:], previous[:])
				repeat--
			}
		}
		writeRGBERow(out, row, w, h, y, axisX, axisY)
	}
	if repeat != 0 {
		return nil, errInvalid()
	}
	return out, nil
}

func writeRGBERow(out *dds.FloatImage, row []byte, w, h, y int, axisX, axisY string) {
	for x := 0; x < w; x++ {
		px, py := x, y
		if axisX == "-X" {
			px = w - 1 - x
		}
		if axisY == "+Y" {
			py = h - 1 - y
		}
		e := row[4*x+3]
		v := float32(0)
		if e != 0 {
			v = float32(math.Ldexp(1, int(e)-136))
		}
		j := out.PixOffset(px, py)
		for i := 0; i < 3; i++ {
			out.Pix[j+i] = float32(row[4*x+i]) * v
		}
		out.Pix[j+3] = 1
	}
}

func toneMap(im *dds.FloatImage, ev int) *image.NRGBA {
	out := image.NewNRGBA(im.Rect)
	gain := float32(math.Ldexp(1, ev))
	for i, v := range im.Pix {
		if !(v > 0) {
			continue
		}
		if i%4 != 3 {
			v *= gain
			if v > 1e8 {
				v = 1
			} else {
				v = v / (1 + v)
			}
			if v <= 0.0031308 {
				v *= 12.92
			} else {
				v = 1.055*float32(math.Pow(float64(v), 1/2.4)) - .055
			}
		}
		out.Pix[i] = byte(min(v, 1)*255 + .5)
	}
	return out
}
