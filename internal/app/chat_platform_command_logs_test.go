package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

const chatLogTestBinding = "chat-command-log-fixture"

func chatLogTestApp() *App {
	return &App{Automation: &automation.Server{Registry: automation.NewRegistry("node", "fixture", nil)}}
}

func chatLogTestPage(data ...string) localcommands.LogPage {
	page := localcommands.LogPage{Run: &localcommands.RunRecord{Phase: "finished"}, End: true}
	for i, text := range data {
		next := page.Next + int64(len(text)) + 64
		page.Chunks = append(page.Chunks, localcommands.LogChunk{
			NodeID: "step", Stream: "stdout", Start: page.Next, End: next,
			Time: time.Unix(int64(i+1), 0).UTC(), Data: []byte(text),
		})
		page.Next = next
	}
	return page
}

func chatLogTestRead(t *testing.T, a *App, out map[string]any, page localcommands.LogPage, p logPosition, stream string) ([]publicLogChunk, logPosition) {
	t.Helper()
	if p.Pending == nil {
		p.Pending = make(map[string]localcommands.DecoderState)
	}
	_, err := a.chatLogFrames(out, chatLogTestBinding, page, p, "utf-8", stream)
	if err != nil || !workspace.PlatformJSONFits(out) {
		t.Fatalf("log response exceeds budget or failed: %v", err)
	}
	return out["chunks"].([]publicLogChunk), openChatLogTestCursor(t, a, out["next_cursor"], chatLogTestBinding)
}

func openChatLogTestCursor(t *testing.T, a *App, value, binding any) logPosition {
	t.Helper()
	cursor, ok := value.(string)
	if !ok || cursor == "" {
		t.Fatal("missing log cursor")
	}
	if len(cursor) > workspace.PlatformCommandLogCursorLimit() {
		t.Fatalf("log cursor exceeds budget: %d", len(cursor))
	}
	signed, err := a.Automation.Registry.OpenCursor(cursor, binding)
	if err != nil {
		t.Fatal(err)
	}
	var next logPosition
	if err := json.Unmarshal([]byte(signed.After), &next); err != nil {
		t.Fatal(err)
	}
	return next
}

func finishedChatLogFixture(t *testing.T, writes []string) (*App, string, string) {
	t.Helper()
	a, backend, _, ids := preparePlatformCommands(t, "")
	backend.writes = writes
	run, process := startChatCommandFixture(t, a, backend, ids[0])
	if err := process.ForceStop(); err != nil {
		t.Fatal(err)
	}
	runID := run["run_id"].(string)
	await(t, "command logs finished", func() bool {
		record, err := a.Commands.RunDetails(ids[0], runID)
		return err == nil && record.Phase == "finished"
	})
	return a, ids[0], runID
}

func assertChatLogText(t *testing.T, page map[string]any, want string, finished, truncated bool) {
	t.Helper()
	var got strings.Builder
	for _, chunk := range page["chunks"].([]publicLogChunk) {
		if !finished && chunk.Final {
			t.Fatal("an earlier page flushed the decoder")
		}
		got.WriteString(chunk.Text)
	}
	if got.String() != want || page["at_end"] != finished || page["finished"] != finished || page["truncated"] != truncated {
		t.Fatalf("got %d bytes, want %d, at_end=%v finished=%v truncated=%v",
			got.Len(), len(want), page["at_end"], page["finished"], page["truncated"])
	}
}

func TestChatPlatformCommandPreviousLogPageStopsAtTailBoundary(t *testing.T) {
	for _, clipped := range []bool{false, true} {
		name := "whole page"
		if clipped {
			name = "clipped by JSON budget"
		}
		t.Run(name, func(t *testing.T) {
			assertChatLogTailBoundary(t, clipped)
		})
	}
}

