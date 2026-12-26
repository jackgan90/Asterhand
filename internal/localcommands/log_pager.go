package localcommands

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

const (
	maxLogPendingStates = 128
	maxLogFragmentBytes = 3 * logBlockSize
	maxLogStepIDBytes   = 64
	maxLogPendingBytes  = 3
)

// LogCursorPosition is the unsigned, serializable pagination checkpoint for
// decoded command logs. Callers seal and authenticate it inside their own
// scoped cursors without exposing signing or authorization to localcommands.
type LogCursorPosition struct {
	Offset   string                  `json:"offset"`
	Fragment int                     `json:"fragment,omitempty"`
	Before   bool                    `json:"before,omitempty"`
	Until    string                  `json:"until,omitempty"`
	Pending  map[string]DecoderState `json:"pending,omitempty"`
}

// DecodedLogChunk is one raw or decoded log chunk returned by ReadDecodedLogPage.
type DecodedLogChunk struct {
	Step   string    `json:"step_id"`
	Stream string    `json:"stream"`
	Time   time.Time `json:"time,omitempty"`
	Text   string    `json:"text,omitempty"`
	Raw    []byte    `json:"raw,omitempty"`
	Final  bool      `json:"final,omitempty"`
}

// LogBudgetHook lets callers with custom outer envelopes or signed cursors
// supply exact cursor byte measurement and final fit checks while keeping
// cursor signing outside internal/localcommands.
type LogBudgetHook struct {
	// BaseBytes is the pre-measured byte size of the caller's outer response
	// envelope with empty chunks and an empty continuation cursor.
	BaseBytes int
	// CursorBytes returns the serialized byte length of a cursor for pos and
	// reports whether the cursor itself stays within the caller's cursor limit.
	CursorBytes func(pos LogCursorPosition) (int, bool)
	// FitsResult optionally verifies whether a complete candidate page fits the
	// caller's outer response and cursor limits (used for single-frame splitting
	// and EOF flush fitting).
	FitsResult func(chunks []DecodedLogChunk, next LogCursorPosition, atEnd, finished, truncated bool) bool
}

// MergedLogPageRequest configures one bounded raw or decoded log page read.
type MergedLogPageRequest struct {
	CommandID string
	RunID     string
	StepID    string

	Stream   string
	Format   string
	Encoding string

	Position LogCursorPosition

	// BoundBackward caps backward pages at their starting offset and retains
	// Position.Until across clipped forward continuations until that boundary.
	BoundBackward bool
	// CoalesceFrames merges adjacent same-step, same-stream text frames into
	// one chunk (preserving the first frame's timestamp) and skips frames that
	// decode to empty text while still advancing decoder state.
	CoalesceFrames bool

	// MaxChunks caps emitted chunks per page when > 0 (e.g. 1 for automation
	// single-frame paging). 0 allows as many chunks as fit the byte budget.
	MaxChunks int
	// MaxBytes caps page size when > 0. With Budget == nil it bounds total
	// emitted UTF-8 text bytes (or raw payload bytes in raw mode). With
	// Budget != nil it bounds BaseBytes + chunks JSON + CursorBytes.
	MaxBytes int
	// MaxChunkTextBytes optionally caps a single decoded text chunk's UTF-8 bytes.
	MaxChunkTextBytes int
	// MaxChunkJSONBytes optionally caps a single decoded text chunk's JSON-encoded
	// string length.
	MaxChunkJSONBytes int

	Budget *LogBudgetHook
}

// MergedLogPageResult holds the decoded chunks, unsigned pagination positions,
// and boundary/completion flags for one log page.
type MergedLogPageResult struct {
	Run       *RunRecord         `json:"run,omitempty"`
	Chunks    []DecodedLogChunk  `json:"chunks"`
	Next      LogCursorPosition  `json:"next"`
	Previous  *LogCursorPosition `json:"previous,omitempty"`
	AtEnd     bool               `json:"at_end"`
	Finished  bool               `json:"finished"`
	Truncated bool               `json:"truncated"`
	Encoding  string             `json:"encoding"`
}

