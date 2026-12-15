package chatmedia

import (
	"context"
	"errors"
	"testing"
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

func TestLargeFloatDecodeLimitAndCancellation(t *testing.T) {
	st := Open(t.TempDir())
	first, err := st.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = first.reserveFloat(4096, 2048); err != nil || !first.large {
		t.Fatal("128 MiB RGBA32F image did not reserve the large buffer slot", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	second, err := st.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Ordinary and small floating-point images can still use the second slot.
	small := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	if _, err := second.decodeRGBE(small); err != nil || second.large {
		t.Fatal("small HDR should not wait for the large buffer slot", err)
	}
	cancel()
	// An incomplete payload is enough to verify admission happens before
	// allocating the full array or decoding any pixels.
	header := []byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 2048 +X 4096\n")
	if _, err := second.decodeRGBE(header); !errors.Is(err, context.Canceled) || second.large {
		t.Fatal("large waiter ignored cancellation", err)
	}
	second.release()
	if len(st.largeFloat) != 1 || len(st.jobs) != 1 {
		t.Fatal("cancelled waiter released someone else's slot")
	}
	first.release()
	if len(st.largeFloat) != 0 || len(st.jobs) != 0 {
		t.Fatal("decode did not return all slots")
	}
}
