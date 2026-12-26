package peer

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

func TestPeerFileRangeAdaptation(t *testing.T) {
	for _, tc := range []struct {
		bytes   int
		elapsed time.Duration
		failed  bool
		want    int
	}{
		{64 << 10, time.Millisecond, false, wire.PeerFileChunk},
		{64 << 10, 8 * time.Second, false, 32 << 10},
		{wire.PeerFileChunk, 16 * time.Second, false, 512 << 10},
		{wire.PeerFileChunk, 90 * time.Second, true, 16 << 10},
		{16 << 10, 11 * time.Second, false, 16 << 10},
		{16 << 10, time.Second, false, 64 << 10},
	} {
		if got := nextFileRange(tc.bytes, tc.elapsed, tc.failed); got != tc.want {
			t.Fatalf("%+v: got %d", tc, got)
		}
	}
}
