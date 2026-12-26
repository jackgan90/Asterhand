//go:build windows

package quickinput

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Chromium issues single byte ranges for metadata, playback, thumbnails and
// seeks. Never use an unvalidated Range value to size a Go allocation.
func previewRange(header string, size int64) (int64, int64, int) {
	if size <= 0 {
		return 0, 0, 416
	}
	if header == "" {
		return 0, size, 200
	}
	first, last, ok := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
	if !ok || !strings.HasPrefix(header, "bytes=") {
		return 0, 0, 416
	}
	decimal := func(s string) (int64, bool) {
		n, err := strconv.ParseUint(s, 10, 63)
		return int64(n), err == nil
	}
	if first == "" {
		n, valid := decimal(last)
		if !valid || n == 0 {
			return 0, 0, 416
		}
		n = min(n, size)
		return size - n, n, 206
	}
	start, valid := decimal(first)
	if !valid || start >= size {
		return 0, 0, 416
	}
	end := size - 1
	if last != "" {
		n, valid := decimal(last)
		if !valid || n < start {
			return 0, 0, 416
		}
		end = min(n, end)
	}
	return start, end - start + 1, 206
}

func requestRange(req *comRef) string {
	headers, err := req.object(wv2ResourceReqGetHeaders)
	if err != nil {
		return ""
	}
	defer headers.release()
	name, _ := windows.UTF16PtrFromString("Range")
	var value *uint16
	if headers.call(wv2HTTPHeadersGetHeader, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&value))) != nil || value == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	return windows.UTF16PtrToString(value)
}

// Native streams remain valid on the WebView IO thread after the callback.
// IWICStream exposes a seekable region starting at position zero. No complete
// recording, arbitrary filesystem URL, local server or Go callback is needed.
func previewStream(path string, start, length int64) *comRef {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var file *comRef
	hr, _, _ := windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHCreateStreamOnFileEx").Call(
		uintptr(unsafe.Pointer(name)), 0x20, 0, 0, 0, uintptr(unsafe.Pointer(&file))) // READ | SHARE_DENY_WRITE
	if int32(hr) < 0 || file == nil {
		return nil
	}
	defer file.release()
	factory := recordCOM("{cacaf262-9370-4615-a13b-9f5539da4c0a}", "{ec5ec8a9-c395-4314-9c77-54d7a935ff70}")
	if factory == nil {
		return nil
	}
	defer factory.release()
	region, err := factory.object(wicFactoryCreateStream)
	if err != nil {
		return nil
	}
	if region.call(wicStreamInitFromIStreamRegion, uintptr(unsafe.Pointer(file)), uintptr(start), uintptr(length)) != nil {
		region.release()
		return nil
	}
	return region
}

func (r *recordingSession) canRead(s *nativeSurface, method, uri string) bool {
	return method == "GET" && !s.closing && !s.capture.closed && s.capture.record == r &&
		r.result.url != "" && uri == r.result.url && r.ctx.Err() == nil &&
		(r.phase == "preview" || r.phase == "copying" || r.phase == "saving" || r.phase == "sending")
}

func (r *recordingSession) previewRequest(s *nativeSurface, req, args *comRef, method, uri string) bool {
	if !r.canRead(s, method, uri) {
		return false
	}
	current, err := s.core.text(wv2CoreGetSource)
	if err != nil || current != s.pageURL() {
		return false
	}
	result := r.result
	start, length, status := previewRange(requestRange(req), result.size)
	mime := "video/mp4"
	if result.format == "gif" {
		mime = "image/gif"
	}
	var stream *comRef
	if status != 416 {
		stream = previewStream(result.path, start, length)
		if stream == nil {
			return false
		}
		defer stream.release()
	}
	extra := ""
	if status == 206 {
		extra = fmt.Sprintf("Content-Range: bytes %d-%d/%d\r\n", start, start+length-1, result.size)
	} else if status == 416 {
		extra = fmt.Sprintf("Content-Range: bytes */%d\r\n", result.size)
	}
	headers, _ := windows.UTF16PtrFromString(fmt.Sprintf(
		"Content-Type: %s\r\nContent-Length: %d\r\nAccept-Ranges: bytes\r\n%sCache-Control: no-store\r\nX-Content-Type-Options: nosniff", mime, length, extra))
	reason, _ := windows.UTF16PtrFromString("Response")
	var response *comRef
	err = s.environment.call(wv2EnvCreateWebResourceResponse, uintptr(unsafe.Pointer(stream)), uintptr(status), uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(headers)), uintptr(unsafe.Pointer(&response)))
	if err != nil {
		return false
	}
	defer response.release()
	return args.call(wv2ResourceArgsPutResponse, uintptr(unsafe.Pointer(response))) == nil
}
