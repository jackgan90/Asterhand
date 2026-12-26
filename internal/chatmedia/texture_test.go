package chatmedia

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	dds "github.com/kaiser-chris/dds-go"
)

func TestDDSAndPackedChannels(t *testing.T) {
	st := Open(t.TempDir())
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = 255
	}
	for _, format := range []dds.Format{dds.BC1Unorm, dds.BC3Unorm, dds.BC5Unorm, dds.BC7UnormSRGB} {
		var buf bytes.Buffer
		if err := dds.Encode(&buf, src, &dds.EncodeOptions{Format: format, MipLevels: dds.AllMipLevels}); err != nil {
			t.Fatal(err)
		}
		r := uploadFixture(t, st, format.String()+".dds", buf.Bytes())
		if r.Image.Format != "dds" || r.Image.Width != 8 || r.Image.Height != 8 || r.Image.Mips != 4 || r.Image.Texture != format.String() {
			t.Fatalf("%v metadata: %+v", format, r.Image)
		}
		prev, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "preview"}, nil)
		if err != nil {
			t.Fatalf("%v preview: %v", format, err)
		}
		if im := decodeReadPNG(t, prev); im.Bounds() != src.Bounds() {
			t.Fatalf("%v bounds: %v", format, im.Bounds())
		}
		if _, err := st.Upload(t.Context(), "", wire.ImageTransfer{
			Name: "short.dds", Final: true, Data: base64.StdEncoding.EncodeToString(buf.Bytes()[:127]),
		}); err == nil {
			t.Fatal("short header accepted")
		}
	}
	src.SetNRGBA(0, 0, color.NRGBA{23, 44, 98, 0})
	for c, want := range map[string]color.NRGBA{"rgb": {23, 44, 98, 255}, "g": {44, 44, 44, 255}, "a": {0, 0, 0, 255}} {
		if got := isolate(src, c).At(0, 0); got != want {
			t.Fatal(c, got)
		}
	}
	for _, r := range []wire.ImageTransfer{{ID: "image", Variant: "original", Channel: "g"}, {ID: "image", Variant: "preview", Channel: "invalid"}} {
		if r.Valid(false) {
			t.Fatal(r)
		}
	}
}

func TestHighPrecisionDDSSampling(t *testing.T) {
	st := Open(t.TempDir())
	for format, scale := range map[dds.Format]float64{dds.R16Unorm: 65535, dds.R10G10B10A2Unorm: 1023} {
		var buf bytes.Buffer
		err := dds.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 1, 1)), &dds.EncodeOptions{Format: format, MipLevels: 1})
		if err != nil {
			t.Fatal(err)
		}
		source := buf.Bytes()
		size := 2
		if scale == 1023 {
			size = 4
		}
		binary.LittleEndian.PutUint16(source[len(source)-size:], 1)
		r := uploadFixture(t, st, format.String()+".dds", source)
		got, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: r.ID, Variant: "pixel", X: 0, Y: 0}, nil)
		if err != nil || got.SampleFormat != "unorm16" || math.Abs(got.RGBA[0]-1/scale) > 0.5/65535 {
			t.Errorf("%v: %+v, %v", format, got, err)
		}
	}
}
