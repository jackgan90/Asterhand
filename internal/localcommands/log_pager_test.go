package localcommands

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

func syntheticLogPage(phase string, end bool, frames ...LogChunk) LogPage {
	page := LogPage{Run: &RunRecord{Phase: phase}, End: end, Chunks: make([]LogChunk, 0, len(frames))}
	var offset int64
	for i, f := range frames {
		if f.StepOrDefault() == "" {
			f.NodeID = "step_a"
		}
		if f.Stream == "" {
			f.Stream = "stdout"
		}
		if f.Time.IsZero() {
			f.Time = time.Unix(int64(i+1), 0).UTC()
		}
		f.Start = offset
		offset += int64(len(f.Data)) + 64
		f.End = offset
		page.Chunks = append(page.Chunks, f)
	}
	page.Next = offset
	return page
}

func (c LogChunk) StepOrDefault() string { return c.NodeID }

func logErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*wire.Error); ok {
		return e.Code
	}
	return err.Error()
}

func TestPaginateDecodedLogPageSingleAndMultiNodeMergeAndCrossPageOffsets(t *testing.T) {
	store, record, f := nodeLogFixture(t)
	nodeA := record.Nodes[1].NodeID
	nodeB := record.Nodes[2].NodeID

	// Interleave multibyte UTF-8 characters split across frames on two nodes.
	writeNodeLog(t, f, 1, 0, []byte("A1:"))
	writeNodeLog(t, f, 2, 0, []byte("B1:\xf0\x9f"))
	writeNodeLog(t, f, 1, 0, []byte("\xe4\xb8"))
	writeNodeLog(t, f, 2, 0, []byte("\x98\x80-end"))
	writeNodeLog(t, f, 1, 0, []byte("\xad-ok"))
	writeNodeLog(t, f, 1, 1, []byte("errA"))

	reg := &Registry{managed: &RunManager{
		store: store,
		runs:  map[string]*managedRun{record.ID: {record: record}},
	}}

	// 1. Multi-node merged read with small UTF-8 byte budget pages cleanly across frames.
	pos := LogCursorPosition{Offset: "0"}
	gotByStream := map[string]*strings.Builder{}
	for step := range 20 {
		res, err := reg.ReadDecodedLogPage(MergedLogPageRequest{
			CommandID:      record.Command.ID,
			RunID:          record.ID,
			Encoding:       "utf-8",
			Position:       pos,
			CoalesceFrames: true,
			MaxBytes:       7,
		})
		if err != nil {
			t.Fatalf("merged step %d failed: %v", step, err)
		}
		pageBytes := 0
		for _, ch := range res.Chunks {
			if !utf8.ValidString(ch.Text) {
				t.Fatalf("invalid UTF-8 emitted: %q", ch.Text)
			}
			pageBytes += len(ch.Text)
			k := ch.Step + ":" + ch.Stream
			if gotByStream[k] == nil {
				gotByStream[k] = &strings.Builder{}
			}
			gotByStream[k].WriteString(ch.Text)
		}
		if pageBytes > 7 {
			t.Fatalf("step %d exceeded UTF-8 byte budget: %d > 7", step, pageBytes)
		}
		if res.Finished {
			if !res.AtEnd || res.Truncated || res.Next.Pending != nil {
				t.Fatalf("unexpected finished flags: %+v", res)
			}
			break
		}
		pos = res.Next
		if step == 19 {
			t.Fatal("merged paging did not terminate")
		}
	}
	if gotByStream[nodeA+":stdout"].String() != "A1:中-ok" ||
		gotByStream[nodeA+":stderr"].String() != "errA" ||
		gotByStream[nodeB+":stdout"].String() != "B1:😀-end" {
		t.Fatalf("merged output mismatch: A.out=%q A.err=%q B.out=%q",
			gotByStream[nodeA+":stdout"].String(),
			gotByStream[nodeA+":stderr"].String(),
			gotByStream[nodeB+":stdout"].String())
	}

	// 2. Single-node filtered read isolates nodeA and preserves cross-frame UTF-8.
	pos = LogCursorPosition{Offset: "0"}
	var single strings.Builder
	for step := range 10 {
		res, err := reg.ReadDecodedLogPage(MergedLogPageRequest{
			CommandID:      record.Command.ID,
			RunID:          record.ID,
			StepID:         nodeA,
			Stream:         "stdout",
			Encoding:       "utf-8",
			Position:       pos,
			CoalesceFrames: true,
			MaxBytes:       5,
		})
		if err != nil {
			t.Fatalf("single-node step %d failed: %v", step, err)
		}
		for _, ch := range res.Chunks {
			if ch.Step != nodeA || ch.Stream != "stdout" {
				t.Fatalf("filter leaked chunk: %+v", ch)
			}
			single.WriteString(ch.Text)
		}
		if res.Finished {
			break
		}
		pos = res.Next
	}
	if single.String() != "A1:中-ok" {
		t.Fatalf("single-node decoded = %q, want %q", single.String(), "A1:中-ok")
	}
}

