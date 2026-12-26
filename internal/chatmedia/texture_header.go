package chatmedia

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/bits"
	"path/filepath"
	"strings"
)

const headerScanLimit = 64 << 10

func isExternalTextureHeader(header []byte, name string) bool {
	if bytes.HasPrefix(header, []byte("DDS ")) {
		return true
	}
	if bytes.HasPrefix(header, []byte{0x76, 0x2f, 0x31, 0x01}) {
		return true
	}
	if bytes.HasPrefix(header, []byte("#?RADIANCE")) || bytes.HasPrefix(header, []byte("#?RGBE")) {
		return true
	}
	return strings.EqualFold(filepath.Ext(name), ".tga")
}

func isExternalTextureFile(f File) bool {
	if f.Image.HDR {
		return true
	}
	switch f.Image.Format {
	case "dds", "exr", "hdr", "tga":
		return true
	}
	return false
}

// floatDecodeDimensions inspects only the file header prefix (zero third-party
// decoder imports) and returns the decoded dimensions when the operation will
// allocate an RGBA32F float buffer inside the decoder subprocess.
func floatDecodeDimensions(header []byte, mip int) (width, height int, isFloat bool) {
	w, h, ok, _ := floatDecodePlan(header, mip)
	return w, h, ok
}

// floatDecodePlan inspects only the bounded file header prefix. When a valid
// EXR or Radiance RGBE header exceeds scan bounds (64 KiB, 256 EXR attributes,
// or 128/4096-byte RGBE lines) before dimensions can be confirmed,
// conservativeLarge is set so the caller still acquires largeFloat(1).
func floatDecodePlan(header []byte, mip int) (width, height int, isFloat, conservativeLarge bool) {
	if mip < 0 || mip >= 16 {
		return 0, 0, false, false
	}
	switch {
	case bytes.HasPrefix(header, []byte("DDS ")):
		w, h, ok := scanDDSFloatHeader(header, mip)
		return w, h, ok, false
	case bytes.HasPrefix(header, []byte("#?RADIANCE")) || bytes.HasPrefix(header, []byte("#?RGBE")):
		if mip != 0 {
			return 0, 0, false, false
		}
		return scanRGBEFloatHeader(header)
	case bytes.HasPrefix(header, []byte{0x76, 0x2f, 0x31, 0x01}):
		if mip != 0 {
			return 0, 0, false, false
		}
		return scanEXRFloatHeader(header)
	default:
		return 0, 0, false, false
	}
}

func scanDDSFloatHeader(header []byte, mip int) (int, int, bool) {
	if len(header) < 128 {
		return 0, 0, false
	}
	if binary.LittleEndian.Uint32(header[4:8]) != 124 {
		return 0, 0, false
	}
	h := int(binary.LittleEndian.Uint32(header[12:16]))
	w := int(binary.LittleEndian.Uint32(header[16:20]))
	if !validSize(w, h) {
		return 0, 0, false
	}
	mips := int(binary.LittleEndian.Uint32(header[28:32]))
	if mips == 0 {
		mips = 1
	}
	if mips > 16 || mip >= mips {
		return 0, 0, false
	}
	if binary.LittleEndian.Uint32(header[76:80]) != 32 {
		return 0, 0, false
	}
	pfFlags := binary.LittleEndian.Uint32(header[80:84])
	isFloat := false
	if pfFlags&0x4 != 0 { // DDPF_FOURCC
		fourCC := header[84:88]
		if string(fourCC) == "DX10" {
			if len(header) < 148 {
				return 0, 0, false
			}
			dxgi := binary.LittleEndian.Uint32(header[128:132])
			isFloat = isFloatDXGIFormat(dxgi)
		} else {
			code := binary.LittleEndian.Uint32(fourCC)
			// Legacy D3DFMT_R16F..D3DFMT_A32B32G32R32F (111..116).
			isFloat = code >= 111 && code <= 116
		}
	} else {
		// Uncompressed legacy masked format: any channel wider than 16 bits decodes as float.
		for _, off := range []int{92, 96, 100, 104} {
			if bits.OnesCount32(binary.LittleEndian.Uint32(header[off:off+4])) > 16 {
				isFloat = true
				break
			}
		}
	}
	if !isFloat {
		return 0, 0, false
	}
	return max(1, w>>mip), max(1, h>>mip), true
}

