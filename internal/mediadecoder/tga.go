package mediadecoder

import (
	"encoding/binary"
	"image"
	"image/color"
)

// decodeTGA decodes the first image only. TGA lacks a reliable signature so
// both filename and color map, packing, origin, and depth fields are checked.
func decodeTGA(b []byte) (image.Image, error) {
	if len(b) < 18 || b[1] != 0 || b[17]&0xc0 != 0 {
		return nil, errInvalid()
	}
	typ, depth := b[2], int(b[16])
	gray := typ == 3 || typ == 11
	if !(gray && depth == 8 || (typ == 2 || typ == 10) && (depth == 24 || depth == 32)) {
		return nil, errInvalid()
	}
	w, h := int(binary.LittleEndian.Uint16(b[12:])), int(binary.LittleEndian.Uint16(b[14:]))
	if !validSize(w, h) {
		return nil, errTooLarge()
	}
	pos, stride := 18+int(b[0]), depth/8
	if pos > len(b) || typ < 9 && len(b)-pos < w*h*stride {
		return nil, errInvalid()
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	var c color.NRGBA
	for i := 0; i < w*h; {
		count, repeat := 1, false
		if typ >= 9 {
			if pos >= len(b) {
				return nil, errInvalid()
			}
			count, repeat = int(b[pos]&127)+1, b[pos]&128 != 0
			pos++
		}
		if count > w*h-i {
			return nil, errInvalid()
		}
		for n := 0; n < count; n++ {
			if n == 0 || !repeat {
				if pos+stride > len(b) {
					return nil, errInvalid()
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