func TestPaginateDecodedLogPageUTF8TruncationAndFragmentContinuation(t *testing.T) {
	// 4-byte emoji + 3-byte CJK repeated so byte budgets fall mid-rune.
	payload := "😀中文😀中文"
	page := syntheticLogPage("finished", true,
		LogChunk{NodeID: "s1", Stream: "stdout", Data: []byte(payload)},
		LogChunk{NodeID: "s1", Stream: "stdout", Data: []byte("!tail")},
	)

	// Budget of 5 bytes cannot hold "😀中" (7 bytes); must clamp cleanly to "😀" (4 bytes).
	pos := LogCursorPosition{Offset: "0"}
	var got strings.Builder
	pages := 0
	for {
		pages++
		res, err := PaginateDecodedLogPage(page, MergedLogPageRequest{
			Encoding:       "utf-8",
			Position:       pos,
			CoalesceFrames: true,
			MaxBytes:       5,
		})
		if err != nil {
			t.Fatalf("page %d failed: %v", pages, err)
		}
		total := 0
		for _, ch := range res.Chunks {
			if !utf8.ValidString(ch.Text) {
				t.Fatalf("split mid-rune: %q", ch.Text)
			}
			total += len(ch.Text)
			got.WriteString(ch.Text)
		}
		if total > 5 {
			t.Fatalf("page %d exceeded budget 5: %d", pages, total)
		}
		if res.Finished {
			break
		}
		if res.Next.Fragment > 0 {
			// Verify fragment offset always lands on a UTF-8 rune start.
			if res.Next.Offset != strconv.FormatInt(page.Chunks[0].Start, 10) || !utf8.RuneStart(payload[res.Next.Fragment]) {
				t.Fatalf("bad fragment cursor: %+v", res.Next)
			}
		} else {
			// Advance simulated page window to match Next.Offset when frame finished.
			nextOff, _ := strconv.ParseInt(res.Next.Offset, 10, 64)
			for len(page.Chunks) > 0 && page.Chunks[0].Start < nextOff {
				page.Chunks = page.Chunks[1:]
			}
		}
		pos = res.Next
		if pages > 20 {
			t.Fatal("too many pages")
		}
	}
	if got.String() != payload+"!tail" {
		t.Fatalf("reconstructed = %q, want %q", got.String(), payload+"!tail")
	}

	// Budget smaller than a single 4-byte rune must fail cleanly with response_limit.
	tinyPage := syntheticLogPage("finished", true, LogChunk{NodeID: "s1", Stream: "stdout", Data: []byte("😀")})
	if _, err := PaginateDecodedLogPage(tinyPage, MergedLogPageRequest{
		Encoding: "utf-8",
		Position: LogCursorPosition{Offset: "0"},
		MaxBytes: 3,
	}); logErrorCode(err) != "response_limit" {
		t.Fatalf("expected response_limit for sub-rune budget, got %v", err)
	}
}

