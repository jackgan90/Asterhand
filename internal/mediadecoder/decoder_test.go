package mediadecoder

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	dds "github.com/kaiser-chris/dds-go"
	exr "github.com/mrjoshuak/go-openexr/exr"
)

func TestEXRPreservesLinearPixelsAndTiledReads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.exr")
	w, err := exr.NewRGBAOutputFile(path, 8, 4)
	if err != nil {
		t.Fatal(err)
	}
	src := exr.NewRGBAImage(image.Rect(0, 0, 8, 4))
	src.SetRGBA(6, 3, 4, -.25, .5, .75)
	if err = w.WriteRGBA(src); err != nil {
		t.Fatal(err)
	}

	insp := Execute(Request{Op: OpInspect, InputPath: path, Name: "sample.exr"})
	if !insp.OK || insp.Format != "exr" || !insp.HDR || insp.Width != 8 || insp.Height != 4 {
		t.Fatalf("unexpected inspect: %+v", insp)
	}

	pix := Execute(Request{Op: OpPixel, InputPath: path, Name: "sample.exr", X: 6, Y: 3})
	if !pix.OK || pix.SampleFormat != "float" || len(pix.RGBA) != 4 ||
		pix.RGBA[0] != 4 || pix.RGBA[1] != -0.25 || pix.RGBA[2] != 0.5 || pix.RGBA[3] != 0.75 {
		t.Fatalf("unexpected pixel: %+v", pix)
	}

	loPath := filepath.Join(dir, "lo.png")
	hiPath := filepath.Join(dir, "hi.png")
	if resp := Execute(Request{Op: OpPreview, InputPath: path, Name: "sample.exr", OutputPath: loPath, Variant: "preview", Exposure: -2}); !resp.OK {
		t.Fatalf("lo preview failed: %+v", resp)
	}
	if resp := Execute(Request{Op: OpPreview, InputPath: path, Name: "sample.exr", OutputPath: hiPath, Variant: "preview", Exposure: 2}); !resp.OK {
		t.Fatalf("hi preview failed: %+v", resp)
	}
	loImg := decodePNGFile(t, loPath)
	hiImg := decodePNGFile(t, hiPath)
	lo, hi := color.NRGBAModel.Convert(loImg.At(6, 3)).(color.NRGBA), color.NRGBAModel.Convert(hiImg.At(6, 3)).(color.NRGBA)
	if lo.R >= hi.R || lo.A != 191 || lo.G != 0 {
		t.Fatalf("exposure mismatch: lo=%v hi=%v", lo, hi)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeEXR(data[:24]); err == nil || errorCode(err) != CodeInvalidImage {
		t.Fatalf("short exr error = %v", err)
	}

	for _, width := range []int{7, 11} {
		const height = 6
		tiled := exr.NewRGBAImage(image.Rect(0, 0, width, height))
		for y := range height {
			for x := range width {
				tiled.SetRGBA(x, y, float32(x+1), float32(y+1), .5, 1)
			}
		}
		tpath := filepath.Join(dir, "tiled.exr")
		file, err := os.Create(tpath)
		if err != nil {
			t.Fatal(err)
		}
		tw, err := exr.NewTiledRGBAOutputFile(file, width, height, 4, 4, false)
		if err == nil {
			err = tw.WriteRGBA(tiled)
		}
		if closeErr := file.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []image.Point{{0, 0}, {width - 1, 0}, {0, height - 1}, {width - 1, height - 1}} {
			got := Execute(Request{Op: OpPixel, InputPath: tpath, Name: "tiled.exr", X: p.X, Y: p.Y})
			if !got.OK || got.RGBA[0] != float64(p.X+1) || got.RGBA[1] != float64(p.Y+1) || got.RGBA[2] != 0.5 || got.RGBA[3] != 1 {
				t.Fatalf("width=%d pixel %v: %+v", width, p, got)
			}
		}
	}
}

