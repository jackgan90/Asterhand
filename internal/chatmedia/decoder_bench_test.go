package chatmedia

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/mediadecoder"
	dds "github.com/kaiser-chris/dds-go"
	exr "github.com/mrjoshuak/go-openexr/exr"
)

type benchFixtures struct {
	dir     string
	ddsPath string
	ddsData []byte
	exrPath string
	exrData []byte
}

func makeBenchFixtures(tb testing.TB, side int) benchFixtures {
	tb.Helper()
	dir := tb.TempDir()

	src := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}
	var ddsBuf bytes.Buffer
	if err := dds.Encode(&ddsBuf, src, &dds.EncodeOptions{Format: dds.BC7UnormSRGB, MipLevels: dds.AllMipLevels}); err != nil {
		tb.Fatal(err)
	}
	ddsPath := filepath.Join(dir, "material.dds")
	if err := os.WriteFile(ddsPath, ddsBuf.Bytes(), 0600); err != nil {
		tb.Fatal(err)
	}

	exrPath := filepath.Join(dir, "env.exr")
	out, err := exr.NewRGBAOutputFile(exrPath, side, side)
	if err != nil {
		tb.Fatal(err)
	}
	exrImg := exr.NewRGBAImage(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			exrImg.SetRGBA(x, y, float32(x)/float32(side)*4, float32(y)/float32(side)*2, 0.5, 1)
		}
	}
	if err := out.WriteRGBA(exrImg); err != nil {
		tb.Fatal(err)
	}
	exrData, err := os.ReadFile(exrPath)
	if err != nil {
		tb.Fatal(err)
	}
	return benchFixtures{
		dir:     dir,
		ddsPath: ddsPath,
		ddsData: ddsBuf.Bytes(),
		exrPath: exrPath,
		exrData: exrData,
	}
}

func uploadBenchChunks(tb testing.TB, st *Store, name string, data []byte) string {
	tb.Helper()
	const chunkSize = wire.ImageChunk
	var id string
	for offset := 0; offset < len(data); offset += chunkSize {
		end := min(offset+chunkSize, len(data))
		req := wire.ImageTransfer{
			ID:     id,
			Offset: offset,
			Final:  end == len(data),
			Data:   base64.StdEncoding.EncodeToString(data[offset:end]),
		}
		if offset == 0 {
			req.Name = name
		}
		res, err := st.Upload(tb.Context(), "", req)
		if err != nil {
			tb.Fatalf("upload %s at %d: %v", name, offset, err)
		}
		id = res.ID
	}
	return id
}

func clearPreviewCache(tb testing.TB, st *Store) {
	tb.Helper()
	dir := filepath.Join(st.root, "cache")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

func benchSubprocessVsDirect(b *testing.B, st *Store, clearCache bool, transfer wire.ImageTransfer, directReq mediadecoder.Request) {
	b.Helper()
	b.Run("Subprocess", func(b *testing.B) {
		for b.Loop() {
			if clearCache {
				b.StopTimer()
				clearPreviewCache(b, st)
				b.StartTimer()
			}
			if _, err := st.Read(b.Context(), "", "", transfer, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Direct", func(b *testing.B) {
		for b.Loop() {
			if resp := mediadecoder.Execute(directReq); !resp.OK {
				b.Fatalf("direct execute: %+v", resp)
			}
		}
	})
}

func BenchmarkMediaDecoderFirstPreviewDDS(b *testing.B) {
	fx := makeBenchFixtures(b, 512)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "material.dds", fx.ddsData)
	outPNG := filepath.Join(b.TempDir(), "dds.png")
	benchSubprocessVsDirect(b, st, true,
		wire.ImageTransfer{ID: id, Variant: "preview"},
		mediadecoder.Request{Op: mediadecoder.OpPreview, InputPath: fx.ddsPath, Name: "material.dds", OutputPath: outPNG, Variant: "preview"},
	)
}

func BenchmarkMediaDecoderFirstPreviewEXR(b *testing.B) {
	fx := makeBenchFixtures(b, 512)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "env.exr", fx.exrData)
	outPNG := filepath.Join(b.TempDir(), "exr.png")
	benchSubprocessVsDirect(b, st, true,
		wire.ImageTransfer{ID: id, Variant: "preview"},
		mediadecoder.Request{Op: mediadecoder.OpPreview, InputPath: fx.exrPath, Name: "env.exr", OutputPath: outPNG, Variant: "preview"},
	)
}

func BenchmarkMediaDecoderExposureChangeEXR(b *testing.B) {
	fx := makeBenchFixtures(b, 512)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "env.exr", fx.exrData)
	outPNG := filepath.Join(b.TempDir(), "exr-ev2.png")
	benchSubprocessVsDirect(b, st, true,
		wire.ImageTransfer{ID: id, Variant: "preview", Exposure: 2},
		mediadecoder.Request{Op: mediadecoder.OpPreview, InputPath: fx.exrPath, Name: "env.exr", OutputPath: outPNG, Variant: "preview", Exposure: 2},
	)
}

