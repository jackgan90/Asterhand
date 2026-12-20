//go:build windows

package quickinput

import (
	"bytes"
	"image"
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCaptureSharedFrameInit(t *testing.T) {
	displays := []captureDisplay{{X: -1920, Y: -360, Width: 1920, Height: 1080, DPI: 120},
		{Width: 3840, Height: 2160, DPI: 144}}
	c := &captureSurface{id: "job", mode: "chat", label: "图像", frame: captureFrame{
		bounds: desktopBounds(displays), displays: displays,
	}}
	s := &nativeSurface{theme: "frost", locale: "zh-CN", epoch: "new-document"}
	want := map[string]any{
		"kind": "init", "generation": "new-document", "theme": "frost", "locale": "zh-CN",
		"mode": "chat", "label": "图像", "monitors": displays,
		"x": -1920, "y": -360, "width": 5760, "height": 2520,
		"src": captureOrigin + "/frame-new-document",
	}
	if got := c.frameInit(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("init = %#v", got)
	}
}

func TestCaptureSharedFrameRejectsNonDesktopData(t *testing.T) {
	for _, tc := range []struct {
		mode, mime string
		pixels     []byte
	}{
		{"edit", "image/bmp", screenBitmap(2, 2)},
		{"screen", "image/png", screenBitmap(2, 2)},
		{"chat", "image/bmp", screenBitmap(1, 2)},
		{"screen", "image/bmp", nil},
	} {
		c := &captureSurface{mode: tc.mode, frame: captureFrame{
			bounds: image.Rect(0, 0, 2, 2), mime: tc.mime, pixels: tc.pixels,
		}}
		if err := c.sendSharedFrame(&nativeSurface{}); err != windows.ERROR_INVALID_DATA {
			t.Fatalf("%s %s (%d bytes) reached WebView: %v", tc.mode, tc.mime, len(tc.pixels), err)
		}
	}
}

// Only the slots exercised by postSharedFrame are populated. Use the real
// comRef calling convention without starting a browser or reading the desktop.
type testCaptureMapping struct {
	comRef
	fail  string
	bytes []byte
	trace string
}

const mappingFailure = 0x80004005 // E_FAIL

var testCaptureMappingTable = [128]uintptr{
	24: windows.NewCallback(func(m *testCaptureMapping, size uintptr, out **comRef) uintptr {
		m.trace += "create"
		if m.fail == "create" {
			return mappingFailure
		}
		m.bytes = make([]byte, size)
		*out = &m.comRef
		return 0
	}),
	3: windows.NewCallback(func(m *testCaptureMapping, size *uint64) uintptr {
		*size = uint64(len(m.bytes))
		if m.fail == "size" {
			*size -= 1
		}
		return 0
	}),
	4: windows.NewCallback(func(m *testCaptureMapping, p **byte) uintptr {
		if m.fail == "address" {
			return mappingFailure
		}
		*p = &m.bytes[0]
		return 0
	}),
	116: windows.NewCallback(func(m *testCaptureMapping, buffer *comRef, access uintptr, metadata *uint16) uintptr {
		m.trace += " post"
		if m.fail == "post" || access != 0 || buffer != &m.comRef || windows.UTF16PtrToString(metadata) != `{"label":"图像"}` {
			return mappingFailure
		}
		return 0
	}),
	7: windows.NewCallback(func(m *testCaptureMapping) uintptr {
		m.trace += " close"
		if m.fail == "close" {
			return mappingFailure
		}
		return 0
	}),
	2: windows.NewCallback(func(m *testCaptureMapping) uintptr {
		m.trace += " release"
		return 0
	}),
}

func TestCaptureSharedFrameRanges(t *testing.T) {
	// Not a multiple of the chunk size. Verify every pixel, including the
	// final partial range and the boundaries between adjacent workers.
	data := make([]byte, 17<<20+12)
	for i := range data {
		data[i] = byte(i)
	}
	got := make([]byte, len(data))
	writeDesktopRGBA(got, data)
	for i := 0; i < len(data); i += 4 {
		if got[i] != data[i+2] || got[i+1] != data[i+1] || got[i+2] != data[i] || got[i+3] != 255 {
			t.Fatalf("mismatch at byte %d", i)
		}
	}
}

func TestCaptureSharedFrameMapping(t *testing.T) {
	bgra := []byte{11, 22, 33, 0, 41, 52, 63, 80, 88, 99, 100, 255, 0, 0, 0, 0}
	rgba := []byte{33, 22, 11, 255, 63, 52, 41, 255, 100, 99, 88, 255, 0, 0, 0, 255}
	metadata, err := windows.UTF16PtrFromString(`{"label":"图像"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fail, trace string
		retry       bool
	}{
		{"", "create post close release", false},
		{"create", "create", true},
		{"size", "create close release", true},
		{"address", "create close release", true},
		{"post", "create post close release", true},
		{"close", "create post close release", false},
	} {
		m := &testCaptureMapping{comRef: comRef{&testCaptureMappingTable}, fail: tc.fail}
		src := bytes.Clone(bgra)
		err := postSharedFrame(&m.comRef, &m.comRef, src, metadata)
		if (err != nil) != tc.retry || m.trace != tc.trace || !bytes.Equal(src, bgra) {
			t.Fatalf("failure %q: trace %q, input %v, error %v", tc.fail, m.trace, src, err)
		}
		if !tc.retry && !bytes.Equal(m.bytes, rgba) {
			t.Fatalf("shared pixels = %v, want %v", m.bytes, rgba)
		}
	}
}
