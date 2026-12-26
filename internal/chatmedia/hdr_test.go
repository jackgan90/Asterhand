package chatmedia

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	dds "github.com/kaiser-chris/dds-go"
	exr "github.com/mrjoshuak/go-openexr/exr"
)

func uploadFixture(t *testing.T, st *Store, name string, data []byte) wire.ImageResult {
	t.Helper()
	r, err := st.Upload(t.Context(), "", wire.ImageTransfer{
		Name:  name,
		Final: true,
		Data:  base64.StdEncoding.EncodeToString(data),
	})
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return r
}

func decodeReadPNG(t *testing.T, res wire.ImageResult) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return im
}

func TestEXRPreservesLinearPixels(t *testing.T) {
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

	st := Open(t.TempDir())
	r := uploadFixture(t, st, "sample.exr", data)
	if !r.Image.HDR || r.Image.Format != "exr" || r.Image.Width != 8 || r.Image.Height != 4 {
		t.Fatalf("unexpected exr metadata: %+v", r.Image)
	}

	pix, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "pixel", X: 6, Y: 3}, nil)
	if err != nil || pix.SampleFormat != "float" || len(pix.RGBA) != 4 ||
		pix.RGBA[0] != 4 || pix.RGBA[1] != -0.25 || pix.RGBA[2] != 0.5 || pix.RGBA[3] != 0.75 {
		t.Fatalf("linear pixel: %+v err=%v", pix, err)
	}

	loRes, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "preview", Exposure: -2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hiRes, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "preview", Exposure: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lo := color.NRGBAModel.Convert(decodeReadPNG(t, loRes).At(6, 3)).(color.NRGBA)
	hi := color.NRGBAModel.Convert(decodeReadPNG(t, hiRes).At(6, 3)).(color.NRGBA)
	if lo.R >= hi.R || lo.A != 191 || lo.G != 0 {
		t.Fatalf("exposure mismatch: lo=%v hi=%v", lo, hi)
	}

	// Verify Store.Decode model_input path renders tone-mapped NRGBA.
	files, err := st.Resolve("", []string{r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Decode(t.Context(), files[0], func(im image.Image) error {
		if im.Bounds() != image.Rect(0, 0, 8, 4) {
			t.Fatalf("decoded bounds: %v", im.Bounds())
		}
		return nil
	}); err != nil {
		t.Fatalf("Store.Decode exr: %v", err)
	}

	if _, err := st.Upload(t.Context(), "", wire.ImageTransfer{
		Name: "short.exr", Final: true, Data: base64.StdEncoding.EncodeToString(data[:24]),
	}); err == nil {
		t.Fatal("short exr accepted")
	}
}

func TestRadianceAndSample(t *testing.T) {
	d := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 8\n"), 2, 2, 0, 8, 136, 128, 136, 64, 136, 32, 136, 130)
	st := Open(t.TempDir())
	r := uploadFixture(t, st, "light.hdr", d)
	if !r.Image.HDR || r.Image.Format != "hdr" {
		t.Fatalf("unexpected hdr metadata: %+v", r.Image)
	}
	q := wire.ImageTransfer{ID: r.ID, Variant: "pixel", X: 7}
	v, err := st.Read(t.Context(), "", "", q, nil)
	if err != nil || v.SampleFormat != "float" || v.RGBA[0] != 2 || v.RGBA[1] != 1 || v.RGBA[2] != .5 || v.RGBA[3] != 1 {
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
	if _, err := st.Upload(t.Context(), "", wire.ImageTransfer{
		Name: "short.hdr", Final: true, Data: base64.StdEncoding.EncodeToString(d[:len(d)-1]),
	}); err == nil {
		t.Fatal("short rgbe accepted")
	}
	old := append([]byte("#?RGBE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 -X 2\n"), 128, 64, 32, 130, 1, 1, 1, 1)
	oldRes := uploadFixture(t, st, "old.hdr", old)
	oldPix, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: oldRes.ID, Variant: "pixel", X: 0, Y: 0}, nil)
	if err != nil || oldPix.RGBA[0] != 2 {
		t.Fatalf("old RLE pixel: %+v err=%v", oldPix, err)
	}
}

func TestDDSSubresources(t *testing.T) {
	st := Open(t.TempDir())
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
	cube := uploadFixture(t, st, "cube.dds", b.Bytes())
	cubePrev, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: cube.ID, Variant: "preview", Face: "-Z", Mip: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	im := decodeReadPNG(t, cubePrev)
	if im.Bounds().Dx() != 4 || color.NRGBAModel.Convert(im.At(0, 0)).(color.NRGBA).R != 150 {
		t.Fatalf("cube: bounds=%v pixel=%v", im.Bounds(), im.At(0, 0))
	}

	b.Reset()
	if err := dds.EncodeArray(&b, faces[:], opts); err != nil {
		t.Fatal(err)
	}
	arr := uploadFixture(t, st, "array.dds", b.Bytes())
	arrPrev, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: arr.ID, Variant: "preview", Layer: 2, Mip: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	im = decodeReadPNG(t, arrPrev)
	if im.Bounds().Dx() != 1 || color.NRGBAModel.Convert(im.At(0, 0)).(color.NRGBA).R != 60 {
		t.Fatalf("array: bounds=%v pixel=%v", im.Bounds(), im.At(0, 0))
	}
	if _, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: arr.ID, Variant: "preview", Layer: 6}, nil); err == nil {
		t.Fatal("out-of-bounds layer accepted")
	}
}

func TestTiledEXRAllTiles(t *testing.T) {
	st := Open(t.TempDir())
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
		r := uploadFixture(t, st, "tiled.exr", data)
		for _, p := range []image.Point{{0, 0}, {width - 1, 0}, {0, height - 1}, {width - 1, height - 1}} {
			got, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "pixel", X: p.X, Y: p.Y}, nil)
			if err != nil || got.RGBA[0] != float64(p.X+1) || got.RGBA[1] != float64(p.Y+1) || got.RGBA[2] != 0.5 || got.RGBA[3] != 1 {
				t.Errorf("width=%d pixel %v: %+v err=%v", width, p, got, err)
			}
		}
	}
}
