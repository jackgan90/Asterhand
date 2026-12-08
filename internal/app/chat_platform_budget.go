package app

import (
	"strconv"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type platformRow struct {
	value any
	after string
}

// Page items remain whole. The cursor advances to the last item that fit.
func platformPage(out map[string]any, field, cursorField, truncatedField string, rows []platformRow, more bool, makeCursor func(string) string) (map[string]any, error) {
	items := make([]any, 0, len(rows))
	out[field] = items
	for i, row := range rows {
		candidate := append(items, row.value)
		out[field] = candidate
		if more || i+1 < len(rows) {
			out[cursorField] = makeCursor(row.after)
			out[truncatedField] = true
		} else {
			delete(out, cursorField)
			delete(out, truncatedField)
		}
		if !workspace.PlatformJSONFits(out) {
			if i == 0 {
				return nil, platformError("response_limit")
			}
			out[field] = items
			out[cursorField] = makeCursor(rows[i-1].after)
			out[truncatedField] = true
			return out, nil
		}
		items = candidate
	}
	return out, nil
}

func platformOffset(cursor string, binding any) (automation.Cursor, int64, error) {
	c, err := automation.ParseCursor(cursor, binding)
	if err != nil || c.After == "" {
		return c, 0, err
	}
	n, err := strconv.ParseInt(c.After, 10, 64)
	if err != nil || n < 0 {
		return c, 0, platformError("invalid_cursor")
	}
	return c, n, nil
}

func platformPreview(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// fitPlatformText meters the encoded response including the continuation
// cursor, which the caller computes from the retained UTF-8 byte length.
// makeResult can reject a prefix with nil when a secondary limit applies.
func fitPlatformText(text string, maxBytes int, makeResult func(string) any) (any, error) {
	text = platformPreview(text, min(maxBytes, len(text)))
	if result := makeResult(text); result != nil && workspace.PlatformJSONFits(result) {
		return result, nil
	}
	low, high := 0, len(text)
	for low < high {
		mid := low + (high-low+1)/2
		if result := makeResult(platformPreview(text, mid)); result != nil && workspace.PlatformJSONFits(result) {
			low = mid
		} else {
			high = mid - 1
		}
	}
	prefix := platformPreview(text, low)
	if len(prefix) == 0 && text != "" {
		return nil, platformError("response_limit")
	}
	result := makeResult(prefix)
	if result == nil || !workspace.PlatformJSONFits(result) {
		return nil, platformError("response_limit")
	}
	return result, nil
}
