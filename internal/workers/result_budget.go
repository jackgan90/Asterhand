package workers

import (
	"encoding/json"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
)

// Keep serialized workers_result data comfortably inside both
// automation.MaxResponse (64 KiB) and the MCP text projection cap (48 KiB)
// after outer response / next_step wrappers.
const resultPageMaxPayloadJSONBytes = 46 << 10

type ResultPage struct {
	TurnID          string `json:"turn_id"`
	WorkerID        string `json:"worker_id"`
	Part            string `json:"part,omitempty" description:"\"prompt\" when this page reads the caller's original prompt instead of the worker answer"`
	State           string `json:"state"`
	AnswerAvailable bool   `json:"answer_available"`
	AnswerSource    string `json:"answer_source"`
	Partial         bool   `json:"partial,omitempty" description:"True when text in this page is retained partial output from an incomplete or non-success turn rather than a completed final answer"`
	PartialOutput   string `json:"partial_output,omitempty"`
	Text            string `json:"text,omitempty"`
	Offset          int    `json:"offset"`
	TotalBytes      int    `json:"total_bytes"`
	Complete        bool   `json:"complete"`
	Expired         bool   `json:"expired"`
	ResultTruncated bool   `json:"result_truncated,omitempty" description:"True when the stored final or partial text was truncated at the 2 MiB storage cap before persistence"`
	NextCursor      string `json:"next_cursor,omitempty"`
}

func resultPageJSONSize(p ResultPage) int {
	b, err := json.Marshal(p)
	if err != nil {
		return 0
	}
	return len(b)
}

func applyResultPageSlice(base ResultPage, rem string, take, offset, totalLen int) ResultPage {
	out := base
	out.Text = rem[:take]
	if offset+take >= totalLen {
		out.Complete = true
		out.NextCursor = ""
	} else {
		out.Complete = false
		out.NextCursor = strconv.Itoa(offset + take)
	}
	return out
}

// fitResultPageBudget bounds the serialized JSON size of page to maxBytes while
// keeping page.Text aligned to UTF-8 rune boundaries and advancing the cursor
// by the exact delivered byte count.
func fitResultPageBudget(page *ResultPage, rem string, take, offset, totalLen, maxBytes int) {
	cand := applyResultPageSlice(*page, rem, take, offset, totalLen)
	if resultPageJSONSize(cand) <= maxBytes {
		*page = cand
		return
	}

	ends := utf8CursorBoundaries(rem[:take], rem)
	if len(ends) > 0 && ends[len(ends)-1] == take {
		ends = ends[:len(ends)-1]
	}
	if len(ends) > 0 {
		firstTooLarge := sort.Search(len(ends), func(i int) bool {
			probe := applyResultPageSlice(*page, rem, ends[i], offset, totalLen)
			return resultPageJSONSize(probe) > maxBytes
		})
		if firstTooLarge > 0 {
			*page = applyResultPageSlice(*page, rem, ends[firstTooLarge-1], offset, totalLen)
			return
		}
	}

	// Always deliver at least one UTF-8 rune when rem is non-empty so callers
	// make strict forward progress even under degenerate base metadata.
	_, firstLen := utf8.DecodeRuneInString(rem)
	if firstLen <= 0 || firstLen > len(rem) {
		firstLen = len(rem)
	}
	*page = applyResultPageSlice(*page, rem, firstLen, offset, totalLen)
}

func fillResultPageFromRange(page *ResultPage, chunk string, offset, maxBytes, total int) error {
	page.TotalBytes = total
	if offset >= total || len(chunk) == 0 {
		page.Complete = true
		return nil
	}
	if !utf8.RuneStart(chunk[0]) {
		return automation.Fail("invalid_cursor", "Cursor offset does not align with a UTF-8 character boundary")
	}
	take := clampUTF8String(chunk, maxBytes)
	if take == 0 && len(chunk) > 0 {
		_, take = utf8.DecodeRuneInString(chunk)
	}
	fitResultPageBudget(page, chunk, take, offset, total, resultPageMaxPayloadJSONBytes)
	return nil
}
