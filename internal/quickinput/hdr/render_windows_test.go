//go:build windows

package hdr

import (
	"bytes"
	"image"
	"testing"
	"unsafe"
)

// WARP runs the same HLSL and readback as a hardware output. Use exact
// binary16 samples, including values above one and outside the sRGB gamut.
func TestHDRSoftHighlight(t *testing.T) {
	r := newRenderer(nil)
	if r == nil {
		t.Fatal("D3D11 WARP or shader setup failed")
	}
	defer r.close()
	const (
		half   = 0x3800
		one    = 0x3c00
		two    = 0x4000
		three  = 0x4200
		six    = 0x4600
		twelve = 0x4a00
	)
	row := [][4]uint16{
		{0, 0, 0, one}, {one, one, one, one}, {two, two, two, one}, {three, three, three, one},
		{six, six, six, one}, {twelve, twelve, twelve, one}, {six, three, half, one}, {0xb800, one, two, one},
	}
	d := textureDesc{width: uint32(len(row)), height: 1, format: rgba16Float, bind: bindResource}
	pixels := renderSamples(t, r, d, row, 3, rotateIdentity, 0)
	for x, want := range []byte{0, 156, 214, 234, 247, 251} {
		p := pixels[4*x:][:4]
		if p[0] != p[1] || p[1] != p[2] || absDiff(p[0], want) > 1 || p[3] != 255 {
			t.Fatalf("gray %d: BGRA %v, want %d", x, p, want)
		}
	}
	if p := pixels[24:28]; !(p[0] < p[1] && p[1] < p[2] && p[2] < 255 && p[3] == 255) {
		t.Fatalf("highlight color lost: %v", p)
	}
	if p := pixels[28:32]; !(p[0] > p[1] && p[1] > p[2] && p[2] == 0 && p[3] == 255) {
		t.Fatalf("gamut handling: %v", p)
	}

	// Reuse the device with no headroom above the new screen's reference
	// white. Neither the previous peak nor the previous white may leak.
	d.width = 3
	d.bind = 0 // exercise the copy path for non-SRV duplication surfaces
	got := renderSamples(t, r, d, row[:3], 2, rotateIdentity, 0)
	if !bytes.Equal(got, []byte{0, 0, 0, 255, 188, 188, 188, 255, 255, 255, 255, 255}) {
		t.Fatalf("SDR %v", got)
	}
}

func absDiff(a, b byte) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func renderSamples(t *testing.T, r *renderer, d textureDesc, pixels [][4]uint16, white float32, rotation uint32, padding int) []byte {
	t.Helper()
	data := initialData{data: unsafe.Pointer(&pixels[0]), pitch: d.width * 8}
	src := r.texture(d, &data)
	if src == nil {
		t.Fatal("FP16 texture")
	}
	defer src.close()
	s := screen{white, rotation, d.width, d.height}
	size := s.size()
	stride := size.X*4 + padding
	dst := bytes.Repeat([]byte{0x55}, size.Y*stride)
	if !r.render(src, d, s, dst, stride) {
		t.Fatal("render failed")
	}
	return dst
}

func TestHDRRotationAndPitch(t *testing.T) {
	r := newRenderer(nil)
	if r == nil {
		t.Fatal("WARP renderer")
	}
	defer r.close()
	const one = 0x3c00
	// Two rows: red, green, blue / white, black, cyan.
	source := [][4]uint16{{one, 0, 0, one}, {0, one, 0, one}, {0, 0, one, one}, {one, one, one, one}, {0, 0, 0, one}, {0, one, one, one}}
	colors := [][4]byte{{0, 0, 255, 255}, {0, 255, 0, 255}, {255, 0, 0, 255}, {255, 255, 255, 255}, {0, 0, 0, 255}, {255, 255, 0, 255}}
	d := textureDesc{width: 3, height: 2, format: rgba16Float, bind: bindResource}
	for _, tc := range []struct {
		rotation uint32
		width    int
		indices  []int
	}{
		{rotateIdentity, 3, []int{0, 1, 2, 3, 4, 5}},
		{rotate90, 2, []int{3, 0, 4, 1, 5, 2}},
		{rotate180, 3, []int{5, 4, 3, 2, 1, 0}},
		{rotate270, 2, []int{2, 5, 1, 4, 0, 3}},
	} {
		got := renderSamples(t, r, d, source, 1, tc.rotation, 4)
		var want []byte
		for i, v := range tc.indices {
			want = append(want, colors[v][:]...)
			if (i+1)%tc.width == 0 {
				want = append(want, 0x55, 0x55, 0x55, 0x55)
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("rotation %d: %v, want %v", tc.rotation, got, want)
		}
	}
}

func TestHDROutputSelection(t *testing.T) {
	left := image.Rect(-1920, -100, 0, 980)
	d := outputDesc{left: -1920, top: -100, bottom: 980, rotation: rotateIdentity, attached: 1, colorSpace: 12}
	if got, ok := d.matches([]image.Rectangle{left}); !ok || got != left {
		t.Fatal("missing HDR panel")
	}
	if _, ok := d.matches([]image.Rectangle{image.Rect(0, 0, 100, 200)}); ok {
		t.Fatal("outside capture")
	}
	d.colorSpace = 0
	if _, ok := d.matches([]image.Rectangle{left}); ok {
		t.Fatal("SDR display selected")
	}
	for _, hr := range []uintptr{0x80070005, 0x887a0026, 0x887a0028, 0x887a002b} {
		if failure(hr) != Unavailable {
			t.Fatalf("retry after access error: %x", hr)
		}
	}
	if failure(0x887a0004) != UseGDI {
		t.Fatal("unsupported hardware must retain screenshot capability")
	}
}

func TestHDRNativeLayout(t *testing.T) {
	if unsafe.Sizeof(displayPath{}) != 72 || unsafe.Sizeof(deviceHeader{}) != 20 || unsafe.Sizeof(textureDesc{}) != 44 ||
		unsafe.Sizeof(frameInfo{}) != 48 || unsafe.Offsetof(frameInfo{}.protected) != 24 ||
		unsafe.Offsetof(outputDesc{}.colorSpace) != 92+unsafe.Sizeof(uintptr(0)) {
		t.Fatal("Windows SDK ABI mismatch")
	}
}
