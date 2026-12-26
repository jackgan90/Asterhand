//go:build windows

package capture

import (
	"encoding/binary"
	"encoding/json"
	"strconv"
	"sync"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// Both transports describe the same frozen frame. Keep its private URL valid
// until initialized so a failed canvas upload can still load the original BMP.
func (c *captureSurface) frameInit(s *webviewhost.Surface) map[string]any {
	b := c.frame.bounds
	init := map[string]any{
		"kind": "init", "generation": s.Epoch(), "theme": s.Theme(), "locale": s.Locale(),
		"mode": c.mode, "label": c.label, "monitors": c.frame.displays,
		"x": b.Min.X, "y": b.Min.Y, "width": b.Dx(), "height": b.Dy(),
		"src": Origin + "/frame-" + s.Epoch(),
	}
	if c.mode != "edit" && len(c.frame.windows) != 0 {
		init["windows"] = c.frame.windows
		init["monitors"] = captureDragMetrics(c.frame.displays)
		// Sample near presentation, after any cold WebView startup delay.
		p := cursorPoint().Sub(b.Min)
		init["cursor"] = map[string]int{"x": p.X, "y": p.Y}
	}
	return init
}

func (c *captureSurface) sendSharedFrame(s *webviewhost.Surface) error {
	// ScreenBitmap stores top-down BGRA after the BMP and DIB headers.
	const header = 14 + 40
	w, h := c.frame.bounds.Dx(), c.frame.bounds.Dy()
	if (c.mode != "screen" && c.mode != "chat") || c.frame.mime != "image/bmp" ||
		!ValidFrameSize(w, h) || len(c.frame.pixels) != header+4*w*h {
		return windows.ERROR_INVALID_DATA
	}
	// CreateSharedBuffer takes a UINT64 by value, one slot on Windows x64.
	if strconv.IntSize != 64 {
		return windows.ERROR_NOT_SUPPORTED
	}
	current, err := s.Core().Text(webviewhost.Wv2CoreGetSource)
	if err != nil || current != s.PageURL() || s.Role() != c || c.closed || s.Closing() || !s.DocumentReady() {
		return i18n.Err("err.quickinput.invalid_origin")
	}
	data, err := json.Marshal(c.frameInit(s))
	if err != nil {
		return err
	}
	metadata, err := windows.UTF16PtrFromString(string(data))
	if err != nil {
		return err
	}

	// ICoreWebView2Environment12 and ICoreWebView2_17, SDK 1.0.2792.45.
	env, err := s.Environment().Query("{f503db9b-739f-48dd-b151-fdfcf253f54e}")
	if err != nil {
		return err
	}
	defer env.Release()
	core, err := s.Core().Query("{702e75d4-fd44-434d-9d70-1a68a6b1192a}")
	if err != nil {
		return err
	}
	defer core.Release()
	return postSharedFrame(env, core, c.frame.pixels[header:], metadata)
}

func postSharedFrame(env, core *webviewhost.ComRef, bgra []byte, metadata *uint16) error {
	var buffer *webviewhost.ComRef
	if err := env.Call(webviewhost.Wv2EnvCreateSharedBuffer, uintptr(len(bgra)), uintptr(unsafe.Pointer(&buffer))); err != nil {
		return err
	}
	if buffer == nil {
		return windows.ERROR_INVALID_HANDLE
	}
	defer buffer.Release()
	// Close only the native view. Once posted, a cleanup error must not send a
	// second init. Releasing our last COM reference also retires the mapping.
	defer buffer.Call(webviewhost.Wv2SharedBufferClose)

	var size uint64
	if err := buffer.Call(webviewhost.Wv2SharedBufferGetSize, uintptr(unsafe.Pointer(&size))); err != nil {
		return err
	}
	if size != uint64(len(bgra)) {
		return windows.ERROR_INVALID_DATA
	}
	var address *byte
	if err := buffer.Call(webviewhost.Wv2SharedBufferGetBuffer, uintptr(unsafe.Pointer(&address))); err != nil {
		return err
	}
	if address == nil {
		return windows.ERROR_INVALID_ADDRESS
	}
	writeDesktopRGBA(unsafe.Slice(address, len(bgra)), bgra)
	return core.Call(webviewhost.Wv2Core17PostSharedBufferToScript, uintptr(unsafe.Pointer(buffer)), webviewhost.Wv2SharedBufferAccessReadOnly, uintptr(unsafe.Pointer(metadata)))
}

// Split large 4K frames into at most four disjoint ranges. Only byte slices
// reach workers. Finish every write before the STA posts or closes the buffer.
func writeDesktopRGBA(dst, src []byte) {
	const block = 8 << 20
	if len(src) <= block {
		convertDesktopPixels(dst, src)
		return
	}
	const maxWorkers = 4
	pixels := len(src) / 4
	stride := max(block, 4*((pixels+maxWorkers-1)/maxWorkers))
	var group sync.WaitGroup
	for start := stride; start < len(src); start += stride {
		end := min(start+stride, len(src))
		group.Go(func() { convertDesktopPixels(dst[start:end], src[start:end]) })
	}
	convertDesktopPixels(dst[:stride], src[:stride])
	group.Wait()
}

func convertDesktopPixels(rgba, bgra []byte) {
	// Convert one pixel per load/store. The high byte in the source DIB
	// is reserved, so the desktop is always made opaque.
	for i := 0; i < len(bgra); i += 4 {
		v := binary.LittleEndian.Uint32(bgra[i:])
		rgb := (v&0xff)<<16 | v&0xff00 | (v>>16)&0xff
		binary.LittleEndian.PutUint32(rgba[i:], 0xff000000|rgb)
	}
}
