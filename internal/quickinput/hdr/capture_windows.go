//go:build windows

package hdr

import (
	"image"
	"time"
	"unsafe"
)

type Result int

const (
	// UseGDI is safe only when the HDR path could not supply an image.
	UseGDI Result = iota
	Captured
	Unavailable
)

// DXGI_OUTDUPL_FRAME_INFO. A pointer-only update has no new desktop pixels.
type frameInfo struct {
	present, mouse                    int64
	accumulated, coalesced, protected uint32
	_                                 [5]uint32
}

func failure(hr uintptr) Result {
	switch uint32(hr) {
	case 0x80070005, // E_ACCESSDENIED
		0x887a0026, // DXGI_ERROR_ACCESS_LOST
		0x887a0028, // DXGI_ERROR_SESSION_DISCONNECTED
		0x887a002b: // DXGI_ERROR_ACCESS_DENIED
		return Unavailable
	}
	return UseGDI
}

// Read writes top-down BGRA directly into the caller's monitor rectangle.
func (outputs Outputs) Read(rect image.Rectangle, dst []byte, stride int) Result {
	m := outputs[rect]
	if m == nil {
		return UseGDI
	}
	return m.read(dst, stride)
}

// Duplicate for this shot only: an idle editor must never watch the desktop.
func (m *Output) read(dst []byte, stride int) Result {
	formats := [2]uint32{rgba16Float, bgra8UNorm}
	var session *object
	hr := m.output.call(duplicateOutput1, uintptr(unsafe.Pointer(m.renderer.device)), 0, uintptr(len(formats)),
		uintptr(unsafe.Pointer(&formats[0])), uintptr(unsafe.Pointer(&session)))
	if int32(hr) < 0 {
		return failure(hr)
	}
	defer session.close()
	defer m.renderer.context.call(flush)

	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		ms := time.Until(deadline).Milliseconds()
		if ms <= 0 {
			return UseGDI
		}
		var info frameInfo
		var frame *object
		hr = session.call(acquireNextFrame, uintptr(ms), uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&frame)))
		if int32(hr) < 0 {
			return failure(hr)
		}
		if info.present == 0 && info.protected == 0 {
			frame.close()
			if int32(session.call(releaseFrame)) < 0 {
				return Unavailable
			}
			continue
		}
		result := m.readFrame(frame, dst, stride)
		frame.close()
		if int32(session.call(releaseFrame)) < 0 || info.protected != 0 && result != Captured {
			return Unavailable
		}
		return result
	}
}

func (m *Output) readFrame(frame *object, dst []byte, stride int) Result {
	if frame == nil {
		return Unavailable
	}
	texture := frame.query(&textureID)
	if texture == nil {
		return Unavailable
	}
	defer texture.close()
	var d textureDesc
	texture.call(getTextureDesc, uintptr(unsafe.Pointer(&d)))
	s := screen{m.white, m.rotation, d.width, d.height}
	if s.size() != m.rect.Size() {
		return Unavailable
	}
	if d.format != rgba16Float {
		return UseGDI
	}
	if !m.renderer.render(texture, d, s, dst, stride) {
		return Unavailable
	}
	return Captured
}
