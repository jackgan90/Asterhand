package workers

import (
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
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
	return len(textcodec.ClampUTF8Bytes(b, max))
}

// clampUTF8String returns the largest byte prefix length <= max that does not
// split a multi-byte UTF-8 rune, operating directly on s with zero allocation.
func clampUTF8String(s string, max int) int {
	return len(textcodec.ClampUTF8String(s, max))
}