func isFloatDXGIFormat(dxgi uint32) bool {
	switch dxgi {
	case 1, 2, 5, 6, 10, 15, 16, 19, 20, 21, 26, 34, 39, 40, 41, 44, 45, 46, 54, 67, 89, 94, 95, 96, 116, 117:
		return true
	default:
		return false
	}
}

func scanRGBEFloatHeader(header []byte) (int, int, bool, bool) {
	capped := len(header) >= headerScanLimit
	data := header
	nextLine := func() (line string, ok, truncated bool) {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return "", false, capped || len(data) > 4096
		}
		if i > 4096 {
			return "", false, true
		}
		b := data[:i]
		data = data[i+1:]
		return strings.TrimSpace(string(b)), true, false
	}
	magic, ok, truncated := nextLine()
	if !ok {
		return 0, 0, false, truncated
	}
	if magic != "#?RADIANCE" && magic != "#?RGBE" {
		return 0, 0, false, false
	}
	format := false
	ended := false
	for range 128 {
		l, ok, trunc := nextLine()
		if !ok {
			return 0, 0, false, trunc
		}
		if l == "" {
			ended = true
			break
		}
		if l == "FORMAT=32-bit_rle_rgbe" {
			format = true
		}
	}
	if !ended {
		return 0, 0, false, true
	}
	resLine, ok, trunc := nextLine()
	if !ok {
		return 0, 0, false, trunc
	}
	if !format {
		return 0, 0, false, false
	}
	var axisY, axisX string
	var h, w int
	if _, err := fmt.Sscan(resLine, &axisY, &h, &axisX, &w); err != nil || !validSize(w, h) ||
		(axisY != "-Y" && axisY != "+Y") || (axisX != "-X" && axisX != "+X") {
		return 0, 0, false, false
	}
	return w, h, true, false
}

func scanEXRFloatHeader(header []byte) (int, int, bool, bool) {
	if len(header) < 8 {
		return 0, 0, false, false
	}
	version := binary.LittleEndian.Uint32(header[4:8])
	// Reject deep (0x800) and multi-part (0x1000) files; flat single-part only.
	if version&0x1800 != 0 {
		return 0, 0, false, false
	}
	capped := len(header) >= headerScanLimit
	pos := 8
	for range 256 {
		if pos >= len(header) {
			return 0, 0, false, capped
		}
		if header[pos] == 0 {
			return 0, 0, false, false
		}
		nameEnd := bytes.IndexByte(header[pos:], 0)
		if nameEnd < 0 {
			return 0, 0, false, capped
		}
		if nameEnd == 0 {
			return 0, 0, false, false
		}
		name := string(header[pos : pos+nameEnd])
		pos += nameEnd + 1
		if pos >= len(header) {
			return 0, 0, false, capped
		}
		typeEnd := bytes.IndexByte(header[pos:], 0)
		if typeEnd < 0 {
			return 0, 0, false, capped
		}
		if typeEnd == 0 {
			return 0, 0, false, false
		}
		typ := string(header[pos : pos+typeEnd])
		pos += typeEnd + 1
		if pos+4 > len(header) {
			return 0, 0, false, capped
		}
		size := int(binary.LittleEndian.Uint32(header[pos : pos+4]))
		pos += 4
		if size < 0 {
			return 0, 0, false, false
		}
		if pos+size > len(header) {
			return 0, 0, false, capped
		}
		if name == "dataWindow" && typ == "box2i" && size == 16 {
			minX := int64(int32(binary.LittleEndian.Uint32(header[pos : pos+4])))
			minY := int64(int32(binary.LittleEndian.Uint32(header[pos+4 : pos+8])))
			maxX := int64(int32(binary.LittleEndian.Uint32(header[pos+8 : pos+12])))
			maxY := int64(int32(binary.LittleEndian.Uint32(header[pos+12 : pos+16])))
			w, h := maxX-minX+1, maxY-minY+1
			if w <= 0 || h <= 0 || w > 8192 || h > 8192 || !validSize(int(w), int(h)) {
				return 0, 0, false, false
			}
			return int(w), int(h), true, false
		}
		pos += size
	}
	return 0, 0, false, true
}

func (job *decodeJob) reserveFloatForHeader(header []byte, mip int) error {
	w, h, isFloat, conservativeLarge := floatDecodePlan(header, mip)
	if conservativeLarge {
		return job.reserveLargeFloat()
	}
	if isFloat {
		return job.reserveFloat(w, h)
	}
	return nil
}