func assertChatLogTailBoundary(t *testing.T, clipped bool) {
	t.Helper()
	second := strings.Repeat("B", 12_000)
	if clipped {
		second = strings.Repeat("<", 2_800) + second[2_800:]
	}
	writes := []string{
		strings.Repeat("A", 16_000), second, strings.Repeat("C", 12_000), strings.Repeat("D", 8_000),
		strings.Repeat("E", 12_000), strings.Repeat("F", 12_000) + "\xf0\x9f",
	}
	a, id, run := finishedChatLogFixture(t, writes)
	binding := []string{"chat-command-log", id, run, "", "", "utf-8"}
	read := func(cursor any) map[string]any {
		return platformAppCall(t, a, "local_command_run_status", "logs", workspace.PlatformArgs{
			"command_id": id, "run_id": run, "cursor": cursor,
		})
	}
	raw, err := a.Commands.LogPage(id, run, "", 0, false)
	if err != nil || len(raw.Chunks) != 2 {
		t.Fatalf("expected the first two input frames: %d, %v", len(raw.Chunks), err)
	}
	tail := read(nil)
	assertChatLogText(t, tail, writes[3]+writes[4], false, true)
	assertChatLogText(t, read(tail["next_cursor"]), strings.TrimSuffix(writes[5], "\xf0\x9f")+"�", true, false)
	bound := openChatLogTestCursor(t, a, tail["prev_cursor"], binding)
	if !bound.Before {
		t.Fatal("tail prev_cursor must page backward")
	}
	previous := read(tail["prev_cursor"])
	farther := openChatLogTestCursor(t, a, previous["prev_cursor"], binding)
	if !farther.Before || farther.Offset != strconv.FormatInt(raw.Chunks[1].Start, 10) {
		t.Fatalf("previous page's prev_cursor = %+v", farther)
	}
	assertChatLogText(t, read(previous["prev_cursor"]), writes[0], false, false)

	wantPages := []string{writes[1] + writes[2]}
	if clipped {
		wantPages = writes[1:3]
	}
	index := 0
	for previous["truncated"] == true {
		if index >= len(wantPages)-1 {
			t.Fatal("the backward range still reports truncation at its upper bound")
		}
		assertChatLogText(t, previous, wantPages[index], false, true)
		next := openChatLogTestCursor(t, a, previous["next_cursor"], binding)
		if next.Before || next.Offset != strconv.FormatInt(raw.Next, 10) || next.Fragment != 0 || next.Until != bound.Offset {
			t.Fatalf("clipped page did not retain its boundary: %+v", next)
		}
		previous = read(previous["next_cursor"])
		index++
	}
	if index != len(wantPages)-1 {
		t.Fatal("the backward range reported completion before delivering every frame")
	}
	assertChatLogText(t, previous, wantPages[index], false, false)
	next := openChatLogTestCursor(t, a, previous["next_cursor"], binding)
	if next.Before || next.Offset != bound.Offset || next.Fragment != 0 || next.Until != "" {
		t.Fatalf("previous range must end exactly where the tail starts: %+v", next)
	}
	assertChatLogText(t, read(previous["next_cursor"]), writes[3]+writes[4], false, true)
}

func TestChatPlatformCommandPreviousLogPageDoesNotFlushBeyondBoundary(t *testing.T) {
	a, id, run := finishedChatLogFixture(t, []string{"before", "\xf0\x9f", "\x98\x80after"})
	page, err := a.Commands.LogPage(id, run, "", 0, false)
	if err != nil || !page.End || len(page.Chunks) != 3 {
		t.Fatalf("expected three input frames up to EOF: %d, %v", len(page.Chunks), err)
	}
	offset := strconv.FormatInt(page.Chunks[2].Start, 10)
	binding := []string{"chat-command-log", id, run, "", "", "utf-8"}
	args := workspace.PlatformArgs{
		"command_id": id, "run_id": run, "cursor": a.logCursor(binding, logPosition{Offset: offset}),
	}
	later := platformAppCall(t, a, "local_command_run_status", "logs", args)
	assertChatLogText(t, later, "😀after", true, false)
	args["cursor"] = later["prev_cursor"]
	earlier := platformAppCall(t, a, "local_command_run_status", "logs", args)
	assertChatLogText(t, earlier, "before", false, false)
	next := openChatLogTestCursor(t, a, earlier["next_cursor"], binding)
	state := next.Pending[page.Chunks[1].NodeID+":stdout"]
	if next.Offset != offset || string(state.Pending) != "\xf0\x9f" {
		t.Fatalf("earlier page lost its pending UTF-8 bytes: %+v", next)
	}
}

