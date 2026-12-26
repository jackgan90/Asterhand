package wire

import (
	"strings"
	"time"
	"unicode/utf8"
)

const MaxImages = 4
const ImageChunk = 24 * 1024
const PeerImageRange = 512 * 1024

const ImageUploadTimeout = 90 * time.Second

// Account for sequential uploads and leave room for the model capability
// check and final queue receipt. A shorter caller deadline still wins.
func ChatTimeout(action string, images int) time.Duration {
	if action == "enqueue" && images > 0 {
		return time.Minute + time.Duration(min(images, MaxImages))*ImageUploadTimeout
	}
	return 95 * time.Second
}

// Image is the ordered attachment descriptor. Existing images omit Kind.
// Neither paths nor provider-specific locators cross IPC.
type Image struct {
	Kind    string `json:"kind,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	HDR     bool   `json:"hdr,omitempty"`
	Texture string `json:"texture,omitempty"`
	Mips    int    `json:"mips,omitempty"`
	Layers  int    `json:"layers,omitempty"`
	Faces   int    `json:"faces,omitempty"`
	Depth   int    `json:"depth,omitempty"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Format  string `json:"format"`
	Size    int    `json:"size"`
}

type ImageTransfer struct {
	Size     int    `json:"size,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Mip      int    `json:"mip,omitempty"`
	Layer    int    `json:"layer,omitempty"`
	Slice    int    `json:"slice,omitempty"`
	Face     string `json:"face,omitempty"`
	Exposure int    `json:"exposure,omitempty"`
	X        int    `json:"x,omitempty"`
	Y        int    `json:"y,omitempty"`
	Channel  string `json:"channel,omitempty"`
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Data     string `json:"data,omitempty"`
	Final    bool   `json:"final,omitempty"`
	Variant  string `json:"variant,omitempty"`
}
type ImageResult struct {
	SampleFormat string    `json:"sample_format,omitempty"`
	RGBA         []float64 `json:"rgba,omitempty"`
	ID           string    `json:"id"`
	Next         int       `json:"next"`
	Data         string    `json:"data,omitempty"`
	Done         bool      `json:"done"`
	Image        *Image    `json:"image,omitempty"`
}

// ImageAppend binds a desktop upload to the original draft. The router
// supplies the authenticated session and derives the owner independently.
type ImageAppend struct {
	ID       string   `json:"id"`
	Slot     string   `json:"slot,omitempty"`
	Scope    string   `json:"scope,omitempty"`
	Joined   bool     `json:"joined,omitempty"`
	Previous []string `json:"previous,omitempty"`
	Quality  string   `json:"quality"`
	Receipt  bool     `json:"receipt,omitempty"`
}

func (a ImageAppend) valid(r Request) bool {
	if !ValidID(a.ID) || a.Scope != "" && (len(a.Scope) != 16 || !ValidID(a.Scope)) ||
		a.Slot != "" && a.Slot != "new" && !ValidID(a.Slot) || a.Joined && !ValidID(a.Slot) ||
		len(a.Previous) >= MaxImages || a.Quality != "auto" && a.Quality != "low" && a.Quality != "high" ||
		r.DraftSlot != "" || r.Quality != "" || a.Receipt && r.Action != "image_draft" {
		return false
	}
	for _, id := range a.Previous {
		if !ValidID(id) {
			return false
		}
	}
	return r.Action == "image_upload" || (r.Action == "image_draft" || r.Action == "image_discard") && len(r.ImageIDs) == 1
}

func (t ImageTransfer) Valid(upload bool) bool {
	if t.Size != 0 || t.SHA256 != "" || strings.HasPrefix(t.ID, "file_") {
		return false
	}
	if t.Offset < 0 || t.Offset > 128<<20 || len(t.Name) > 200 || (t.ID != "" && !ValidID(t.ID)) {
		return false
	}
	if t.Mip < 0 || t.Mip >= 16 || t.Layer < 0 || t.Layer >= 2048 || t.Slice < 0 || t.Slice >= 2048 || t.Exposure < -16 || t.Exposure > 16 {
		return false
	}
	switch t.Face {
	case "", "+X", "-X", "+Y", "-Y", "+Z", "-Z":
	default:
		return false
	}
	if t.Variant != "preview" && t.Variant != "pixel" && (t.Mip != 0 || t.Layer != 0 || t.Slice != 0 || t.Face != "") {
		return false
	}
	if t.Variant == "pixel" {
		if t.X < 0 || t.Y < 0 || t.X >= 8192 || t.Y >= 8192 || t.Offset != 0 {
			return false
		}
	} else if t.X != 0 || t.Y != 0 {
		return false
	}
	if t.Variant != "preview" && t.Exposure != 0 {
		return false
	}
	if t.Channel != "" {
		if t.Variant != "preview" {
			return false
		}
		switch t.Channel {
		case "rgba", "rgb", "r", "g", "b", "a":
		default:
			return false
		}
	}
	if upload {
		return t.Variant == "" && len(t.Data) > 0 && len(t.Data) <= ImageChunk*4/3 && ((t.ID == "" && t.Offset == 0 && t.Name != "") || (t.ID != "" && t.Offset > 0 && t.Name == ""))
	}
	return t.ID != "" && t.Name == "" && t.Data == "" && !t.Final && (t.Variant == "pixel" || t.Variant == "thumbnail" || t.Variant == "preview" || t.Variant == "original")
}

func (r Request) validateImages() error {
	if r.ImageAppend != nil && !r.ImageAppend.valid(r) {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.DraftSlot != "" && (r.Action != "image_draft" || r.DraftSlot != "new" && !ValidID(r.DraftSlot)) {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.Action == "image_generate" {
		if len(r.ImagePrompt) > 4096 || strings.TrimSpace(r.ImagePrompt) == "" || !utf8.ValidString(r.ImagePrompt) {
			return FailKey("invalid_prompt", "err.chatimage.prompt")
		}
	} else if r.ImagePrompt != "" {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	upload := r.Action == "image_upload"
	if r.Action == "file_upload" || r.Action == "file_read" || r.Action == "file_sync" || r.Action == "file_cancel" {
		if r.Action == "file_upload" && r.Transfer != nil && r.Transfer.Size > MaxFileSize {
			return FailKey("file_too_large", "err.chatfile.limit")
		}
		if r.Transfer == nil || !r.Transfer.validFileAction(r.Action) {
			return FailKey("invalid_file", "err.chatfile.invalid")
		}
	} else if upload || r.Action == "image_read" {
		if r.Transfer == nil || !r.Transfer.Valid(upload) {
			return FailKey("invalid_image", "err.chatimage.invalid")
		}
	} else if r.Transfer != nil {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.Action == "image_discard" && (len(r.ImageIDs) == 0 || r.Quality != "") {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if len(r.ImageIDs) > 0 || r.Quality != "" {
		if r.Action != "submit" && r.Action != "enqueue" && r.Action != "image_draft" && r.Action != "image_discard" || len(r.ImageIDs) > MaxImages || len(r.ImageIDs) == 0 || r.Quality != "" && r.Quality != "auto" && r.Quality != "low" && r.Quality != "high" {
			return FailKey("invalid_image", "err.chatimage.limit")
		}
		for _, id := range r.ImageIDs {
			if !ValidID(id) {
				return FailKey("invalid_image", "err.chatimage.invalid")
			}
		}
	}
	return nil
}
