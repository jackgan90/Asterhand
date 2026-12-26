package textcodec

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

func TestTrimUTF8BOM(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want []byte
	}{
		{"nil", nil, nil},
		{"empty", []byte{}, []byte{}},
		{"short", []byte{0xef, 0xbb}, []byte{0xef, 0xbb}},
		{"bom only", []byte{0xef, 0xbb, 0xbf}, []byte{}},
		{"single bom", []byte{0xef, 0xbb, 0xbf, 'a', 'b'}, []byte("ab")},
		{"double bom strips once", []byte{0xef, 0xbb, 0xbf, 0xef, 0xbb, 0xbf, 'x'}, []byte{0xef, 0xbb, 0xbf, 'x'}},
		{"no bom", []byte("hello"), []byte("hello")},
		{"utf16le bom untouched", []byte{0xff, 0xfe, 'a', 0}, []byte{0xff, 0xfe, 'a', 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TrimUTF8BOM(tc.in)
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("TrimUTF8BOM(%x) = %x, want %x", tc.in, got, tc.want)
			}
		})
	}
}

func TestClampUTF8BytesAndString(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		maxBytes int
		want     string
	}{
		{"empty", "", 10, ""},
		{"negative max", "abc", -5, ""},
		{"zero max", "abc", 0, ""},
		{"ascii fit", "hello", 5, "hello"},
		{"ascii over", "hello", 10, "hello"},
		{"ascii cut", "hello", 3, "hel"},
		// 2-byte UTF-8: 'é' = c3 a9
		{"2byte cut mid", "aé", 2, "a"},
		{"2byte exact", "aé", 3, "aé"},
		// 3-byte UTF-8: '中' = e4 b8 ad
		{"3byte cut 1", "中文", 1, ""},
		{"3byte cut 2", "中文", 2, ""},
		{"3byte exact 3", "中文", 3, "中"},
		{"3byte cut 4", "中文", 4, "中"},
		{"3byte cut 5", "中文", 5, "中"},
		{"3byte exact 6", "中文", 6, "中文"},
		// 4-byte UTF-8: '😀' = f0 9f 98 80
		{"4byte cut 1", "x😀y", 1, "x"},
		{"4byte cut 2", "x😀y", 2, "x"},
		{"4byte cut 3", "x😀y", 3, "x"},
		{"4byte cut 4", "x😀y", 4, "x"},
		{"4byte exact 5", "x😀y", 5, "x😀"},
		{"4byte exact 6", "x😀y", 6, "x😀y"},
		// Pure continuation bytes (invalid UTF-8 edge case)
		{"all continuation", "\x80\x80\x80", 2, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotStr := ClampUTF8String(tc.in, tc.maxBytes)
			if gotStr != tc.want {
				t.Fatalf("ClampUTF8String(%q, %d) = %q, want %q", tc.in, tc.maxBytes, gotStr, tc.want)
			}
			gotBytes := ClampUTF8Bytes([]byte(tc.in), tc.maxBytes)
			if string(gotBytes) != tc.want {
				t.Fatalf("ClampUTF8Bytes(%q, %d) = %q, want %q", tc.in, tc.maxBytes, string(gotBytes), tc.want)
			}
			if utf8.ValidString(tc.in) && !utf8.ValidString(gotStr) {
				t.Fatalf("ClampUTF8String produced invalid UTF-8: %x", gotStr)
			}
		})
	}
}

func TestClampUTF8StringZeroAllocs(t *testing.T) {
	input := "prefix-中文-😀-suffix"
	allocs := testing.AllocsPerRun(100, func() {
		_ = ClampUTF8String(input, 12)
	})
	if allocs != 0 {
		t.Fatalf("ClampUTF8String allocated %v times, want 0", allocs)
	}
}