func TestChatPlatformCommandLogBudgetStopsBeforeWholeFrame(t *testing.T) {
	a := chatLogTestApp()
	first := strings.Repeat("<", 2_000) + "😀"
	second := strings.Repeat("\x01", 2_000)
	third := strings.Repeat("&", 2_000)
	page := chatLogTestPage(first, second+"\xf0\x9f", "\x98\x80"+third, "stderr marker")
	page.Chunks[3].Stream = "stderr"
	out := map[string]any{}
	chunks, next := chatLogTestRead(t, a, out, page, logPosition{Offset: "0"}, "")
	if len(chunks) != 1 || chunks[0].Text != first+second || chunks[0].Time != page.Chunks[0].Time {
		t.Fatal("whole fitting frames must coalesce with the first timestamp")
	}
	if out["truncated"] != true || out["at_end"] != false || out["finished"] != false ||
		next.Offset != strconv.FormatInt(page.Chunks[2].Start, 10) || next.Fragment != 0 ||
		string(next.Pending["step:stdout"].Pending) != "\xf0\x9f" {
		t.Fatalf("unexpected continuation: %+v", next)
	}

	page.Chunks = page.Chunks[2:]
	out = map[string]any{}
	chunks, next = chatLogTestRead(t, a, out, page, next, "")
	if len(chunks) != 2 || chunks[0].Text != "😀"+third || chunks[1].Text != "stderr marker" ||
		chunks[1].Stream != "stderr" || out["finished"] != true || out["at_end"] != true ||
		out["truncated"] != false || next.Pending != nil {
		t.Fatal("continuation did not return the remaining frames exactly")
	}
}

func TestChatPlatformCommandLogOversizedFrameUsesUTF8Fragment(t *testing.T) {
	a := chatLogTestApp()
	page := chatLogTestPage(strings.Repeat("\xff", 16_000)+"😀", "following frame")
	want := strings.Repeat("�", 16_000) + "😀"
	out := map[string]any{}
	chunks, next := chatLogTestRead(t, a, out, page, logPosition{Offset: "0"}, "")
	if len(chunks) != 1 || next.Offset != "0" || next.Fragment <= 0 || next.Fragment >= len(want) ||
		!utf8.RuneStart(want[next.Fragment]) || chunks[0].Text != want[:next.Fragment] ||
		out["finished"] != false || out["at_end"] != false || out["truncated"] != true {
		t.Fatalf("bad first fragment: %+v", next)
	}
	for _, invalid := range []logPosition{
		{Offset: "0", Fragment: 1},
		{Offset: "0", Fragment: len(want) + 1},
		{Offset: strconv.FormatInt(page.Chunks[1].Start, 10), Fragment: next.Fragment},
	} {
		_, err := a.chatLogFrames(map[string]any{}, chatLogTestBinding, page, invalid, "utf-8", "")
		if workspace.Code(err) != "invalid_cursor" {
			t.Fatalf("invalid fragment %+v returned %v", invalid, err)
		}
	}
	fragment := next.Fragment
	out = map[string]any{}
	chunks, next = chatLogTestRead(t, a, out, page, next, "")
	if len(chunks) != 1 || chunks[0].Text != want[fragment:]+"following frame" || next.Fragment != 0 || out["finished"] != true {
		t.Fatal("remaining frame and following frame did not finish together")
	}
}

func TestChatPlatformCommandLogFilteredTailSplitsAtFrameOffset(t *testing.T) {
	a := chatLogTestApp()
	page := chatLogTestPage("filtered stderr", strings.Repeat("\xff", 16_000)+"😀", "end")
	page.Chunks[0].Stream = "stderr"
	want := strings.Repeat("�", 16_000) + "😀end"
	out := map[string]any{}
	chunks, next := chatLogTestRead(t, a, out, page, logPosition{Offset: "-1"}, "stdout")
	if len(chunks) != 1 || chunks[0].Stream != "stdout" || next.Offset != strconv.FormatInt(page.Chunks[1].Start, 10) ||
		next.Fragment <= 0 || next.Fragment >= len(want) || !utf8.RuneStart(want[next.Fragment]) ||
		chunks[0].Text != want[:next.Fragment] || out["truncated"] != true {
		t.Fatalf("filtered tail recorded an invalid fragment: %+v", next)
	}
	prefix := chunks[0].Text
	page.Chunks = page.Chunks[1:]
	out = map[string]any{}
	chunks, next = chatLogTestRead(t, a, out, page, next, "stdout")
	if len(chunks) != 1 || prefix+chunks[0].Text != want || next.Fragment != 0 ||
		out["at_end"] != true || out["finished"] != true || out["truncated"] != false {
		t.Fatal("filtered tail continuation lost or duplicated output")
	}
}

