package workers

import (
	"io"
	"strings"
	"testing"
)

func TestTailBufferPreservesRecentStderrAcrossWrites(t *testing.T) {
	buf := newTailBuffer(8)
	for _, chunk := range []string{"discarded: err", "or", "\r\n"} {
		if n, err := io.WriteString(buf, chunk); err != nil || n != len(chunk) {
			t.Fatalf("write returned (%d, %v), want (%d, nil)", n, err, len(chunk))
		}
	}
	if got := buf.String(); got != "error" {
		t.Fatalf("diagnostic = %q, want error", got)
	}
	if _, err := io.WriteString(buf, "0123456789"); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "23456789" {
		t.Fatalf("tail after oversized write = %q", got)
	}
}

func TestTailBufferDefaultLimitCountsBytes(t *testing.T) {
	buf := newTailBuffer(0)
	want := strings.Repeat("é", 2048)
	if _, err := io.WriteString(buf, "earlier output"+want); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != want {
		t.Fatalf("default tail = %d bytes, want the final %d bytes", len(got), len(want))
	}
}