// ValidateLogPosition validates an unsigned cursor position and returns its
// parsed byte offset and optional upper bound (when boundBackward is enabled).
func ValidateLogPosition(pos LogCursorPosition, boundBackward bool) (int64, int64, error) {
	offset, err := strconv.ParseInt(pos.Offset, 10, 64)
	if err != nil || offset < -1 || pos.Fragment < 0 || pos.Fragment > maxLogFragmentBytes || len(pos.Pending) > maxLogPendingStates {
		return 0, -1, invalidLogCursor()
	}
	for k, state := range pos.Pending {
		step, stream, ok := strings.Cut(k, ":")
		if !ok || strings.Contains(stream, ":") || len(step) > maxLogStepIDBytes ||
			(stream != "stdout" && stream != "stderr") || len(state.Pending) > maxLogPendingBytes {
			return 0, -1, invalidLogCursor()
		}
	}
	upperBound := int64(-1)
	if boundBackward {
		switch {
		case pos.Before && offset >= 0:
			upperBound = offset
		case pos.Until != "":
			upperBound, err = strconv.ParseInt(pos.Until, 10, 64)
			if err != nil || offset < 0 || upperBound <= offset {
				return 0, -1, invalidLogCursor()
			}
		}
	}
	return offset, upperBound, nil
}

// ReadDecodedLogPage loads a raw log page from the registry and runs shared
// textcodec decoding, deterministic EOF flush ordering, and bounded pagination.
func (r *Registry) ReadDecodedLogPage(req MergedLogPageRequest) (MergedLogPageResult, error) {
	format, encoding, offset, upperBound, err := normalizeMergedLogRequest(req)
	if err != nil {
		return MergedLogPageResult{}, err
	}
	page, err := r.LogPage(req.CommandID, req.RunID, req.StepID, offset, req.Position.Before)
	if err != nil {
		return MergedLogPageResult{}, err
	}
	return paginateNormalizedLogPage(page, req, format, encoding, offset, upperBound)
}

// PaginateDecodedLogPage decodes, merges, budgets, and flushes an already
// loaded LogPage without touching disk or cursor signing.
func PaginateDecodedLogPage(page LogPage, req MergedLogPageRequest) (MergedLogPageResult, error) {
	format, encoding, offset, upperBound, err := normalizeMergedLogRequest(req)
	if err != nil {
		return MergedLogPageResult{}, err
	}
	return paginateNormalizedLogPage(page, req, format, encoding, offset, upperBound)
}

func invalidLogCursor() error {
	return problem("invalid_cursor", "err.localcmd.invalid_log_cursor")
}

func invalidLogParams() error {
	return problem("invalid_parameters", "err.localcmd.invalid_wire_req")
}

func logResponseLimit() error {
	return problem("response_limit", "err.localcmd.limit_exceeded")
}

func normalizeMergedLogRequest(req MergedLogPageRequest) (string, string, int64, int64, error) {
	encoding, err := NormalizeLogEncoding(req.Encoding)
	if err != nil {
		return "", "", 0, -1, err
	}
	format := req.Format
	if format == "" {
		format = "text"
	}
	if format != "text" && format != "raw" || req.Stream != "" && req.Stream != "stdout" && req.Stream != "stderr" {
		return "", "", 0, -1, invalidLogParams()
	}
	offset, upperBound, err := ValidateLogPosition(req.Position, req.BoundBackward)
	if err != nil {
		return "", "", 0, -1, err
	}
	return format, encoding, offset, upperBound, nil
}

