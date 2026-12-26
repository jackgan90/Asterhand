package textcodec

import (
	"bytes"
	"unicode/utf8"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// TrimUTF8BOM strips a single leading UTF-8 BOM (EF BB BF) if present,
// returning a sub-slice of b without allocating.
func TrimUTF8BOM(b []byte) []byte {
	return bytes.TrimPrefix(b, utf8BOM)
}

// ClampUTF8Bytes returns the longest prefix of b of at most maxBytes bytes
// that does not split a UTF-8 continuation sequence, without allocating.
// Non-positive maxBytes returns b[:0].
func ClampUTF8Bytes(b []byte, maxBytes int) []byte {
	if maxBytes <= 0 {
		return b[:0]
	}
	if len(b) <= maxBytes {
		return b
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(b[n]) {
		n--
	}
	return b[:n]
}

// ClampUTF8String returns the longest prefix of s of at most maxBytes bytes
// that does not split a UTF-8 continuation sequence, without allocating.
// Non-positive maxBytes returns "".
func ClampUTF8String(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
