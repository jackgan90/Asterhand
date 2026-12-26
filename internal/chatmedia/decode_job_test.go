package chatmedia

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	exr "github.com/mrjoshuak/go-openexr/exr"
)

func testDecodeJob(t *testing.T) *decodeJob {
	t.Helper()
	job, err := Open(t.TempDir()).acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(job.release)
	return job
}

func syntheticLargeEXRHeader(w, h int32) []byte {
	var buf []byte
	buf = append(buf, 0x76, 0x2f, 0x31, 0x01)
	buf = binary.LittleEndian.AppendUint32(buf, 2) // version 2, flat single-part
	buf = append(buf, "dataWindow\x00box2i\x00"...)
	buf = binary.LittleEndian.AppendUint32(buf, 16)
	buf = binary.LittleEndian.AppendUint32(buf, 0)
	buf = binary.LittleEndian.AppendUint32(buf, 0)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(w-1))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(h-1))
	buf = append(buf, 0)
	return buf
}

func makeLongHeaderRGBE() []byte {
	var buf bytes.Buffer
	buf.WriteString("#?RADIANCE\n")
	// 20 comment lines of 3500 bytes (> 64 KiB total, < 128 lines, < 4096 B/line).
	comment := "# " + strings.Repeat("r", 3497) + "\n"
	for range 20 {
		buf.WriteString(comment)
	}
	buf.WriteString("FORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n")
	buf.Write([]byte{128, 64, 32, 130})
	return buf.Bytes()
}