func TestDDSFormatsSubresourcesAndHighPrecisionSampling(t *testing.T) {
	dir := t.TempDir()
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = 255
	}
	for _, format := range []dds.Format{dds.BC1Unorm, dds.BC3Unorm, dds.BC5Unorm, dds.BC7UnormSRGB} {
		var buf bytes.Buffer
		if err := dds.Encode(&buf, src, &dds.EncodeOptions{Format: format, MipLevels: dds.AllMipLevels}); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, format.String()+".dds")
		if err := os.WriteFile(p, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		insp := Execute(Request{Op: OpInspect, InputPath: p, Name: filepath.Base(p)})
		if !insp.OK || insp.Format != "dds" || insp.Width != 8 || insp.Height != 8 || insp.Mips != 4 || insp.Texture != format.String() {
			t.Fatalf("%v inspect: %+v", format, insp)
		}
		shortPath := filepath.Join(dir, "short.dds")
		if err := os.WriteFile(shortPath, buf.Bytes()[:127], 0600); err != nil {
			t.Fatal(err)
		}
		if bad := Execute(Request{Op: OpInspect, InputPath: shortPath, Name: "short.dds"}); bad.OK || bad.ErrorCode != CodeInvalidImage {
			t.Fatalf("short dds: %+v", bad)
		}
	}

	// Cube & array subresources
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
	var cubeBuf bytes.Buffer
	opts := &dds.EncodeOptions{MipLevels: dds.AllMipLevels}
	if err := dds.EncodeCube(&cubeBuf, faces, opts); err != nil {
		t.Fatal(err)
	}
	cubePath := filepath.Join(dir, "cube.dds")
	if err := os.WriteFile(cubePath, cubeBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cubeOut := filepath.Join(dir, "cube-negz-m1.png")
	if resp := Execute(Request{Op: OpPreview, InputPath: cubePath, Name: "cube.dds", OutputPath: cubeOut, Variant: "preview", Face: "-Z", Mip: 1}); !resp.OK {
		t.Fatalf("cube preview: %+v", resp)
	}
	cubeIm := decodePNGFile(t, cubeOut)
	if cubeIm.Bounds().Dx() != 4 || color.NRGBAModel.Convert(cubeIm.At(0, 0)).(color.NRGBA).R != 150 {
		t.Fatalf("cube mismatch: %v %v", cubeIm.Bounds(), cubeIm.At(0, 0))
	}

	var arrBuf bytes.Buffer
	if err := dds.EncodeArray(&arrBuf, faces[:], opts); err != nil {
		t.Fatal(err)
	}
	arrPath := filepath.Join(dir, "array.dds")
	if err := os.WriteFile(arrPath, arrBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	arrOut := filepath.Join(dir, "arr-l2-m3.png")
	if resp := Execute(Request{Op: OpPreview, InputPath: arrPath, Name: "array.dds", OutputPath: arrOut, Variant: "preview", Layer: 2, Mip: 3}); !resp.OK {
		t.Fatalf("array preview: %+v", resp)
	}
	arrIm := decodePNGFile(t, arrOut)
	if arrIm.Bounds().Dx() != 1 || color.NRGBAModel.Convert(arrIm.At(0, 0)).(color.NRGBA).R != 60 {
		t.Fatalf("array mismatch: %v %v", arrIm.Bounds(), arrIm.At(0, 0))
	}
	if bad := Execute(Request{Op: OpPreview, InputPath: arrPath, Name: "array.dds", OutputPath: arrOut, Variant: "preview", Layer: 6}); bad.OK {
		t.Fatal("out-of-bounds layer accepted")
	}

	// High precision unorm sampling
	for format, scale := range map[dds.Format]float64{dds.R16Unorm: 65535, dds.R10G10B10A2Unorm: 1023} {
		var buf bytes.Buffer
		if err := dds.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 1, 1)), &dds.EncodeOptions{Format: format, MipLevels: 1}); err != nil {
			t.Fatal(err)
		}
		source := buf.Bytes()
		size := 2
		if scale == 1023 {
			size = 4
		}
		binary.LittleEndian.PutUint16(source[len(source)-size:], 1)
		p := filepath.Join(dir, format.String()+"-prec.dds")
		if err := os.WriteFile(p, source, 0600); err != nil {
			t.Fatal(err)
		}
		pix := Execute(Request{Op: OpPixel, InputPath: p, Name: filepath.Base(p), X: 0, Y: 0})
		if !pix.OK || pix.SampleFormat != "unorm16" || math.Abs(pix.RGBA[0]-1/scale) > 0.5/65535 {
			t.Fatalf("%v high-precision pixel: %+v", format, pix)
		}
	}
}

