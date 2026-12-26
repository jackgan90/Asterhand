package chatmedia

import "time"

const (
	decoderOpInspect    = "inspect"
	decoderOpPreview    = "preview"
	decoderOpPixel      = "pixel"
	decoderOpModelInput = "model_input"

	decoderMaxResponseBytes   = 64 << 10
	defaultDecoderTimeout     = 60 * time.Second
	decoderProcessMemoryLimit = 1 << 30
)

type decoderRequest struct {
	Op         string `json:"op"`
	InputPath  string `json:"input_path"`
	Name       string `json:"name,omitempty"`
	OutputPath string `json:"output_path,omitempty"`
	Variant    string `json:"variant,omitempty"`
	Exposure   int    `json:"exposure,omitempty"`
	Channel    string `json:"channel,omitempty"`
	Mip        int    `json:"mip,omitempty"`
	Layer      int    `json:"layer,omitempty"`
	Face       string `json:"face,omitempty"`
	Slice      int    `json:"slice,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
}

type decoderResponse struct {
	OK           bool      `json:"ok"`
	ErrorCode    string    `json:"error_code,omitempty"`
	Error        string    `json:"error,omitempty"`
	Format       string    `json:"format,omitempty"`
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
	HDR          bool      `json:"hdr,omitempty"`
	Texture      string    `json:"texture,omitempty"`
	Mips         int       `json:"mips,omitempty"`
	Layers       int       `json:"layers,omitempty"`
	Faces        int       `json:"faces,omitempty"`
	Depth        int       `json:"depth,omitempty"`
	Size         int       `json:"size,omitempty"`
	RGBA         []float64 `json:"rgba,omitempty"`
	SampleFormat string    `json:"sample_format,omitempty"`
}

func mapDecoderError(resp decoderResponse) error {
	if resp.ErrorCode == "image_too_large" {
		return limit()
	}
	return invalid()
}
