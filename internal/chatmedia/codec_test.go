package chatmedia

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"testing"
)

func TestTransparentPNG16Channels(t *testing.T) {
	job := testDecodeJob(t)
	src := image.NewNRGBA64(image.Rect(0, 0, 2, 1))
	src.SetNRGBA64(0, 0, color.NRGBA64{R: 0x1234, G: 0x5678, B: 0xabcd})
	src.SetNRGBA64(1, 0, color.NRGBA64{R: 0x1234, G: 0x5678, B: 0xabcd, A: 1})
	data, err := PNG(src)
	if err != nil {
		t.Fatal(err)
	}
	im, _, err := job.decode(data, "packed.png")
	if err != nil {
		t.Fatal(err)
	}
	for x := range 2 {
		got, err := pixel(im, x, 0)
		if err != nil || got[0] != 0x1234/65535.0 {
			t.Fatalf("pixel %v: %v", got, err)
		}
		for channel, want := range map[string]color.NRGBA{
			"rgb": {0x12, 0x56, 0xab, 255}, "g": {0x56, 0x56, 0x56, 255}, "a": {0, 0, 0, 255},
		} {
			if got := isolate(im, channel).At(x, 0); got != want {
				t.Errorf("pixel %d %s: got %v, want %v", x, channel, got, want)
			}
		}
	}
}

func TestOffsetGIFFirstFrame(t *testing.T) {
	job := testDecodeJob(t)
	for _, transparent := range []bool{true, false} {
		bg := color.RGBA{G: 255, A: 255}
		palette := color.Palette{color.Black, bg, color.White}
		if transparent {
			palette = append(palette, color.Transparent)
			bg = color.RGBA{}
		}
		frame := image.NewPaletted(image.Rect(2, 1, 4, 2), palette)
		frame.SetColorIndex(2, 1, 2)
		other := image.NewPaletted(image.Rect(0, 0, 5, 3), palette)
		var buf bytes.Buffer
		err := gif.EncodeAll(&buf, &gif.GIF{
			Image: []*image.Paletted{frame, other}, Delay: []int{10, 10},
			Config: image.Config{Width: 5, Height: 3, ColorModel: palette}, BackgroundIndex: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		im, _, err := job.decode(buf.Bytes(), "offset.gif")
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds() != other.Bounds() || color.RGBAModel.Convert(im.At(0, 0)) != bg ||
			color.RGBAModel.Convert(im.At(2, 1)) != (color.RGBA{255, 255, 255, 255}) {
			t.Fatalf("first frame %v: background %v, content %v", im.Bounds(), im.At(0, 0), im.At(2, 1))
		}
	}
}