func paginateNormalizedLogPage(page LogPage, req MergedLogPageRequest, format, encoding string, offset, upperBound int64) (MergedLogPageResult, error) {
	pos := cloneLogPosition(req.Position)
	if req.BoundBackward && upperBound >= 0 {
		limitLogPage(&page, upperBound)
		if pos.Before && offset >= 0 {
			pos.Until = pos.Offset
		}
	}
	for _, seed := range page.Context[encoding] {
		pos.Pending[seed.NodeID+":"+seed.Stream] = DecoderState{
			Pending:   slices.Clone(seed.Data),
			IgnoreBOM: seed.IgnoreBOM,
		}
	}
	pos.Before = false
	wasBounded := pos.Until != ""

	var prev *LogCursorPosition
	if page.Start > 0 {
		prev = &LogCursorPosition{Offset: strconv.FormatInt(page.Start, 10), Before: true}
	}
	if pos.Fragment > 0 {
		if format == "raw" || len(page.Chunks) == 0 || pos.Offset != strconv.FormatInt(page.Chunks[0].Start, 10) {
			return MergedLogPageResult{}, invalidLogCursor()
		}
	}

	batch := newLogChunkBatch(req.Budget, req.CoalesceFrames)
	stopped, err := consumeLogFrames(page, req, format, encoding, &pos, &batch)
	if err != nil {
		return MergedLogPageResult{}, err
	}
	if stopped {
		chunks := batch.finish()
		if err := verifyLogBudgetFit(req, chunks, pos, false, false, true); err != nil {
			return MergedLogPageResult{}, err
		}
		return MergedLogPageResult{
			Run:       page.Run,
			Chunks:    chunks,
			Next:      pos,
			Previous:  prev,
			Truncated: true,
			Encoding:  encoding,
		}, nil
	}
	return finishDecodedLogPage(page, req, format, encoding, pos, prev, batch.finish(), batch.textBytes, wasBounded)
}

func consumeLogFrames(page LogPage, req MergedLogPageRequest, format, encoding string, pos *LogCursorPosition, batch *logChunkBatch) (bool, error) {
	cursorBytes, cursorOK, hasCursor := 0, true, false
	for i, frame := range page.Chunks {
		if req.Stream != "" && frame.Stream != req.Stream {
			if pos.Fragment != 0 {
				return false, invalidLogCursor()
			}
			*pos = advanceLogPosition(*pos, logPageNextOffset(page, i))
			continue
		}
		if format == "raw" {
			stopped, err := consumeRawLogFrame(page, i, frame, req, pos, batch, &cursorBytes, &cursorOK, &hasCursor)
			if err != nil || stopped {
				return stopped, err
			}
			continue
		}
		stopped, err := consumeTextLogFrame(page, i, frame, req, encoding, pos, batch, &cursorBytes, &cursorOK, &hasCursor)
		if err != nil || stopped {
			return stopped, err
		}
	}
	return false, nil
}

func consumeRawLogFrame(page LogPage, index int, frame LogChunk, req MergedLogPageRequest, pos *LogCursorPosition, batch *logChunkBatch, cursorBytes *int, cursorOK, hasCursor *bool) (bool, error) {
	chunk := DecodedLogChunk{Step: frame.NodeID, Stream: frame.Stream, Time: frame.Time, Raw: frame.Data}
	nextPos := advanceLogPosition(*pos, logPageNextOffset(page, index))
	size, _, err := batch.measure(chunk)
	if err != nil {
		return false, err
	}
	fits, err := frameFitsBudget(req, batch, len(frame.Data), size, false, *pos, nextPos, cursorBytes, cursorOK, hasCursor)
	if err != nil {
		return false, err
	}
	if !fits {
		pos.Offset = strconv.FormatInt(frame.Start, 10)
		if len(batch.chunks) > 0 {
			return true, nil
		}
		return false, logResponseLimit()
	}
	batch.addRaw(chunk, size)
	*pos = nextPos
	return req.MaxChunks > 0 && len(batch.chunks) >= req.MaxChunks && index < len(page.Chunks)-1, nil
}

