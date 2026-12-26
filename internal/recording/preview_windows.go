//go:build windows

package recording

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// PreviewRange parses a single HTTP byte range for Chromium preview playback.
func PreviewRange(header string, size int64) (int64, int64, int) {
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

func requestRange(req *webviewhost.ComRef) string {
	headers, err := req.Object(webviewhost.Wv2ResourceReqGetHeaders)
	if err != nil {
		return ""
	}
	defer headers.Release()
	name, _ := windows.UTF16PtrFromString("Range")
	var value *uint16
	if headers.Call(webviewhost.Wv2HTTPHeadersGetHeader, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&value))) != nil || value == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	return windows.UTF16PtrToString(value)
}

// PreviewStream returns a seekable IWICStream region backed by the staged file.
func PreviewStream(path string, start, length int64) *webviewhost.ComRef {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var file *webviewhost.ComRef
	hr, _, _ := webviewhost.ShlwapiDLL.NewProc("SHCreateStreamOnFileEx").Call(
		uintptr(unsafe.Pointer(name)), 0x20, 0, 0, 0, uintptr(unsafe.Pointer(&file)),
	) // READ | SHARE_DENY_WRITE
	if int32(hr) < 0 || file == nil {
		return nil
	}
	defer file.Release()
	factory := webviewhost.CoCreateInstance("{cacaf262-9370-4615-a13b-9f5539da4c0a}", "{ec5ec8a9-c395-4314-9c77-54d7a935ff70}")
	if factory == nil {
		return nil
	}
	defer factory.Release()
	region, err := factory.Object(webviewhost.WicFactoryCreateStream)
	if err != nil {
		return nil
	}
	if region.Call(webviewhost.WicStreamInitFromIStreamRegion, uintptr(unsafe.Pointer(file)), uintptr(start), uintptr(length)) != nil {
		region.Release()
		return nil
	}
	return region
}

// CanRead reports whether method and uri may read this recording's preview.
func (r *Session) CanRead(s *webviewhost.Surface, active bool, method, uri string) bool {
	return method == "GET" && active && !s.Closing() &&
		r.result.URL != "" && uri == r.result.URL && r.ctx != nil && r.ctx.Err() == nil &&
		(r.phase == "preview" || r.phase == "copying" || r.phase == "saving" || r.phase == "sending")
}

// PreviewRequest serves byte-range responses for the active recording preview.
func (r *Session) PreviewRequest(s *webviewhost.Surface, active bool, req, args *webviewhost.ComRef, method, uri string) bool {
	if !r.CanRead(s, active, method, uri) {
		return false
	}
	current, err := s.Core().Text(webviewhost.Wv2CoreGetSource)
	if err != nil || current != s.PageURL() {
		return false
	}
	result := r.result
	start, length, status := PreviewRange(requestRange(req), result.Size)
	mime := "video/mp4"
	if result.Format == "gif" {
		mime = "image/gif"
	}
	var stream *webviewhost.ComRef
	if status != 416 {
		stream = PreviewStream(result.Path, start, length)
		if stream == nil {
			return false
		}
		defer stream.Release()
	}
	extra := ""
	if status == 206 {
		extra = fmt.Sprintf("Content-Range: bytes %d-%d/%d\r\n", start, start+length-1, result.Size)
	} else if status == 416 {
		extra = fmt.Sprintf("Content-Range: bytes */%d\r\n", result.Size)
	}
	headers, _ := windows.UTF16PtrFromString(fmt.Sprintf(
		"Content-Type: %s\r\nContent-Length: %d\r\nAccept-Ranges: bytes\r\n%sCache-Control: no-store\r\nX-Content-Type-Options: nosniff",
		mime, length, extra,
	))
	reason, _ := windows.UTF16PtrFromString("Response")
	var response *webviewhost.ComRef
	err = s.Environment().Call(
		webviewhost.Wv2EnvCreateWebResourceResponse,
		uintptr(unsafe.Pointer(stream)), uintptr(status),
		uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(headers)),
		uintptr(unsafe.Pointer(&response)),
	)
	if err != nil {
		return false
	}
	defer response.Release()
	return args.Call(webviewhost.Wv2ResourceArgsPutResponse, uintptr(unsafe.Pointer(response))) == nil
}