func TestChatPlatformCommandLogEOFFlushFitsOrContinues(t *testing.T) {
	a := chatLogTestApp()
	text := strings.Repeat("<", 5_000)
	page := chatLogTestPage("\xf0\x9f\x98", text+"\xf0\x9f\x98")
	page.Chunks[0].Stream = "stderr"
	offset := strconv.FormatInt(page.Next, 10)
	start := logPosition{Offset: "0"}
	t.Run("same response", func(t *testing.T) {
		out := map[string]any{}
		chunks, next := chatLogTestRead(t, a, out, page, start, "")
		if len(chunks) != 3 || chunks[0].Text != text || chunks[0].Final || !chatLogTestEOFChunks(chunks[1:]) ||
			next.Offset != offset || next.Pending != nil || out["finished"] != true ||
			out["at_end"] != true || out["truncated"] != false {
			t.Fatal("the terminal flush should fit as a distinct chunk on this page")
		}
	})
	t.Run("follow-up response", func(t *testing.T) {
		out := map[string]any{"padding": ""}
		pending := map[string]localcommands.DecoderState{
			"step:stdout": {Pending: []byte("\xf0\x9f\x98"), IgnoreBOM: true},
			"step:stderr": {Pending: []byte("\xf0\x9f\x98")},
		}
		setChatLogOutput(out, []publicLogChunk{{Step: "step", Stream: "stdout", Time: page.Chunks[1].Time, Text: text}},
			a.logCursor(chatLogTestBinding, logPosition{Offset: offset, Pending: pending}), false, false, false)
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		// Fill the measured budget with the longest flag representation.
		out = map[string]any{"padding": strings.Repeat("x", workspace.PlatformResultBytes-len(data))}
		chunks, next := chatLogTestRead(t, a, out, page, start, "")
		if len(chunks) != 1 || chunks[0].Text != text || chunks[0].Final || next.Offset != offset ||
			string(next.Pending["step:stdout"].Pending) != "\xf0\x9f\x98" || out["at_end"] != false ||
			string(next.Pending["step:stderr"].Pending) != "\xf0\x9f\x98" || out["finished"] != false || out["truncated"] != true {
			t.Fatalf("overflowing flush lost checkpoint: chunks=%d at_end=%v finished=%v truncated=%v next=%+v",
				len(chunks), out["at_end"], out["finished"], out["truncated"], next)
		}
		page.Chunks = nil
		out = map[string]any{}
		chunks, next = chatLogTestRead(t, a, out, page, next, "")
		if !chatLogTestEOFChunks(chunks) ||
			next.Pending != nil || out["finished"] != true || out["at_end"] != true || out["truncated"] != false {
			t.Fatal("the next page must contain only the terminal flush")
		}
	})
}

func chatLogTestEOFChunks(chunks []publicLogChunk) bool {
	return len(chunks) == 2 && chunks[0].Stream == "stderr" && chunks[0].Text == "�" && chunks[0].Final &&
		chunks[1].Stream == "stdout" && chunks[1].Text == "�" && chunks[1].Final
}

func TestChatPlatformCommandLogKeepsCheckpointBeforeEOF(t *testing.T) {
	a := chatLogTestApp()
	for _, tc := range []struct {
		name, phase string
		pageEnd     bool
	}{
		{name: "end of live output", phase: "running", pageEnd: true},
		{name: "more archived output", phase: "finished", pageEnd: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := chatLogTestPage("first", "second\xf0\x9f")
			page.Run.Phase, page.End = tc.phase, tc.pageEnd
			out := map[string]any{}
			chunks, next := chatLogTestRead(t, a, out, page, logPosition{Offset: "0"}, "")
			if len(chunks) != 1 || chunks[0].Text != "firstsecond" || chunks[0].Final ||
				next.Offset != strconv.FormatInt(page.Next, 10) || string(next.Pending["step:stdout"].Pending) != "\xf0\x9f" ||
				out["at_end"] != tc.pageEnd || out["finished"] != false || out["truncated"] != !tc.pageEnd {
				t.Fatal("non-EOF page must preserve its checkpoint and reflect the page boundary")
			}
		})
	}
}