func consumeTextLogFrame(page LogPage, index int, frame LogChunk, req MergedLogPageRequest, encoding string, pos *LogCursorPosition, batch *logChunkBatch, cursorBytes *int, cursorOK, hasCursor *bool) (bool, error) {
	key := frame.NodeID + ":" + frame.Stream
	oldState := pos.Pending[key]
	text, nextState, err := DecodeLogText(encoding, oldState, frame.Data, false)
	if err != nil {
		return false, err
	}
	if pos.Fragment < 0 || pos.Fragment > len(text) || pos.Fragment < len(text) && !utf8.RuneStart(text[pos.Fragment]) {
		return false, invalidLogCursor()
	}
	rest := text[pos.Fragment:]
	if clamped := clampChunkText(rest, req.MaxChunkTextBytes, req.MaxChunkJSONBytes); len(clamped) < len(rest) {
		pos.Offset = strconv.FormatInt(frame.Start, 10)
		if len(batch.chunks) > 0 {
			pos.Fragment = 0
			return true, nil
		}
		if len(clamped) == 0 {
			return false, logResponseLimit()
		}
		chunk := DecodedLogChunk{Step: frame.NodeID, Stream: frame.Stream, Time: frame.Time, Text: clamped}
		size, join, err := batch.measure(chunk)
		if err != nil {
			return false, err
		}
		batch.addText(chunk, size, join)
		pos.Fragment += len(clamped)
		return true, nil
	}

	chunk := DecodedLogChunk{Step: frame.NodeID, Stream: frame.Stream, Time: frame.Time, Text: rest}
	size, join, err := batch.measure(chunk)
	if err != nil {
		return false, err
	}
	nextPos := advanceLogPosition(*pos, logPageNextOffset(page, index))
	changed := !decoderStateEqual(oldState, nextState)
	if changed {
		setDecoderState(nextPos.Pending, key, nextState)
	}
	fits, err := frameFitsBudget(req, batch, len(chunk.Text), size, changed, *pos, nextPos, cursorBytes, cursorOK, hasCursor)
	if err != nil {
		return false, err
	}
	if !fits {
		if changed {
			setDecoderState(pos.Pending, key, oldState)
		}
		pos.Offset = strconv.FormatInt(frame.Start, 10)
		if len(batch.chunks) > 0 {
			return true, nil
		}
		part, splitPos, err := splitOversizedTextFrame(chunk, *pos, req)
		if err != nil {
			return false, err
		}
		splitSize, splitJoin, err := batch.measure(part)
		if err != nil {
			return false, err
		}
		batch.addText(part, splitSize, splitJoin)
		*pos = splitPos
		return true, nil
	}
	batch.addText(chunk, size, join)
	*pos = nextPos
	return req.MaxChunks > 0 && len(batch.chunks) >= req.MaxChunks && index < len(page.Chunks)-1, nil
}

func frameFitsBudget(req MergedLogPageRequest, batch *logChunkBatch, payloadBytes, jsonDelta int, stateChanged bool, prevPos, nextPos LogCursorPosition, cursorBytes *int, cursorOK, hasCursor *bool) (bool, error) {
	if req.Budget != nil {
		if req.Budget.CursorBytes != nil {
			needMeasure := stateChanged || !*hasCursor || prevPos.Fragment != 0 ||
				len(nextPos.Offset) != len(prevPos.Offset) || nextPos.Until != prevPos.Until
			if needMeasure {
				*cursorBytes, *cursorOK = req.Budget.CursorBytes(nextPos)
				*hasCursor = true
			}
			if !*cursorOK {
				return false, nil
			}
		}
		if req.MaxBytes > 0 && batch.jsonSize+jsonDelta+*cursorBytes > req.MaxBytes {
			return false, nil
		}
		return true, nil
	}
	if req.MaxBytes > 0 && batch.textBytes+payloadBytes > req.MaxBytes {
		return false, nil
	}
	return true, nil
}

