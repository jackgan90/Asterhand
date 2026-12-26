package workers

import (
	"strings"
	"unicode/utf8"
)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func utf8CursorBoundaries(prefix, fullText string) []int {
	ends := make([]int, 0, len(prefix))
	for pos := 0; pos < len(prefix); {
		_, size := utf8.DecodeRuneInString(prefix[pos:])
		if size <= 0 {
			break
		}
		pos += size
		if pos == len(fullText) || (pos < len(fullText) && utf8.RuneStart(fullText[pos])) {
			ends = append(ends, pos)
		}
	}
	return ends
}

func clampUTF8Bytes(b []byte, max int) int {
	if len(b) <= max {
		return len(b)
	}
	n := max
	for n > 0 && (b[n]&0xc0) == 0x80 {
		n--
	}
	return n
}

// clampUTF8String returns the largest byte prefix length <= max that does not
// split a multi-byte UTF-8 rune, operating directly on s with zero allocation.
func clampUTF8String(s string, max int) int {
	if len(s) <= max {
		return len(s)
	}
	n := max
	for n > 0 && (s[n]&0xc0) == 0x80 {
		n--
	}
	return n
}
