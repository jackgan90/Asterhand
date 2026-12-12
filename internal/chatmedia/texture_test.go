package chatmedia

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	dds "github.com/kaiser-chris/dds-go"
)

func TestDDSAndPackedChannels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = 255
	}
	for _, format := range []dds.Format{dds.BC1Unorm, dds.BC3Unorm, dds.BC5Unorm, dds.BC7UnormSRGB} {
		var buf bytes.Buffer
		if err := dds.Encode(&buf, src, &dds.EncodeOptions{Format: format, MipLevels: dds.AllMipLevels}); err != nil {
			t.Fatal(err)
		}
		got, kind, err := rawTexture(buf.Bytes(), wire.ImageTransfer{})
		if err != nil || kind != "dds" || got.Bounds() != src.Bounds() {
			t.Fatalf("%v decode: %v", format, err)
		}
		info := wire.Image{Format: kind}
		describeTexture(&info, buf.Bytes())
		if info.Mips != 4 || info.Texture != format.String() {
			t.Fatal(info)
		}
		if _, _, err = rawTexture(buf.Bytes()[:127], wire.ImageTransfer{}); err == nil {
			t.Fatal("short header")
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
