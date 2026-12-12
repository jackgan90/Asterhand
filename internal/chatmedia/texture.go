package chatmedia

import (
	"bytes"
	"image"
	"image/color"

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

func decodeDDS(data []byte) (image.Image, string, error) {
	f, err := texture(data)
	if err != nil {
		return nil, "", err
	}
	im, err := f.DecodeSlice(0, 0, 0)
	if err != nil {
		return nil, "", invalid()
	}
	return im, "dds", nil
}

func describeTexture(meta *wire.Image, data []byte) {
	if meta.Format != "dds" {
		return
	}
	f, err := texture(data)
	if err != nil {
		return
	}
	meta.Texture = f.Format.String()
	if f.Masked() {
		meta.Texture = "RGB masks"
	}
	meta.Mips = f.MipLevels
	meta.Layers = f.ArraySize
	meta.Faces = int(f.Faces)
	meta.Depth = f.Depth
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
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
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
