package chatmedia

import (
	"bytes"
	"encoding/base64"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	dds "github.com/kaiser-chris/dds-go"
	exr "github.com/mrjoshuak/go-openexr/exr"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func TestEXRPreservesLinearPixels(t *testing.T) {
	job := testDecodeJob(t)
	path := filepath.Join(t.TempDir(), "sample.exr")
	w, err := exr.NewRGBAOutputFile(path, 8, 4)
	if err != nil {
		t.Fatal(err)
	}
	src := exr.NewRGBAImage(image.Rect(0, 0, 8, 4))
	src.SetRGBA(6, 3, 4, -.25, .5, .75)
	if err = w.WriteRGBA(src); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := job.decodeEXR(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.Float32(6, 3); got != [4]float32{4, -.25, .5, .75} {
		t.Fatal(got)
	}
	lo, hi := toneMap(raw, -2).NRGBAAt(6, 3), toneMap(raw, 2).NRGBAAt(6, 3)
	if lo.R >= hi.R || lo.A != 191 || lo.G != 0 {
		t.Fatal(lo, hi)
	}
	if _, err := job.decodeEXR(data[:24]); err == nil {
		t.Fatal("short")
	}
}

func TestRadianceAndSample(t *testing.T) {
	job := testDecodeJob(t)
	d := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 8\n"), 2, 2, 0, 8, 136, 128, 136, 64, 136, 32, 136, 130)
	st := Open(t.TempDir())
	r, err := st.Upload(t.Context(), "", wire.ImageTransfer{Name: "light.hdr", Final: true, Data: base64.StdEncoding.EncodeToString(d)})
	if err != nil || !r.Image.HDR {
		t.Fatal(err)
	}
	q := wire.ImageTransfer{ID: r.ID, Variant: "pixel", X: 7}
	v, err := st.Read(t.Context(), "", "", q, nil)
	if err != nil || v.RGBA[0] != 2 || v.RGBA[1] != 1 || v.RGBA[2] != .5 || v.RGBA[3] != 1 {
		t.Fatal(v, err)
	}
	q.X = 8
	if _, err = st.Read(t.Context(), "", "", q, nil); err == nil {
		t.Fatal("invalid x")
	}
	q = wire.ImageTransfer{ID: r.ID, Variant: "preview", Exposure: -4}
	a, err := st.Read(t.Context(), "", "", q, nil)
	if err != nil {
		t.Fatal(err)
	}
	q.Exposure = 1
	b, err := st.Read(t.Context(), "", "", q, nil)
	if err != nil || a.Data == b.Data {
		t.Fatal("exposure cache", err)
	}
	if _, err := job.decodeRGBE(d[:len(d)-1]); err == nil {
		t.Fatal("short")
	}
	old := append([]byte("#?RGBE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 -X 2\n"), 128, 64, 32, 130, 1, 1, 1, 1)
	if im, err := job.decodeRGBE(old); err != nil || im.Float32(0, 0)[0] != 2 {
		t.Fatal(err)
	}
}

func TestDDSSubresources(t *testing.T) {
	job := testDecodeJob(t)
	var faces [6]image.Image
	for i := range faces {
		im := image.NewNRGBA(image.Rect(0, 0, 8, 8))
		for y := range 8 {
			for x := range 8 {
				im.SetNRGBA(x, y, color.NRGBA{R: byte(30 * i), A: 255})
			}
		}
		faces[i] = im
	}
	var b bytes.Buffer
	opts := &dds.EncodeOptions{MipLevels: dds.AllMipLevels}
	if err := dds.EncodeCube(&b, faces, opts); err != nil {
		t.Fatal(err)
	}
	im, _, err := job.rawTexture(b.Bytes(), wire.ImageTransfer{Face: "-Z", Mip: 1})
	if err != nil || im.Bounds().Dx() != 4 || im.At(0, 0).(color.NRGBA).R != 150 {
		t.Fatal("cube", err)
	}
	b.Reset()
	if err := dds.EncodeArray(&b, faces[:], opts); err != nil {
		t.Fatal(err)
	}
	im, _, err = job.rawTexture(b.Bytes(), wire.ImageTransfer{Layer: 2, Mip: 3})
	if err != nil || im.Bounds().Dx() != 1 || im.At(0, 0).(color.NRGBA).R != 60 {
		t.Fatal("array", err)
	}
	if _, _, err = job.rawTexture(b.Bytes(), wire.ImageTransfer{Layer: 6}); err == nil {
		t.Fatal("bounds")
	}
}

func TestTiledEXRAllTiles(t *testing.T) {
	job := testDecodeJob(t)
	for _, width := range []int{7, 11} {
		const height = 6
		src := exr.NewRGBAImage(image.Rect(0, 0, width, height))
		for y := range height {
			for x := range width {
				src.SetRGBA(x, y, float32(x+1), float32(y+1), .5, 1)
			}
		}
		path := filepath.Join(t.TempDir(), "tiled.exr")
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		w, err := exr.NewTiledRGBAOutputFile(file, width, height, 4, 4, false)
		if err == nil {
			err = w.WriteRGBA(src)
		}
		if closeErr := file.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := job.decodeEXR(data)
		if err != nil {
			t.Errorf("width=%d: %v", width, err)
			continue
		}
		for _, p := range []image.Point{{0, 0}, {width - 1, 0}, {0, height - 1}, {width - 1, height - 1}} {
			if pixel := got.Float32(p.X, p.Y); pixel != [4]float32{float32(p.X + 1), float32(p.Y + 1), .5, 1} {
				t.Errorf("width=%d pixel %v: %v", width, p, pixel)
			}
		}
	}
}
