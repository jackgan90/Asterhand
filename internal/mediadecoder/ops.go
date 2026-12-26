package mediadecoder

import (
	"bytes"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Execute validates and runs one semantic texture decode operation.
func Execute(req Request) Response {
	if err := validateRequest(req); err != nil {
		return failResponse(err)
	}
	data, err := readBoundedFile(req.InputPath)
	if err != nil {
		return failResponse(err)
	}
	size := len(data)
	kind := detectKind(data, req.Name)
	if kind == "" {
		return failResponse(errInvalid())
	}

	switch req.Op {
	case OpInspect:
		return executeInspect(data, size, kind, req)
	case OpPreview:
		return executePreview(data, kind, req)
	case OpPixel:
		return executePixel(data, kind, req)
	case OpModelInput:
		return executeModelInput(data, kind, req)
	default:
		return failResponse(errInvalid())
	}
}

func failResponse(err error) Response {
	return Response{OK: false, ErrorCode: errorCode(err), Error: err.Error()}
}

func validateRequest(req Request) error {
	if req.InputPath == "" {
		return errInvalid()
	}
	if req.Mip < 0 || req.Mip >= 16 || req.Layer < 0 || req.Layer >= 2048 || req.Slice < 0 || req.Slice >= 2048 {
		return errInvalid()
	}
	if req.Exposure < -16 || req.Exposure > 16 {
		return errInvalid()
	}
	switch req.Face {
	case "", "+X", "-X", "+Y", "-Y", "+Z", "-Z":
	default:
		return errInvalid()
	}
	switch req.Channel {
	case "", "rgba", "rgb", "r", "g", "b", "a":
	default:
		return errInvalid()
	}
	switch req.Op {
	case OpInspect:
		return nil
	case OpPreview:
		if req.OutputPath == "" || (req.Variant != "preview" && req.Variant != "thumbnail") {
			return errInvalid()
		}
		if req.Variant != "preview" && (req.Exposure != 0 || req.Channel != "" || hasSubresource(req)) {
			return errInvalid()
		}
		return nil
	case OpPixel:
		if req.X < 0 || req.Y < 0 || req.X >= MaxDimension || req.Y >= MaxDimension || req.Exposure != 0 || req.Channel != "" {
			return errInvalid()
		}
		return nil
	case OpModelInput:
		if req.OutputPath == "" || req.Exposure != 0 || req.Channel != "" || hasSubresource(req) {
			return errInvalid()
		}
		return nil
	default:
		return errInvalid()
	}
}

func hasSubresource(req Request) bool {
	return req.Mip != 0 || req.Layer != 0 || req.Slice != 0 || req.Face != ""
}

func readBoundedFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errInvalid()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errInvalid()
	}
	if info.Size() > MaxBytes {
		return nil, errTooLarge()
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, errInvalid()
	}
	if len(data) > MaxBytes {
		return nil, errTooLarge()
	}
	return data, nil
}

func detectKind(data []byte, name string) string {
	if bytes.HasPrefix(data, []byte("DDS ")) {
		return "dds"
	}
	if bytes.HasPrefix(data, []byte{0x76, 0x2f, 0x31, 0x01}) {
		return "exr"
	}
	if bytes.HasPrefix(data, []byte("#?RADIANCE")) || bytes.HasPrefix(data, []byte("#?RGBE")) {
		return "hdr"
	}
	if strings.EqualFold(filepath.Ext(name), ".tga") {
		return "tga"
	}
	return ""
}

func decodeByKind(data []byte, kind string, req Request, meta *ddsMeta) (image.Image, bool, error) {
	if kind != "dds" && hasSubresource(req) {
		return nil, false, errInvalid()
	}
	switch kind {
	case "dds":
		var localMeta ddsMeta
		target := meta
		if target == nil {
			target = &localMeta
		}
		im, err := decodeDDSView(data, req, target)
		return im, target.HDR, err
	case "exr":
		im, err := decodeEXR(data)
		return im, true, err
	case "hdr":
		im, err := decodeRGBE(data)
		return im, true, err
	case "tga":
		im, err := decodeTGA(data)
		return im, false, err
	default:
		return nil, false, errInvalid()
	}
}

func executeInspect(data []byte, size int, kind string, req Request) Response {
	var meta ddsMeta
	im, isHDR, err := decodeByKind(data, kind, Request{Op: OpInspect}, &meta)
	if err != nil {
		return failResponse(err)
	}
	resp := Response{
		OK:      true,
		Format:  kind,
		Width:   im.Bounds().Dx(),
		Height:  im.Bounds().Dy(),
		HDR:     isHDR,
		Texture: meta.Texture,
		Mips:    meta.Mips,
		Layers:  meta.Layers,
		Faces:   meta.Faces,
		Depth:   meta.Depth,
		Size:    size,
	}
	return resp
}

func executePreview(data []byte, kind string, req Request) Response {
	im, isHDR, err := decodeByKind(data, kind, req, nil)
	if err != nil {
		return failResponse(err)
	}
	// Release raw input bytes before tone-mapping, resizing, and PNG encoding.
	data = nil
	if req.Exposure != 0 && !isHDR {
		return failResponse(errInvalid())
	}
	rendered := render(im, req.Exposure)
	im = nil
	if req.Variant == "thumbnail" {
		rendered = resize(rendered, 320)
	}
	isolated := isolate(rendered, req.Channel)
	rendered = nil
	if err := writePNGFile(req.OutputPath, isolated); err != nil {
		return failResponse(err)
	}
	return Response{OK: true}
}

func executePixel(data []byte, kind string, req Request) Response {
	im, _, err := decodeByKind(data, kind, req, nil)
	if err != nil {
		return failResponse(err)
	}
	data = nil
	rgba, err := samplePixel(im, req.X, req.Y)
	if err != nil {
		return failResponse(err)
	}
	return Response{OK: true, RGBA: rgba, SampleFormat: sampleFormat(im)}
}

func executeModelInput(data []byte, kind string, req Request) Response {
	im, _, err := decodeByKind(data, kind, Request{Op: OpModelInput}, nil)
	if err != nil {
		return failResponse(err)
	}
	data = nil
	rendered := render(im, 0)
	im = nil
	if err := writePNGFile(req.OutputPath, rendered); err != nil {
		return failResponse(err)
	}
	return Response{OK: true}
}
