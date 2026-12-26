package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/mediadecoder"
)

func TestRunInspectAndRejectsMalformedJSON(t *testing.T) {
	dir := t.TempDir()
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	inPath := filepath.Join(dir, "one.hdr")
	if err := os.WriteFile(inPath, rgbe, 0600); err != nil {
		t.Fatal(err)
	}
	reqBytes, err := json.Marshal(mediadecoder.Request{
		Op:        mediadecoder.OpInspect,
		InputPath: inPath,
		Name:      "one.hdr",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run(bytes.NewReader(reqBytes), &out); code != 0 {
		t.Fatalf("run returned %d, out=%s", code, out.String())
	}
	var resp mediadecoder.Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || resp.Format != "hdr" || !resp.HDR || resp.Width != 1 || resp.Height != 1 {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// Unknown JSON fields rejected.
	out.Reset()
	if code := run(strings.NewReader(`{"op":"inspect","input_path":"x","extra":true}`), &out); code == 0 {
		t.Fatalf("unknown field accepted: %s", out.String())
	}
	// Trailing JSON garbage rejected.
	out.Reset()
	if code := run(strings.NewReader(string(reqBytes)+` {"op":"inspect"}`), &out); code == 0 {
		t.Fatalf("trailing json accepted: %s", out.String())
	}
}
