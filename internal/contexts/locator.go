package contexts

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// Extract resolves, validates, reads, redacts, and budgets a verified host
// conversation into a FrozenSnapshot strictly within req.MaxBytes.
func Extract(ctx context.Context, req ExtractRequest) (FrozenSnapshot, error) {
	if !platformSupportsContextSource() {
		return FrozenSnapshot{}, fail("unsupported_context_source", "Context source extraction is unsupported on this platform")
	}
	if err := ctx.Err(); err != nil {
		return FrozenSnapshot{}, err
	}
	source := strings.TrimSpace(req.SourceHarness)
	sid := strings.TrimSpace(req.SessionID)
	if source == "" || sid == "" {
		return FrozenSnapshot{}, fail("source_session_unverified", "Source harness and verified session ID are required")
	}
	if !isSafeSessionToken(sid) {
		return FrozenSnapshot{}, fail("source_session_unverified", "Invalid source session identifier")
	}
	wsRoot := strings.TrimSpace(req.WorkspaceRoot)
	if wsRoot == "" {
		return FrozenSnapshot{}, fail("invalid_parameters", "Workspace root is required")
	}
	home := strings.TrimSpace(req.UserHome)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return FrozenSnapshot{}, fail("source_session_unverified", "Unable to resolve user home directory")
		}
	}
	nowFn := req.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var (
		raw RawConversation
		err error
	)
	switch source {
	case harnesses.HarnessCodex:
		raw, err = readCodexConversation(ctx, home, sid, req.TurnID, req.CallID, wsRoot, nowFn)
	case harnesses.HarnessClaudeCode:
		raw, err = readClaudeConversation(ctx, home, sid, req.CallID, wsRoot, nowFn)
	case harnesses.HarnessAntigravity:
		raw, err = readAntigravityConversation(ctx, home, sid, req.CallID, wsRoot, nowFn)
	default:
		return FrozenSnapshot{}, fail("unsupported_context_source", "Source harness does not support context extraction")
	}
	if err != nil {
		return FrozenSnapshot{}, err
	}
	return FreezeConversationContext(ctx, raw, req.MaxBytes)
}

func isSafeSessionToken(s string) bool {
	if len(s) == 0 || len(s) > 128 || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

type budgetReader struct {
	r         io.Reader
	remaining int64
	readBytes int64
}

func (b *budgetReader) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	b.readBytes += int64(n)
	b.remaining -= int64(n)
	return n, err
}

// readJSONLLines streams lines up to maxLineBytes with total cap maxTotalBytes.
// The underlying io.Reader is wrapped in a strict budgetReader capped at
// maxTotalBytes+1 (1 explicit probe byte to distinguish exact fit from overflow)
// so bufio pre-reads can never pull unbounded bytes past the 64 MiB ceiling.
// Returns the actual raw bytes read from r. When allowPartialTail is false, a
// non-newline-terminated trailing record returns source_lineage_incomplete.
type jsonlLineHookKey struct{}

func withTestAfterJSONLLine(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, jsonlLineHookKey{}, fn)
}

func readJSONLLines(ctx context.Context, r io.Reader, maxLineBytes, maxTotalBytes int64, allowPartialTail bool, fn func(line []byte, startOffset, endOffset int64) error) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if maxTotalBytes <= 0 {
		var probe [1]byte
		n, rErr := r.Read(probe[:])
		if cErr := ctx.Err(); cErr != nil {
			return int64(n), cErr
		}
		if n > 0 {
			return int64(n), fail("source_lineage_incomplete", "Source session exceeds 64 MiB read budget")
		}
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			return 0, rErr
		}
		return 0, nil
	}
	brSrc := &budgetReader{r: r, remaining: maxTotalBytes + 1}
	bufSize := 64 * 1024
	if maxTotalBytes+1 < int64(bufSize) {
		bufSize = int(maxTotalBytes + 1)
	}
	br := bufio.NewReaderSize(brSrc, bufSize)
	var offset int64
	for {
		if err := ctx.Err(); err != nil {
			return brSrc.readBytes, err
		}
		rem := maxTotalBytes - offset
		if rem <= 0 {
			_, pErr := br.Peek(1)
			if cErr := ctx.Err(); cErr != nil {
				return brSrc.readBytes, cErr
			}
			if errors.Is(pErr, io.EOF) {
				return brSrc.readBytes, nil
			}
			return brSrc.readBytes, fail("source_lineage_incomplete", "Source session exceeds 64 MiB read budget")
		}
		line, complete, err := readBoundedLine(br, maxLineBytes, rem)
		if cErr := ctx.Err(); cErr != nil {
			return brSrc.readBytes, cErr
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return brSrc.readBytes, err
		}
		n := int64(len(line))
		if n == 0 && errors.Is(err, io.EOF) {
			return brSrc.readBytes, nil
		}
		start := offset
		offset += n
		if offset > maxTotalBytes {
			return brSrc.readBytes, fail("source_lineage_incomplete", "Source session exceeds 64 MiB read budget")
		}
		if !complete {
			if allowPartialTail {
				return brSrc.readBytes, nil
			}
			return brSrc.readBytes, fail("source_lineage_incomplete", "Ancestor session segment ended mid-record")
		}
		trimmed := trimLineEnding(line)
		if len(trimmed) > 0 {
			cbErr := fn(trimmed, start, offset)
			if hook, ok := ctx.Value(jsonlLineHookKey{}).(func()); ok && hook != nil {
				hook()
			}
			if cbErr != nil {
				return brSrc.readBytes, cbErr
			}
		}
		if errors.Is(err, io.EOF) {
			if cErr := ctx.Err(); cErr != nil {
				return brSrc.readBytes, cErr
			}
			return brSrc.readBytes, nil
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxLineBytes, maxTotalRem int64) ([]byte, bool, error) {
	var out []byte
	for {
		chunk, err := br.ReadSlice('\n')
		nextLen := int64(len(out) + len(chunk))
		if nextLen > maxTotalRem {
			return nil, false, fail("source_lineage_incomplete", "Source session exceeds 64 MiB read budget")
		}
		if nextLen > maxLineBytes {
			return nil, false, fail("source_lineage_incomplete", "Source session record exceeds 32 MiB line limit")
		}
		out = append(out, chunk...)
		if err == nil {
			return out, true, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			complete := len(out) > 0 && out[len(out)-1] == '\n'
			return out, complete, io.EOF
		}
		return nil, false, err
	}
}

func trimLineEnding(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

type pinnedDirEntry struct {
	name  string
	isDir bool
}

func (e pinnedDirEntry) Name() string { return e.name }
func (e pinnedDirEntry) IsDir() bool  { return e.isDir }

func safeReadDirNames(dirPath string) ([]pinnedDirEntry, error) {
	return readPinnedDirEntries(dirPath)
}

func cleanFileURIPath(rawURI string) (string, bool) {
	s := strings.TrimSpace(rawURI)
	if s == "" {
		return "", false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "file:///") {
		rest := s[len("file:///"):]
		rest = unescapeFileURI(rest)
		rest = filepath.FromSlash(rest)
		return filepath.Clean(rest), true
	}
	if strings.HasPrefix(lower, "file://") {
		return "", false
	}
	if filepath.IsAbs(s) {
		return filepath.Clean(s), true
	}
	return "", false
}

func unescapeFileURI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok1 := hexVal(s[i+1]); ok1 {
				if lo, ok2 := hexVal(s[i+2]); ok2 {
					b.WriteByte((hi << 4) | lo)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}
