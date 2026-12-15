package chatmedia

import (
	"bytes"
	"image"
	"image/color"
	"slices"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	dds "github.com/kaiser-chris/dds-go"
)

func texture(data []byte) (*dds.File, error) {
	h, err := dds.ReadHeader(bytes.NewReader(data))
	if err != nil {
		return nil, invalid()
	}
	if !validSize(h.Width, h.Height) || h.MipLevels > 16 || h.ArraySize > 2048 || h.Depth > 2048 {
		return nil, limit()
	}
	f, err := dds.Parse(data)
	if err != nil || !f.CanDecode() {
		return nil, invalid()
	}
	return f, nil
}

func isFloatFormat(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0x76, 0x2f, 0x31, 0x01}) || bytes.HasPrefix(data, []byte("#?RADIANCE")) || bytes.HasPrefix(data, []byte("#?RGBE"))
}
func (job *decodeJob) rawTexture(data []byte, t wire.ImageTransfer) (image.Image, string, error) {
	if isFloatFormat(data) {
		if t.Face != "" || t.Mip != 0 || t.Layer != 0 || t.Slice != 0 {
			return nil, "", invalid()
		}
		if data[0] == '#' {
			im, err := job.decodeRGBE(data)
			return im, "hdr", err
		}
		im, err := job.decodeEXR(data)
		return im, "exr", err
	}
	return job.ddsView(data, t, nil)
}

func (job *decodeJob) ddsView(data []byte, t wire.ImageTransfer, meta *wire.Image) (image.Image, string, error) {
	f, err := texture(data)
	if err != nil {
		return nil, "", err
	}
	if meta != nil {
		describeDDS(meta, f)
	}
	idx := t.Layer
	if f.Faces != 0 {
		face := dds.Face(slices.Index([]string{"+X", "-X", "+Y", "-Y", "+Z", "-Z"}, t.Face))
		if t.Face == "" {
			for face = 0; face < 6 && !f.HasFace(face); face++ {
			}
		}
		var ok bool
		if idx, ok = f.FaceImage(t.Layer, face); !ok {
			return nil, "", invalid()
		}
	} else if t.Face != "" {
		return nil, "", invalid()
	}
	// Sample high-precision normalized values before the display conversion.
	if t.Variant == "pixel" && (f.Kind() == dds.KindUnorm16 || f.Kind() == dds.KindSnorm) {
		im, err := f.DecodeNativeSlice(idx, t.Mip, t.Slice)
		if err != nil {
			return nil, "", invalid()
		}
		return im, "dds", nil
	}
	if f.Kind() == dds.KindFloat || f.Kind() == dds.KindHalf {
		if t.Mip < 0 || t.Mip >= f.MipLevels {
			return nil, "", invalid()
		}
		if err := job.reserveFloat(max(1, f.Width>>t.Mip), max(1, f.Height>>t.Mip)); err != nil {
			return nil, "", err
		}
		im, err := f.DecodeFloatSlice(idx, t.Mip, t.Slice)
		if err != nil {
			return nil, "", invalid()
		}
		return im, "dds", nil
	}
	im, err := f.DecodeSlice(idx, t.Mip, t.Slice)
	if err != nil {
		return nil, "", invalid()
	}
	return im, "dds", nil
}

func render(src image.Image, ev int) image.Image {
	if floats, ok := src.(*dds.FloatImage); ok {
		return toneMap(floats, ev)
	}
	return src
}

func describeDDS(meta *wire.Image, f *dds.File) {
	meta.HDR = f.Kind() == dds.KindFloat || f.Kind() == dds.KindHalf
	meta.Texture = f.Format.String()
	if f.Masked() {
		meta.Texture = "RGB masks"
	}
	meta.Mips = f.MipLevels
	meta.Layers = f.ArraySize
	meta.Faces = int(f.Faces)
	meta.Depth = f.Depth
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