func BenchmarkMediaDecoderMipSwitchDDS(b *testing.B) {
	fx := makeBenchFixtures(b, 512)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "material.dds", fx.ddsData)
	outPNG := filepath.Join(b.TempDir(), "dds-m1.png")
	benchSubprocessVsDirect(b, st, true,
		wire.ImageTransfer{ID: id, Variant: "preview", Mip: 1},
		mediadecoder.Request{Op: mediadecoder.OpPreview, InputPath: fx.ddsPath, Name: "material.dds", OutputPath: outPNG, Variant: "preview", Mip: 1},
	)
}

func BenchmarkMediaDecoderPixelPickEXR(b *testing.B) {
	fx := makeBenchFixtures(b, 512)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "env.exr", fx.exrData)
	benchSubprocessVsDirect(b, st, false,
		wire.ImageTransfer{ID: id, Variant: "pixel", X: 128, Y: 128},
		mediadecoder.Request{Op: mediadecoder.OpPixel, InputPath: fx.exrPath, Name: "env.exr", X: 128, Y: 128},
	)
}

func BenchmarkMediaDecoderParentHeapIsolation(b *testing.B) {
	fx := makeBenchFixtures(b, 2048)
	st := Open(b.TempDir())
	id := uploadBenchChunks(b, st, "large.exr", fx.exrData)
	outPNG := filepath.Join(b.TempDir(), "large.png")

	b.Run("Subprocess_2048EXR", func(b *testing.B) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		b.ResetTimer()
		for b.Loop() {
			b.StopTimer()
			clearPreviewCache(b, st)
			b.StartTimer()
			if _, err := st.Read(b.Context(), "", "", wire.ImageTransfer{ID: id, Variant: "preview"}, nil); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		runtime.ReadMemStats(&after)
		b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/float64(b.N)/(1024*1024), "parent-MB/op")
	})

	b.Run("Direct_2048EXR", func(b *testing.B) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		b.ResetTimer()
		for b.Loop() {
			resp := mediadecoder.Execute(mediadecoder.Request{
				Op: mediadecoder.OpPreview, InputPath: fx.exrPath, Name: "large.exr", OutputPath: outPNG, Variant: "preview",
			})
			if !resp.OK {
				b.Fatalf("direct 2048 exr: %+v", resp)
			}
		}
		b.StopTimer()
		runtime.ReadMemStats(&after)
		b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/float64(b.N)/(1024*1024), "parent-MB/op")
	})
}

// TestMediaDecoderParentHeapIsolation verifies that decoding a 2048x2048 RGBA32F
// EXR (~64 MiB raw float buffer + ~16 MiB NRGBA) out-of-process keeps parent Go
// heap allocations below 4 MiB instead of spiking by >64 MiB.
func TestMediaDecoderParentHeapIsolation(t *testing.T) {
	fx := makeBenchFixtures(t, 2048)
	st := Open(t.TempDir())
	id := uploadBenchChunks(t, st, "large.exr", fx.exrData)
	clearPreviewCache(t, st)

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: id, Variant: "preview"}, nil); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	parentAllocated := after.TotalAlloc - before.TotalAlloc
	if parentAllocated > 4<<20 {
		t.Fatalf("parent allocated %d bytes during out-of-process 2048x2048 EXR preview; expected < 4 MiB", parentAllocated)
	}
}