func TestPaginateDecodedLogPageDeterministicEOFFlushOrder(t *testing.T) {
	// Multiple nodes and streams all end with incomplete UTF-8 sequences.
	page := syntheticLogPage("finished", true,
		LogChunk{NodeID: "node_z", Stream: "stdout", Data: []byte("z\xf0\x9f")},
		LogChunk{NodeID: "node_a", Stream: "stdout", Data: []byte("\xe4\xb8")},
		LogChunk{NodeID: "node_a", Stream: "stderr", Data: []byte("\xf0\x9f\x98")},
		LogChunk{NodeID: "node_m", Stream: "stderr", Data: []byte("\xe4")},
	)

	wantOrder := []string{"node_a:stderr", "node_a:stdout", "node_m:stderr", "node_z:stdout"}

	// Run repeatedly to guard against Go map iteration randomization.
	for run := range 25 {
		res, err := PaginateDecodedLogPage(page, MergedLogPageRequest{
			Encoding:       "utf-8",
			Position:       LogCursorPosition{Offset: "0"},
			CoalesceFrames: true,
		})
		if err != nil {
			t.Fatalf("run %d failed: %v", run, err)
		}
		if !res.Finished || !res.AtEnd || res.Truncated || res.Next.Pending != nil {
			t.Fatalf("run %d unexpected terminal state: %+v", run, res)
		}
		var finals []string
		for _, ch := range res.Chunks {
			if ch.Final {
				finals = append(finals, ch.Step+":"+ch.Stream)
				if ch.Text != "\ufffd" {
					t.Fatalf("run %d final chunk %s text = %q, want %q", run, ch.Step+":"+ch.Stream, ch.Text, "\ufffd")
				}
			}
		}
		if strings.Join(finals, ",") != strings.Join(wantOrder, ",") {
			t.Fatalf("run %d EOF flush order = %v, want %v", run, finals, wantOrder)
		}
	}

	// Verify tiny-budget EOF flush still makes deterministic progress across pages.
	pos := LogCursorPosition{Offset: "0"}
	cur := page
	var gotFinals []string
	for step := range 10 {
		res, err := PaginateDecodedLogPage(cur, MergedLogPageRequest{
			Encoding:       "utf-8",
			Position:       pos,
			CoalesceFrames: true,
			MaxBytes:       6, // fits two 3-byte replacement chars at a time
		})
		if err != nil {
			t.Fatalf("tiny EOF step %d failed: %v", step, err)
		}
		for _, ch := range res.Chunks {
			if ch.Final {
				gotFinals = append(gotFinals, ch.Step+":"+ch.Stream)
			}
		}
		if res.Finished {
			break
		}
		nextOff, _ := strconv.ParseInt(res.Next.Offset, 10, 64)
		for len(cur.Chunks) > 0 && cur.Chunks[0].Start < nextOff {
			cur.Chunks = cur.Chunks[1:]
		}
		pos = res.Next
	}
	if strings.Join(gotFinals, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("paged EOF flush order = %v, want %v", gotFinals, wantOrder)
	}
}

func TestPaginateDecodedLogPageBudgetHookAndBoundedBackward(t *testing.T) {
	// Verify LogBudgetHook (caller-measured envelope + cursor) splits and defers EOF flush cleanly.
	page := syntheticLogPage("finished", true,
		LogChunk{NodeID: "step", Stream: "stderr", Data: []byte("\xf0\x9f\x98")},
		LogChunk{NodeID: "step", Stream: "stdout", Data: []byte("hello world!\xf0\x9f\x98")},
	)
	makeEnvelope := func(chunks []DecodedLogChunk, next LogCursorPosition, atEnd, finished, truncated bool) []byte {
		b, _ := json.Marshal(map[string]any{
			"chunks": chunks, "next": next, "at_end": atEnd, "finished": finished, "truncated": truncated,
		})
		return b
	}
	baseEnv := makeEnvelope([]DecodedLogChunk{}, LogCursorPosition{}, false, false, false)
	// Budget allows frame + pending cursor, but NOT frame + 2 EOF flush chunks.
	hookMax := len(baseEnv) + 210
	hook := &LogBudgetHook{
		BaseBytes: len(baseEnv),
		CursorBytes: func(p LogCursorPosition) (int, bool) {
			b, _ := json.Marshal(p)
			return len(b), len(b) <= 512
		},
		FitsResult: func(chunks []DecodedLogChunk, next LogCursorPosition, atEnd, finished, truncated bool) bool {
			return len(makeEnvelope(chunks, next, atEnd, finished, truncated)) <= hookMax
		},
	}
	first, err := PaginateDecodedLogPage(page, MergedLogPageRequest{
		Encoding:       "utf-8",
		Position:       LogCursorPosition{Offset: "0"},
		CoalesceFrames: true,
		MaxBytes:       hookMax,
		Budget:         hook,
	})
	if err != nil {
		t.Fatalf("budget hook first page failed: %v", err)
	}
	if first.Finished || first.AtEnd || !first.Truncated || len(first.Chunks) != 1 || first.Chunks[0].Text != "hello world!" {
		t.Fatalf("expected deferred EOF flush on first page, got %+v", first)
	}
	page.Chunks = nil
	second, err := PaginateDecodedLogPage(page, MergedLogPageRequest{
		Encoding:       "utf-8",
		Position:       first.Next,
		CoalesceFrames: true,
		MaxBytes:       hookMax,
		Budget:         hook,
	})
	if err != nil || !second.Finished || !second.AtEnd || second.Truncated || len(second.Chunks) != 2 {
		t.Fatalf("expected two EOF flush chunks on follow-up page, got %+v err=%v", second, err)
	}
	if second.Chunks[0].Stream != "stderr" || second.Chunks[1].Stream != "stdout" {
		t.Fatalf("follow-up EOF flush order wrong: %+v", second.Chunks)
	}

	// Verify BoundBackward stops at boundary without premature EOF flush.
	bwPage := syntheticLogPage("finished", true,
		LogChunk{NodeID: "s", Stream: "stdout", Data: []byte("one")},
		LogChunk{NodeID: "s", Stream: "stdout", Data: []byte("\xf0\x9f")},
		LogChunk{NodeID: "s", Stream: "stdout", Data: []byte("\x98\x80two")},
	)
	bound := strconv.FormatInt(bwPage.Chunks[2].Start, 10)
	bwRes, err := PaginateDecodedLogPage(bwPage, MergedLogPageRequest{
		Encoding:       "utf-8",
		Position:       LogCursorPosition{Offset: bound, Before: true},
		BoundBackward:  true,
		CoalesceFrames: true,
	})
	if err != nil {
		t.Fatalf("bounded backward failed: %v", err)
	}
	if bwRes.Finished || bwRes.AtEnd || bwRes.Truncated || len(bwRes.Chunks) != 1 || bwRes.Chunks[0].Text != "one" {
		t.Fatalf("bounded backward result unexpected: %+v", bwRes)
	}
	if bwRes.Next.Offset != bound || bwRes.Next.Until != "" || string(bwRes.Next.Pending["s:stdout"].Pending) != "\xf0\x9f" {
		t.Fatalf("bounded backward next position lost pending bytes or boundary: %+v", bwRes.Next)
	}
}