func splitOversizedTextFrame(chunk DecodedLogChunk, pos LogCursorPosition, req MergedLogPageRequest) (DecodedLogChunk, LogCursorPosition, error) {
	if chunk.Text == "" {
		return DecodedLogChunk{}, pos, logResponseLimit()
	}
	if req.Budget == nil {
		prefix := textcodec.ClampUTF8String(chunk.Text, req.MaxBytes)
		if len(prefix) == 0 {
			return DecodedLogChunk{}, pos, logResponseLimit()
		}
		part := chunk
		part.Text = prefix
		pos.Fragment += len(prefix)
		return part, pos, nil
	}
	fitsPrefix := func(prefix string) (DecodedLogChunk, LogCursorPosition, bool) {
		if len(prefix) == len(chunk.Text) {
			return DecodedLogChunk{}, pos, false
		}
		next := pos
		next.Fragment += len(prefix)
		part := chunk
		part.Text = prefix
		if req.Budget.FitsResult != nil {
			return part, next, req.Budget.FitsResult([]DecodedLogChunk{part}, next, false, false, true)
		}
		cursorLen := 0
		if req.Budget.CursorBytes != nil {
			var ok bool
			cursorLen, ok = req.Budget.CursorBytes(next)
			if !ok {
				return DecodedLogChunk{}, pos, false
			}
		}
		encoded, err := json.Marshal(part)
		if err != nil {
			return DecodedLogChunk{}, pos, false
		}
		return part, next, req.MaxBytes <= 0 || req.Budget.BaseBytes+len(encoded)+cursorLen <= req.MaxBytes
	}
	low, high := 0, len(chunk.Text)
	for low < high {
		mid := low + (high-low+1)/2
		if _, _, ok := fitsPrefix(textcodec.ClampUTF8String(chunk.Text, mid)); ok {
			low = mid
		} else {
			high = mid - 1
		}
	}
	prefix := textcodec.ClampUTF8String(chunk.Text, low)
	if len(prefix) == 0 {
		return DecodedLogChunk{}, pos, logResponseLimit()
	}
	part, next, ok := fitsPrefix(prefix)
	if !ok {
		return DecodedLogChunk{}, pos, logResponseLimit()
	}
	return part, next, nil
}

func finishDecodedLogPage(page LogPage, req MergedLogPageRequest, format, encoding string, pos LogCursorPosition, prev *LogCursorPosition, chunks []DecodedLogChunk, usedTextBytes int, wasBounded bool) (MergedLogPageResult, error) {
	pos = advanceLogPosition(pos, page.Next)
	if wasBounded {
		truncated := pos.Until != ""
		if err := verifyLogBudgetFit(req, chunks, pos, false, false, truncated); err != nil {
			return MergedLogPageResult{}, err
		}
		return MergedLogPageResult{Run: page.Run, Chunks: chunks, Next: pos, Previous: prev, Truncated: truncated, Encoding: encoding}, nil
	}
	if !page.End || page.Run == nil || page.Run.Phase != "finished" {
		truncated := !page.End
		if err := verifyLogBudgetFit(req, chunks, pos, page.End, false, truncated); err != nil {
			return MergedLogPageResult{}, err
		}
		return MergedLogPageResult{Run: page.Run, Chunks: chunks, Next: pos, Previous: prev, AtEnd: page.End, Truncated: truncated, Encoding: encoding}, nil
	}
	finishedPos := cloneLogPosition(pos)
	finishedPos.Pending = nil
	if format != "text" || !hasPendingLogRemainder(pos.Pending, req.Stream) {
		if err := verifyLogBudgetFit(req, chunks, finishedPos, true, true, false); err != nil {
			return MergedLogPageResult{}, err
		}
		return MergedLogPageResult{Run: page.Run, Chunks: chunks, Next: finishedPos, Previous: prev, AtEnd: true, Finished: true, Encoding: encoding}, nil
	}
	return finishEOFFlush(page, req, encoding, pos, finishedPos, prev, chunks, usedTextBytes)
}

func finishEOFFlush(page LogPage, req MergedLogPageRequest, encoding string, pos, finishedPos LogCursorPosition, prev *LogCursorPosition, chunks []DecodedLogChunk, usedTextBytes int) (MergedLogPageResult, error) {
	flushed, err := flushPendingLogDecoders(pos.Pending, encoding, req.Stream)
	if err != nil {
		return MergedLogPageResult{}, err
	}
	combined := append(slices.Clone(chunks), flushed...)
	if eofFlushFits(req, combined, finishedPos, usedTextBytes, flushed) {
		return MergedLogPageResult{Run: page.Run, Chunks: combined, Next: finishedPos, Previous: prev, AtEnd: true, Finished: true, Encoding: encoding}, nil
	}
	if req.Budget == nil && req.MaxBytes > 0 && len(chunks) == 0 {
		partial, remaining, err := takeBoundedEOFFlush(pos, flushed, req.MaxBytes)
		if err != nil {
			return MergedLogPageResult{}, err
		}
		return MergedLogPageResult{Run: page.Run, Chunks: partial, Next: remaining, Previous: prev, Truncated: true, Encoding: encoding}, nil
	}
	if err := verifyLogBudgetFit(req, chunks, pos, false, false, true); err != nil {
		return MergedLogPageResult{}, err
	}
	return MergedLogPageResult{Run: page.Run, Chunks: chunks, Next: pos, Previous: prev, Truncated: true, Encoding: encoding}, nil
}

