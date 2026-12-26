// Package mediadecoder isolates professional texture and HDR decoding (DDS,
// OpenEXR, Radiance RGBE, TGA) from the main Asterhand process.
package mediadecoder

import "errors"

const (
	OpInspect    = "inspect"
	OpPreview    = "preview"
	OpPixel      = "pixel"
	OpModelInput = "model_input"

	CodeInvalidImage  = "invalid_image"
	CodeImageTooLarge = "image_too_large"

	MaxBytes         = 80 << 20
	MaxPixels        = 25_000_000
	MaxDimension     = 8192
	MaxRequestBytes  = 64 << 10
	MaxResponseBytes = 64 << 10
)

// Request is the bounded JSON command sent over stdin to AsterhandMediaDecoder.exe.
type Request struct {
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

// Response is the bounded JSON reply written to stdout by AsterhandMediaDecoder.exe.
type Response struct {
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

// DecodeError carries the exact semantic classification expected by chatmedia.
type DecodeError struct {
	Code    string
	Message string
}

func (e *DecodeError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

func errInvalid() error  { return &DecodeError{Code: CodeInvalidImage} }
func errTooLarge() error { return &DecodeError{Code: CodeImageTooLarge} }

func errorCode(err error) string {
	var de *DecodeError
	if errors.As(err, &de) && de.Code != "" {
		return de.Code
	}
	return CodeInvalidImage
}

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= MaxDimension && h <= MaxDimension && int64(w)*int64(h) <= MaxPixels
}