func TestPaginateDecodedLogPageRawModeAndValidation(t *testing.T) {
	// Verify MaxChunks=1 single-frame mode and Raw mode.
	rawPage := syntheticLogPage("finished", true,
		LogChunk{NodeID: "s", Stream: "stdout", Data: []byte{0x01, 0x02}},
		LogChunk{NodeID: "s", Stream: "stdout", Data: []byte{0x03, 0x04}},
	)
	rawRes, err := PaginateDecodedLogPage(rawPage, MergedLogPageRequest{
		Format:    "raw",
		Position:  LogCursorPosition{Offset: "0"},
		MaxChunks: 1,
	})
	if err != nil || len(rawRes.Chunks) != 1 || string(rawRes.Chunks[0].Raw) != "\x01\x02" || !rawRes.Truncated || rawRes.Finished {
		t.Fatalf("raw single-chunk mode unexpected: %+v err=%v", rawRes, err)
	}

	// Verify invalid cursor & invalid parameters rejection.
	badCases := []struct {
		name string
		req  MergedLogPageRequest
		code string
	}{
		{"empty_offset", MergedLogPageRequest{Position: LogCursorPosition{}}, "invalid_cursor"},
		{"negative_offset", MergedLogPageRequest{Position: LogCursorPosition{Offset: "-2"}}, "invalid_cursor"},
		{"bad_pending_key", MergedLogPageRequest{Position: LogCursorPosition{Offset: "0", Pending: map[string]DecoderState{"a:b:stdout": {}}}}, "invalid_cursor"},
		{"bad_pending_stream", MergedLogPageRequest{Position: LogCursorPosition{Offset: "0", Pending: map[string]DecoderState{"a:stdaux": {}}}}, "invalid_cursor"},
		{"bad_pending_len", MergedLogPageRequest{Position: LogCursorPosition{Offset: "0", Pending: map[string]DecoderState{"a:stdout": {Pending: []byte{1, 2, 3, 4}}}}}, "invalid_cursor"},
		{"bad_until", MergedLogPageRequest{Position: LogCursorPosition{Offset: "10", Until: "10"}, BoundBackward: true}, "invalid_cursor"},
		{"mid_rune_fragment", MergedLogPageRequest{Position: LogCursorPosition{Offset: "0", Fragment: 1}}, "invalid_cursor"},
		{"raw_with_fragment", MergedLogPageRequest{Format: "raw", Position: LogCursorPosition{Offset: "0", Fragment: 1}}, "invalid_cursor"},
		{"bad_format", MergedLogPageRequest{Format: "xml", Position: LogCursorPosition{Offset: "0"}}, "invalid_parameters"},
		{"bad_stream", MergedLogPageRequest{Stream: "stdin", Position: LogCursorPosition{Offset: "0"}}, "invalid_parameters"},
		{"bad_encoding", MergedLogPageRequest{Encoding: "ebcdic", Position: LogCursorPosition{Offset: "0"}}, "invalid_parameters"},
	}
	utf8Page := syntheticLogPage("finished", true, LogChunk{NodeID: "s", Stream: "stdout", Data: []byte("😀")})
	for _, tc := range badCases {
		if _, err := PaginateDecodedLogPage(utf8Page, tc.req); logErrorCode(err) != tc.code {
			t.Fatalf("case %s: got %v (%q), want %q", tc.name, err, logErrorCode(err), tc.code)
		}
	}
}