func TestRGBEAndTGAAndChannelIsolationAndModelInput(t *testing.T) {
	dir := t.TempDir()
	// RGBE new RLE + old RLE
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 8\n"), 2, 2, 0, 8, 136, 128, 136, 64, 136, 32, 136, 130)
	rgbePath := filepath.Join(dir, "light.hdr")
	if err := os.WriteFile(rgbePath, rgbe, 0600); err != nil {
		t.Fatal(err)
	}
	pix := Execute(Request{Op: OpPixel, InputPath: rgbePath, Name: "light.hdr", X: 7, Y: 0})
	if !pix.OK || pix.SampleFormat != "float" || pix.RGBA[0] != 2 || pix.RGBA[1] != 1 || pix.RGBA[2] != 0.5 || pix.RGBA[3] != 1 {
		t.Fatalf("rgbe pixel: %+v", pix)
	}
	modelOut := filepath.Join(dir, "model.png")
	if resp := Execute(Request{Op: OpModelInput, InputPath: rgbePath, Name: "light.hdr", OutputPath: modelOut}); !resp.OK {
		t.Fatalf("model_input failed: %+v", resp)
	}
	if im := decodePNGFile(t, modelOut); im.Bounds() != image.Rect(0, 0, 8, 1) {
		t.Fatalf("model_input bounds: %v", im.Bounds())
	}
	old := append([]byte("#?RGBE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 -X 2\n"), 128, 64, 32, 130, 1, 1, 1, 1)
	if im, err := decodeRGBE(old); err != nil || im.Float32(0, 0)[0] != 2 {
		t.Fatalf("old RLE: %v", err)
	}

	// TGA RLE + alpha + channel isolation + oversized dimension error classification
	b := make([]byte, 18)
	b[2], b[12], b[14], b[16], b[17] = 10, 2, 2, 32, 8
	b = append(b, 129, 98, 44, 23, 0, 129, 5, 6, 7, 8)
	tgaPath := filepath.Join(dir, "packed.tga")
	if err := os.WriteFile(tgaPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	insp := Execute(Request{Op: OpInspect, InputPath: tgaPath, Name: "packed.tga"})
	if !insp.OK || insp.Format != "tga" || insp.HDR || insp.Width != 2 || insp.Height != 2 {
		t.Fatalf("tga inspect: %+v", insp)
	}
	for ch, want := range map[string]color.NRGBA{
		"rgb": {23, 44, 98, 255},
		"g":   {44, 44, 44, 255},
		"a":   {0, 0, 0, 255},
	} {
		outPath := filepath.Join(dir, "tga-"+ch+".png")
		if resp := Execute(Request{Op: OpPreview, InputPath: tgaPath, Name: "packed.tga", OutputPath: outPath, Variant: "preview", Channel: ch}); !resp.OK {
			t.Fatalf("tga channel %s: %+v", ch, resp)
		}
		im := decodePNGFile(t, outPath)
		if got := color.NRGBAModel.Convert(im.At(0, 1)).(color.NRGBA); got != want {
			t.Fatalf("tga channel %s: got %v want %v", ch, got, want)
		}
	}

	oversized := append([]byte(nil), b...)
	oversized[12], oversized[13] = 255, 255
	bigPath := filepath.Join(dir, "big.tga")
	if err := os.WriteFile(bigPath, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	if resp := Execute(Request{Op: OpInspect, InputPath: bigPath, Name: "big.tga"}); resp.OK || resp.ErrorCode != CodeImageTooLarge {
		t.Fatalf("oversized tga: %+v", resp)
	}
}

func decodePNGFile(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	im, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return im
}