func eofFlushFits(req MergedLogPageRequest, combined []DecodedLogChunk, finishedPos LogCursorPosition, usedTextBytes int, flushed []DecodedLogChunk) bool {
	if req.Budget != nil {
		return verifyLogBudgetFit(req, combined, finishedPos, true, true, false) == nil
	}
	if req.MaxBytes <= 0 {
		return true
	}
	total := usedTextBytes
	for _, chunk := range flushed {
		total += len(chunk.Text)
	}
	return total <= req.MaxBytes
}

func takeBoundedEOFFlush(pos LogCursorPosition, flushed []DecodedLogChunk, maxBytes int) ([]DecodedLogChunk, LogCursorPosition, error) {
	next := cloneLogPosition(pos)
	out := make([]DecodedLogChunk, 0, len(flushed))
	used := 0
	for _, chunk := range flushed {
		if used+len(chunk.Text) > maxBytes {
			break
		}
		used += len(chunk.Text)
		out = append(out, chunk)
		delete(next.Pending, chunk.Step+":"+chunk.Stream)
	}
	if len(out) == 0 {
		return nil, pos, logResponseLimit()
	}
	return out, next, nil
}

func verifyLogBudgetFit(req MergedLogPageRequest, chunks []DecodedLogChunk, next LogCursorPosition, atEnd, finished, truncated bool) error {
	if req.Budget == nil {
		return nil
	}
	if req.Budget.FitsResult != nil {
		if !req.Budget.FitsResult(chunks, next, atEnd, finished, truncated) {
			return logResponseLimit()
		}
		return nil
	}
	cursorLen := 0
	if req.Budget.CursorBytes != nil {
		var ok bool
		cursorLen, ok = req.Budget.CursorBytes(next)
		if !ok {
			return logResponseLimit()
		}
	}
	if req.MaxBytes > 0 {
		encoded, err := json.Marshal(chunks)
		if err != nil {
			return err
		}
		// BaseBytes already accounts for the empty "[]" slice literal.
		if req.Budget.BaseBytes+(len(encoded)-2)+cursorLen > req.MaxBytes {
			return logResponseLimit()
		}
	}
	return nil
}

func clampChunkText(text string, maxTextBytes, maxJSONBytes int) string {
	part := text
	if maxTextBytes > 0 && len(part) > maxTextBytes {
		part = textcodec.ClampUTF8String(part, maxTextBytes)
	}
	if maxJSONBytes > 0 {
		for len(part) > 0 {
			b, _ := json.Marshal(part)
			if len(b) <= maxJSONBytes {
				break
			}
			part = textcodec.ClampUTF8String(part, len(part)/2)
		}
	}
	return part
}

func limitLogPage(page *LogPage, upperBound int64) {
	for i, chunk := range page.Chunks {
		if chunk.Start >= upperBound {
			page.Chunks, page.Next = page.Chunks[:i], upperBound
			break
		}
	}
	page.Next = min(page.Next, upperBound)
	page.End = false
}

func logPageNextOffset(page LogPage, index int) int64 {
	if index+1 < len(page.Chunks) {
		return page.Chunks[index+1].Start
	}
	return page.Next
}

func advanceLogPosition(p LogCursorPosition, offset int64) LogCursorPosition {
	p.Offset, p.Fragment = strconv.FormatInt(offset, 10), 0
	if p.Offset == p.Until {
		p.Until = ""
	}
	return p
}