func makeLongHeaderEXR(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "long-meta.exr")
	h := exr.NewScanlineHeader(2, 2)
	// Attribute name "comment" sorts alphabetically before "dataWindow", pushing
	// dataWindow beyond the 64 KiB parent header scan limit.
	h.Set(&exr.Attribute{
		Name:  "comment",
		Type:  exr.AttrTypeString,
		Value: strings.Repeat("m", 70_000),
	})
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	sw, err := exr.NewScanlineWriter(f, h)
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	pix := make([]float32, 2*2*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i], pix[i+1], pix[i+2], pix[i+3] = 2.0, 1.0, 0.5, 1.0
	}
	fb := exr.NewFrameBuffer()
	for idx, ch := range []string{"R", "G", "B", "A"} {
		sl := exr.NewSliceFromFloat32(pix[idx:], 2, 2)
		sl.XStride, sl.YStride = 16, 2*16
		fb.Set(ch, sl)
	}
	sw.SetFrameBuffer(fb)
	if err := sw.WritePixels(0, 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := sw.Close(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLargeFloatAdmissionAndLongHeaders(t *testing.T) {
	st := Open(t.TempDir())
	longRGBE := makeLongHeaderRGBE()
	longEXR := makeLongHeaderEXR(t)

	// With an uncanceled context and free largeFloat, verify large DDS, large
	// EXR, large RGBE, and >64 KiB long-header EXR/RGBE each actually acquire
	// job.large and consume st.largeFloat.
	for name, header := range map[string][]byte{
		"large.dds":     syntheticDDSHeader(4096, 2048, 1, 2, 0),
		"large.exr":     syntheticLargeEXRHeader(4096, 2048),
		"large.hdr":     []byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 2048 +X 4096\n"),
		"long-meta.exr": longEXR[:headerScanLimit],
		"long-meta.hdr": longRGBE[:headerScanLimit],
	} {
		job, err := st.acquire(t.Context())
		if err != nil {
			t.Fatalf("%s: acquire: %v", name, err)
		}
		if err := job.reserveFloatForHeader(header, 0); err != nil {
			job.release()
			t.Fatalf("%s: reserveFloatForHeader: %v", name, err)
		}
		if !job.large || len(st.largeFloat) != 1 {
			job.release()
			t.Fatalf("%s: expected job.large=true and len(largeFloat)=1, got large=%v len=%d", name, job.large, len(st.largeFloat))
		}
		job.release()
		if len(st.largeFloat) != 0 || len(st.jobs) != 0 {
			t.Fatalf("%s: release did not return slots (large=%d jobs=%d)", name, len(st.largeFloat), len(st.jobs))
		}
	}

	// Real >64 KiB header EXR and RGBE both decode cleanly through the
	// subprocess AND acquire job.large == true during inspectExternal.
	for name, raw := range map[string][]byte{
		"long-meta.exr": longEXR,
		"long-meta.hdr": longRGBE,
	} {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, raw, 0600); err != nil {
			t.Fatal(err)
		}
		header, digest, size, err := readFileDigestAndHeader(p)
		if err != nil {
			t.Fatalf("%s: readFileDigestAndHeader: %v", name, err)
		}
		job, err := st.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		file, err := st.inspectExternal(job, "id_"+name, name, p, header, digest, size)
		gotLarge := job.large
		job.release()
		if err != nil {
			t.Fatalf("%s: inspectExternal failed: %v", name, err)
		}
		if !gotLarge || !file.Image.HDR || file.Image.Width <= 0 || file.Image.Height <= 0 {
			t.Fatalf("%s: expected large=true and valid HDR metadata, got large=%v image=%+v", name, gotLarge, file.Image)
		}
	}
}

func TestLargeFloatDecodeLimitAndCancellation(t *testing.T) {
	st := Open(t.TempDir())
	longRGBE := makeLongHeaderRGBE()
	longEXR := makeLongHeaderEXR(t)

	// Ordinary small HDR fits inside 64 KiB and runs while largeFloat is held.
	first, err := st.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = first.reserveFloat(4096, 2048); err != nil || !first.large {
		t.Fatal("128 MiB RGBA32F image did not reserve the large buffer slot", err)
	}
	smallJob, err := st.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	small := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	smallPath := filepath.Join(t.TempDir(), "small.hdr")
	if err := os.WriteFile(smallPath, small, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.inspectExternal(smallJob, "small_id", "small.hdr", smallPath, small, "digest", len(small)); err != nil || smallJob.large {
		t.Fatal("small HDR should not wait for the large buffer slot", err)
	}
	smallJob.release()

	// With largeFloat pre-occupied and a live cancelable context, verify
	// reserveFloatForHeader blocks until canceled and releases st.jobs cleanly.
	for name, header := range map[string][]byte{
		"rgbe.hdr":      []byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 2048 +X 4096\n"),
		"big.exr":       syntheticLargeEXRHeader(4096, 2048),
		"big.dds":       syntheticDDSHeader(4096, 2048, 1, 2, 0),
		"long-meta.exr": longEXR[:headerScanLimit],
		"long-meta.hdr": longRGBE[:headerScanLimit],
	} {
		ctx, cancel := context.WithCancel(t.Context())
		waiter, err := st.acquire(ctx)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		entered := make(chan struct{}, 1)
		st.onBeforeLargeFloatWait = func() { entered <- struct{}{} }
		errCh := make(chan error, 1)
		go func() {
			err := waiter.reserveFloatForHeader(header, 0)
			waiter.release()
			errCh <- err
		}()
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatalf("%s: waiter never reached largeFloat wait", name)
		}
		select {
		case got := <-errCh:
			cancel()
			t.Fatalf("%s: waiter returned prematurely instead of blocking on occupied largeFloat: %v", name, got)
		case <-time.After(40 * time.Millisecond):
		}
		cancel()
		select {
		case got := <-errCh:
			if !errors.Is(got, context.Canceled) || waiter.large {
				t.Fatalf("%s: canceled waiter returned err=%v large=%v, want context.Canceled/false", name, got, waiter.large)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: waiter did not unblock on cancel", name)
		}
		st.onBeforeLargeFloatWait = nil
		if len(st.largeFloat) != 1 || len(st.jobs) != 1 {
			t.Fatalf("%s: canceled waiter left unexpected slots: large=%d jobs=%d", name, len(st.largeFloat), len(st.jobs))
		}
	}
	first.release()
	if len(st.largeFloat) != 0 || len(st.jobs) != 0 {
		t.Fatal("decode did not return all slots")
	}
}
