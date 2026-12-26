package mediadecoder

import (
	"bytes"
	"image"
	"slices"

	dds "github.com/kaiser-chris/dds-go"
)

type ddsMeta struct {
	HDR     bool
	Texture string
	Mips    int
	Layers  int
	Faces   int
	Depth   int
}

func parseDDS(data []byte) (*dds.File, error) {
	h, err := dds.ReadHeader(bytes.NewReader(data))
	if err != nil {
		return nil, errInvalid()
	}
	if !validSize(h.Width, h.Height) || h.MipLevels > 16 || h.ArraySize > 2048 || h.Depth > 2048 {
		return nil, errTooLarge()
	}
	f, err := dds.Parse(data)
	if err != nil || !f.CanDecode() {
		return nil, errInvalid()
	}
	return f, nil
}

func decodeDDSView(data []byte, req Request, meta *ddsMeta) (image.Image, error) {
	f, err := parseDDS(data)
	if err != nil {
		return nil, err
	}
	if meta != nil {
		describeDDS(meta, f)
	}
	idx := req.Layer
	if f.Faces != 0 {
		face := dds.Face(slices.Index([]string{"+X", "-X", "+Y", "-Y", "+Z", "-Z"}, req.Face))
		if req.Face == "" {
			for face = 0; face < 6 && !f.HasFace(face); face++ {
			}
		}
		var ok bool
		if idx, ok = f.FaceImage(req.Layer, face); !ok {
			return nil, errInvalid()
		}
	} else if req.Face != "" {
		return nil, errInvalid()
	}
	// Sample high-precision normalized values before display conversion.
	if req.Op == OpPixel && (f.Kind() == dds.KindUnorm16 || f.Kind() == dds.KindSnorm) {
		im, err := f.DecodeNativeSlice(idx, req.Mip, req.Slice)
		if err != nil {
			return nil, errInvalid()
		}
		return im, nil
	}
	if f.Kind() == dds.KindFloat || f.Kind() == dds.KindHalf {
		if req.Mip < 0 || req.Mip >= f.MipLevels {
			return nil, errInvalid()
		}
		im, err := f.DecodeFloatSlice(idx, req.Mip, req.Slice)
		if err != nil {
			return nil, errInvalid()
		}
		return im, nil
	}
	im, err := f.DecodeSlice(idx, req.Mip, req.Slice)
	if err != nil {
		return nil, errInvalid()
	}
	return im, nil
}

func describeDDS(meta *ddsMeta, f *dds.File) {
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
