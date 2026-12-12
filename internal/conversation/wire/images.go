package wire

const MaxImages = 4
const ImageChunk = 24 * 1024

// Image is display metadata. Neither paths nor provider-specific locators cross IPC.
type Image struct {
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
	Channel string `json:"channel,omitempty"`
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Offset  int    `json:"offset,omitempty"`
	Data    string `json:"data,omitempty"`
	Final   bool   `json:"final,omitempty"`
	Variant string `json:"variant,omitempty"`
}
type ImageResult struct {
	ID    string `json:"id"`
	Next  int    `json:"next"`
	Data  string `json:"data,omitempty"`
	Done  bool   `json:"done"`
	Image *Image `json:"image,omitempty"`
}

func (t ImageTransfer) Valid(upload bool) bool {
	if t.Offset < 0 || t.Offset > 128<<20 || len(t.Name) > 200 || (t.ID != "" && !ValidID(t.ID)) {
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
	return t.ID != "" && t.Name == "" && t.Data == "" && !t.Final && (t.Variant == "thumbnail" || t.Variant == "preview" || t.Variant == "original")
}

func (r Request) validateImages() error {
	upload := r.Action == "image_upload"
	if upload || r.Action == "image_read" {
		if r.Transfer == nil || !r.Transfer.Valid(upload) {
			return FailKey("invalid_image", "err.chatimage.invalid")
		}
	} else if r.Transfer != nil {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if len(r.ImageIDs) > 0 || r.Quality != "" {
		if r.Action != "submit" && r.Action != "enqueue" && r.Action != "image_draft" || len(r.ImageIDs) > MaxImages || len(r.ImageIDs) == 0 || r.Quality != "" && r.Quality != "auto" && r.Quality != "low" && r.Quality != "high" {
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
