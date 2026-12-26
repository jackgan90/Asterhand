package wire

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxFileSize   = 1 << 30
	MaxFileTotal  = 2 << 30
	FileChunk     = 60 * 1024
	PeerFileChunk = 2 << 20
)

func ValidFileID(id string) bool {
	return strings.HasPrefix(id, "file_") && ValidID(id)
}

func ValidFileName(name string) bool {
	if len(name) > 200 || !utf8.ValidString(name) || !filepath.IsLocal(name) ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.ContainsAny(name, "/\\:*?\"<>|") {
		return false
	}
	// Transport and materialization must agree even on hosts where IsLocal
	// permits a Windows device name followed by an extension.
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		if suffix := []rune(stem[3:]); len(suffix) == 1 && strings.ContainsRune("123456789¹²³", suffix[0]) {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

// File operations must never accept a pixel selector or an image variant.
func (t ImageTransfer) validFileAction(action string) bool {
	switch action {
	case "file_sync", "file_cancel":
		return ValidFileID(t.ID) && t.Offset >= 0 && t.Offset <= MaxFileSize &&
			(action == "file_sync" || t.Offset == 0) &&
			t == (ImageTransfer{ID: t.ID, Offset: t.Offset})
	default:
		return t.ValidFile(action == "file_upload")
	}
}

func (t ImageTransfer) ValidFile(upload bool) bool {
	if t.Offset < 0 || t.Offset > MaxFileSize {
		return false
	}
	if !upload {
		return ValidFileID(t.ID) && t == (ImageTransfer{ID: t.ID, Offset: t.Offset, Variant: "file"})
	}
	if t != (ImageTransfer{ID: t.ID, Name: t.Name, Offset: t.Offset, Data: t.Data,
		Final: t.Final, Size: t.Size, SHA256: t.SHA256}) || len(t.Data) > FileChunk*4/3 {
		return false
	}
	if t.ID != "" {
		return ValidFileID(t.ID) && t.Name == "" && t.Size == 0 && t.SHA256 == "" &&
			(t.Data != "" || !t.Final)
	}
	if t.SHA256 != "" {
		if len(t.SHA256) != 64 || strings.ToLower(t.SHA256) != t.SHA256 {
			return false
		}
		if _, err := hex.DecodeString(t.SHA256); err != nil {
			return false
		}
	}
	return t.Offset == 0 && ValidFileName(t.Name) && t.Size >= 0 && t.Size <= MaxFileSize &&
		(t.Data != "" || t.Size == 0 && t.Final)
}