func cloneLogPosition(p LogCursorPosition) LogCursorPosition {
	out := p
	out.Pending = make(map[string]DecoderState, len(p.Pending))
	for k, v := range p.Pending {
		out.Pending[k] = DecoderState{Pending: slices.Clone(v.Pending), IgnoreBOM: v.IgnoreBOM}
	}
	return out
}

func decoderStateEqual(a, b DecoderState) bool {
	return a.IgnoreBOM == b.IgnoreBOM && bytes.Equal(a.Pending, b.Pending)
}

func setDecoderState(states map[string]DecoderState, key string, value DecoderState) {
	if len(value.Pending) == 0 && !value.IgnoreBOM {
		delete(states, key)
		return
	}
	states[key] = DecoderState{Pending: slices.Clone(value.Pending), IgnoreBOM: value.IgnoreBOM}
}

func hasPendingLogRemainder(states map[string]DecoderState, stream string) bool {
	for key, value := range states {
		if len(value.Pending) != 0 && (stream == "" || strings.HasSuffix(key, ":"+stream)) {
			return true
		}
	}
	return false
}

// flushPendingLogDecoders flushes incomplete byte sequences across all active
// node/stream decoders in deterministic lexicographical "<step>:<stream>" order.
func flushPendingLogDecoders(states map[string]DecoderState, encoding, stream string) ([]DecodedLogChunk, error) {
	keys := slices.Collect(maps.Keys(states))
	sort.Strings(keys)
	out := []DecodedLogChunk{}
	for _, key := range keys {
		step, source, ok := strings.Cut(key, ":")
		if !ok || stream != "" && stream != source || len(states[key].Pending) == 0 {
			continue
		}
		text, _, err := DecodeLogText(encoding, states[key], nil, true)
		if err != nil {
			return nil, err
		}
		if text != "" {
			out = append(out, DecodedLogChunk{Step: step, Stream: source, Text: text, Final: true})
		}
	}
	return out, nil
}

type logChunkBatch struct {
	chunks    []DecodedLogChunk
	tail      strings.Builder
	coalesce  bool
	jsonSize  int
	textBytes int
}

func newLogChunkBatch(budget *LogBudgetHook, coalesce bool) logChunkBatch {
	base := 0
	if budget != nil {
		base = budget.BaseBytes
	}
	return logChunkBatch{chunks: []DecodedLogChunk{}, coalesce: coalesce, jsonSize: base}
}

func (b *logChunkBatch) measure(chunk DecodedLogChunk) (int, bool, error) {
	if b.coalesce && len(chunk.Raw) == 0 && chunk.Text == "" {
		return 0, false, nil
	}
	if b.coalesce && len(chunk.Raw) == 0 && len(b.chunks) > 0 {
		last := b.chunks[len(b.chunks)-1]
		if len(last.Raw) == 0 && !last.Final && last.Step == chunk.Step && last.Stream == chunk.Stream {
			encoded, err := json.Marshal(chunk.Text)
			return len(encoded) - 2, true, err
		}
	}
	encoded, err := json.Marshal(chunk)
	size := len(encoded)
	if len(b.chunks) > 0 {
		size++
	}
	return size, false, err
}

func (b *logChunkBatch) addText(chunk DecodedLogChunk, jsonDelta int, join bool) {
	if b.coalesce && chunk.Text == "" {
		return
	}
	if !join {
		b.flushTail()
		b.tail.Reset()
		b.chunks = append(b.chunks, chunk)
	}
	b.tail.WriteString(chunk.Text)
	b.jsonSize += jsonDelta
	b.textBytes += len(chunk.Text)
}

func (b *logChunkBatch) addRaw(chunk DecodedLogChunk, jsonDelta int) {
	b.flushTail()
	b.tail.Reset()
	b.chunks = append(b.chunks, chunk)
	b.jsonSize += jsonDelta
	b.textBytes += len(chunk.Raw)
}

func (b *logChunkBatch) flushTail() {
	if n := len(b.chunks); n > 0 && len(b.chunks[n-1].Raw) == 0 {
		b.chunks[n-1].Text = b.tail.String()
	}
}

func (b *logChunkBatch) finish() []DecodedLogChunk {
	b.flushTail()
	return b.chunks
}
