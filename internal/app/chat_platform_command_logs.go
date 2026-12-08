package app

import (
	"bytes"
	"encoding/json"
	"maps"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func (a *App) chatCommandLogs(args workspace.PlatformArgs, out map[string]any) (any, error) {
	id, run, step, stream := args.String("command_id"), args.String("run_id"), args.String("step_id"), args.String("stream")
	displayEncoding := args.String("encoding")
	if displayEncoding == "auto" {
		displayEncoding = ""
	}
	encoding, err := localcommands.NormalizeLogEncoding(displayEncoding)
	if err != nil {
		return nil, platformError("invalid_request")
	}
	binding := []string{"chat-command-log", id, run, step, stream, encoding}
	cursor, err := a.Automation.Registry.OpenCursor(args.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	p := logPosition{Offset: "-1"}
	if cursor.After != "" && json.Unmarshal([]byte(cursor.After), &p) != nil {
		return nil, platformError("invalid_cursor")
	}
	if p.Pending == nil {
		p.Pending = make(map[string]localcommands.DecoderState)
	}
	offset, err := strconv.ParseInt(p.Offset, 10, 64)
	if err != nil || offset < -1 || p.Fragment < 0 || p.Fragment > 3*16*1024 || len(p.Pending) > 128 {
		return nil, platformError("invalid_cursor")
	}
	var upperBound int64 = -1
	switch {
	case p.Before && offset >= 0:
		upperBound, p.Until = offset, p.Offset
	case p.Until != "":
		upperBound, err = strconv.ParseInt(p.Until, 10, 64)
		if err != nil || offset < 0 || upperBound <= offset {
			return nil, platformError("invalid_cursor")
		}
	}
	page, err := a.Commands.LogPage(id, run, step, offset, p.Before)
	if err != nil {
		return nil, err
	}
	if upperBound >= 0 {
		limitChatLogPage(&page, upperBound)
	}
	for _, seed := range page.Context[encoding] {
		p.Pending[seed.NodeID+":"+seed.Stream] = localcommands.DecoderState{Pending: seed.Data, IgnoreBOM: seed.IgnoreBOM}
	}
	p.Before = false
	out = maps.Clone(out)
	out["encoding"] = encoding
	if page.Start > 0 {
		out["prev_cursor"] = a.logCursor(binding, logPosition{Offset: strconv.FormatInt(page.Start, 10), Before: true})
	}
	return a.chatLogFrames(out, binding, page, p, encoding, stream)
}

func limitChatLogPage(page *localcommands.LogPage, upperBound int64) {
	for i, chunk := range page.Chunks {
		if chunk.Start >= upperBound {
			page.Chunks, page.Next = page.Chunks[:i], upperBound
			break
		}
	}
	page.Next = min(page.Next, upperBound)
	page.End = false
}

func (a *App) chatLogFrames(out map[string]any, binding any, page localcommands.LogPage, p logPosition, encoding, stream string) (any, error) {
	wasBounded := p.Until != ""
	batch := chatLogBatch{chunks: []publicLogChunk{}}
	// All-false flags reserve the longest JSON representation.
	setChatLogOutput(out, batch.chunks, "", false, false, false)
	envelope, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	batch.size = len(envelope)
	if p.Fragment > 0 && (len(page.Chunks) == 0 || p.Offset != strconv.FormatInt(page.Chunks[0].Start, 10)) {
		return nil, platformError("invalid_cursor")
	}
	cursorBytes := 0
	for i, frame := range page.Chunks {
		key := frame.NodeID + ":" + frame.Stream
		old := p.Pending[key]
		chunk, state, err := decodeChatLogFrame(frame, encoding, stream, old, p.Fragment)
		if err != nil {
			return nil, err
		}
		size, join, err := batch.measure(chunk)
		if err != nil {
			return nil, err
		}
		next := advanceChatLogPosition(p, chatLogNextOffset(page, i))
		changed := old.IgnoreBOM != state.IgnoreBOM || !bytes.Equal(old.Pending, state.Pending)
		if changed {
			setLogState(next.Pending, key, state)
		}
		// The signed cursor uses URL-safe base64, so it adds one JSON byte
		// per character. With unchanged state only the offset's width matters.
		if changed || cursorBytes == 0 || p.Fragment != 0 || len(next.Offset) != len(p.Offset) || next.Until != p.Until {
			cursorBytes = len(a.logCursor(binding, next))
		}
		if cursorBytes > workspace.PlatformCommandLogCursorLimit() || batch.size+size+cursorBytes > workspace.PlatformResultBytes {
			if changed {
				setLogState(p.Pending, key, old)
			}
			p.Offset = strconv.FormatInt(frame.Start, 10)
			if len(batch.chunks) != 0 {
				return a.chatLogResult(out, binding, batch.finish(), p, false, false, true)
			}
			return a.splitChatLogFrame(out, binding, chunk, p)
		}
		batch.add(chunk, size, join)
		p = next
	}
	p = advanceChatLogPosition(p, page.Next)
	if wasBounded {
		return a.chatLogResult(out, binding, batch.finish(), p, false, false, p.Until != "")
	}
	return a.finishChatLogPage(out, binding, page, batch.finish(), p, encoding, stream)
}

// Use the next frame's start even when a node-filtered page skips frames.
func chatLogNextOffset(page localcommands.LogPage, index int) int64 {
	if index+1 < len(page.Chunks) {
		return page.Chunks[index+1].Start
	}
	return page.Next
}

func advanceChatLogPosition(p logPosition, offset int64) logPosition {
	p.Offset, p.Fragment = strconv.FormatInt(offset, 10), 0
	// Retain the bound across clipped responses until the whole range has
	// been delivered. From the boundary the cursor can page forward normally.
	if p.Offset == p.Until {
		p.Until = ""
	}
	return p
}

func decodeChatLogFrame(frame localcommands.LogChunk, encoding, stream string, state localcommands.DecoderState, fragment int) (publicLogChunk, localcommands.DecoderState, error) {
	if stream != "" && frame.Stream != stream {
		if fragment != 0 {
			return publicLogChunk{}, state, platformError("invalid_cursor")
		}
		return publicLogChunk{}, state, nil
	}
	text, next, err := localcommands.DecodeLogText(encoding, state, frame.Data, false)
	if err != nil {
		return publicLogChunk{}, state, err
	}
	if fragment < 0 || fragment > len(text) || fragment < len(text) && !utf8.RuneStart(text[fragment]) {
		return publicLogChunk{}, state, platformError("invalid_cursor")
	}
	return publicLogChunk{Step: frame.NodeID, Stream: frame.Stream, Time: frame.Time, Text: text[fragment:]}, next, nil
}

// Measure only newly added JSON bytes. Joining strings preserves the first
// frame's metadata and adds just the escaped contents of the second string.
type chatLogBatch struct {
	chunks []publicLogChunk
	tail   strings.Builder
	size   int
}

func (b *chatLogBatch) measure(chunk publicLogChunk) (int, bool, error) {
	if chunk.Text == "" {
		return 0, false, nil
	}
	if n := len(b.chunks); n > 0 {
		last := b.chunks[n-1]
		if last.Step == chunk.Step && last.Stream == chunk.Stream {
			encoded, err := json.Marshal(chunk.Text)
			return len(encoded) - 2, true, err
		}
	}
	encoded, err := json.Marshal(chunk)
	size := len(encoded)
	if len(b.chunks) > 0 {
		size++ // comma
	}
	return size, false, err
}

func (b *chatLogBatch) add(chunk publicLogChunk, size int, join bool) {
	if chunk.Text == "" {
		return
	}
	if !join {
		b.finish()
		b.tail.Reset()
		b.chunks = append(b.chunks, chunk)
	}
	b.tail.WriteString(chunk.Text)
	b.size += size
}

func (b *chatLogBatch) finish() []publicLogChunk {
	if n := len(b.chunks); n > 0 {
		b.chunks[n-1].Text = b.tail.String()
	}
	return b.chunks
}

func (a *App) splitChatLogFrame(out map[string]any, binding any, chunk publicLogChunk, p logPosition) (any, error) {
	if chunk.Text == "" {
		return nil, platformError("response_limit")
	}
	return fitPlatformText(chunk.Text, len(chunk.Text), func(prefix string) any {
		if len(prefix) == len(chunk.Text) {
			return nil // The whole frame already failed the budget check.
		}
		next := p
		next.Fragment += len(prefix)
		cursor := a.logCursor(binding, next)
		if len(cursor) > workspace.PlatformCommandLogCursorLimit() {
			return nil
		}
		part := chunk
		part.Text = prefix
		setChatLogOutput(out, []publicLogChunk{part}, cursor, false, false, true)
		return out
	})
}

func (a *App) finishChatLogPage(out map[string]any, binding any, page localcommands.LogPage, chunks []publicLogChunk, p logPosition, encoding, stream string) (any, error) {
	if !page.End || page.Run == nil || page.Run.Phase != "finished" {
		return a.chatLogResult(out, binding, chunks, p, page.End, false, !page.End)
	}
	finished := p
	finished.Pending = nil
	if !hasLogRemainder(p.Pending, stream) {
		return a.chatLogResult(out, binding, chunks, finished, true, true, false)
	}
	flush, err := flushChatLog(p.Pending, encoding, stream)
	if err != nil {
		return nil, err
	}
	if result, err := a.chatLogResult(out, binding, append(chunks, flush...), finished, true, true, false); err == nil {
		return result, nil
	}
	return a.chatLogResult(out, binding, chunks, p, false, false, true)
}

func setChatLogOutput(out map[string]any, chunks []publicLogChunk, cursor string, atEnd, finished, truncated bool) {
	out["chunks"], out["next_cursor"] = chunks, cursor
	out["at_end"], out["finished"], out["truncated"] = atEnd, finished, truncated
}

func (a *App) chatLogResult(out map[string]any, binding any, chunks []publicLogChunk, p logPosition, atEnd, finished, truncated bool) (any, error) {
	cursor := a.logCursor(binding, p)
	setChatLogOutput(out, chunks, cursor, atEnd, finished, truncated)
	if len(cursor) > workspace.PlatformCommandLogCursorLimit() || !workspace.PlatformJSONFits(out) {
		return nil, platformError("response_limit")
	}
	return out, nil
}

func setLogState(states map[string]localcommands.DecoderState, key string, value localcommands.DecoderState) {
	if len(value.Pending) == 0 && !value.IgnoreBOM {
		delete(states, key)
		return
	}
	states[key] = value
}

func hasLogRemainder(states map[string]localcommands.DecoderState, stream string) bool {
	for key, value := range states {
		if len(value.Pending) != 0 && (stream == "" || strings.HasSuffix(key, ":"+stream)) {
			return true
		}
	}
	return false
}

func flushChatLog(states map[string]localcommands.DecoderState, encoding, stream string) ([]publicLogChunk, error) {
	keys := make([]string, 0, len(states))
	for key := range states {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := []publicLogChunk{}
	for _, key := range keys {
		step, source, ok := strings.Cut(key, ":")
		if !ok || stream != "" && stream != source || len(states[key].Pending) == 0 {
			continue
		}
		text, _, err := localcommands.DecodeLogText(encoding, states[key], nil, true)
		if err != nil {
			return nil, err
		}
		if text != "" {
			out = append(out, publicLogChunk{Step: step, Stream: source, Text: text, Final: true})
		}
	}
	return out, nil
}
