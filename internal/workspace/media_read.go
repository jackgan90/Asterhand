package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
)

const (
	readImageTool = "read_image"
	readPDFTool   = "read_pdf"
)

type mediaReadResult struct {
	Data     []byte `json:"data"`
	MIMEType string `json:"mime_type"`
}

func (s *Service) NativeReadMedia(ctx context.Context, req bridgeRequest) (mediaReadResult, error) {
	if req.Kind != "image" {
		return mediaReadResult{}, fail("invalid_request")
	}
	ctx, c, access, _, err := s.enterMediaCall(ctx, req, readImageTool)
	if err != nil {
		return mediaReadResult{}, err
	}
	defer s.closeCancellableRead(c.entry)
	return s.readMedia(ctx, c, access, MaxImageBytes)
}

func (s *Service) enterMediaCall(ctx context.Context, req bridgeRequest, tool string) (context.Context, *call, readAccess, pdfRuntime, error) {
	s.mu.Lock()
	home := s.homeRoot
	s.mu.Unlock()
	target, err := resolveReadTarget(s.root, home, req.Path, false)
	if err != nil {
		return nil, nil, readAccess{}, pdfRuntime{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if s.turn == "" || req.Run != s.turn || !strings.EqualFold(req.Conversation, s.scope.Conversation) {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("invalid_turn")
	}
	if !s.enabled || !platformSupported() || s.scope.Policy != s.policy || s.blocked {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("not_authorized")
	}
	c := s.callsByID[req.ID]
	if c == nil || c.op.Scope != s.scope || c.op.Tool != tool {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("invalid_call")
	}
	e := c.entry
	if s.turnCancelled || e.admissionClosed {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("cancelled")
	}
	if err := mediaContextError(ctx); err != nil {
		return nil, nil, readAccess{}, pdfRuntime{}, err
	}
	if e.phase != PhaseRunning {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("invalid_call")
	}
	if !slices.ContainsFunc(e.plan.ReadTargets, func(t ReadTarget) bool { return t.matches(target.Root, target.Key) }) {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("undeclared_target")
	}
	runtime := s.pdf
	runtime.run = s.runPDF
	if tool == readPDFTool {
		if e.pdfExecuted {
			return nil, nil, readAccess{}, pdfRuntime{}, fail("duplicate_execution")
		}
		ctx, e.cancelFn = context.WithTimeout(ctx, pdfTimeout)
		e.pdfExecuted = true
	}
	e.inflight++
	return ctx, c, readAccess{ReadTarget: target, homeRoot: home}, runtime, nil
}

func mediaContextError(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return fail("timeout")
	case context.Canceled:
		return fail("cancelled")
	default:
		return nil
	}
}

func (s *Service) openMediaFile(access readAccess) (*os.File, func(), error) {
	if access.Root == HostReadRoot {
		f, err := openHostReadFile(s.root, access.homeRoot, access.Abs, access.Key, "")
		if err != nil {
			return nil, nil, err
		}
		return f, func() { f.Close() }, nil
	}
	h, err := hold(s.root, access.Rel, false, false)
	if err != nil {
		return nil, nil, err
	}
	if h.file == nil {
		h.close()
		return nil, nil, fail("not_found")
	}
	return h.file, h.close, nil
}

func (s *Service) readMedia(ctx context.Context, c *call, access readAccess, fileLimit int64) (result mediaReadResult, err error) {
	f, closeFile, err := s.openMediaFile(access)
	if err != nil {
		return result, err
	}
	defer closeFile()
	info, err := f.Stat()
	if err != nil {
		return result, err
	}
	if access.Root == DefaultRoot && !info.Mode().IsRegular() {
		return result, fail("not_file")
	}
	size := info.Size()
	if size > fileLimit {
		return result, fail("file_too_large")
	}
	key := access.Root + "/" + access.Key
	if err := c.reserveMediaRead(key, size); err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			c.mu.Lock()
			c.mediaReadBytes -= size
			delete(c.mediaReadSeen, key)
			c.mu.Unlock()
		}
	}()
	s.recordTrace(c.entry.id, c.entry.tool, "io_enter", EffectRead, access.Root, access.Key, "S")
	defer s.recordTrace(c.entry.id, c.entry.tool, "io_exit", EffectRead, access.Root, access.Key, "")
	s.fireIOHook(c.entry.id, c.entry.tool, EffectRead, access.path())
	if err := s.mediaReadError(ctx, c.entry); err != nil {
		return result, err
	}
	data, err := readReservedMedia(f, min(fileLimit, size))
	if err != nil {
		return result, err
	}
	if err := s.mediaReadError(ctx, c.entry); err != nil {
		return result, err
	}
	mime := mediaMIME(data, c.entry.plan.PDF)
	if mime == "" {
		return result, fail("unsupported_media_type")
	}
	return mediaReadResult{Data: data, MIMEType: mime}, nil
}

func (s *Service) mediaReadError(ctx context.Context, e *schedEntry) error {
	if err := mediaContextError(ctx); err != nil {
		return err
	}
	if e.isAdmissionClosed(s.sched) {
		return fail("cancelled")
	}
	return nil
}

func (c *call) reserveMediaRead(key string, size int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mediaReadSeen[key] {
		return fail("duplicate_read")
	}
	if c.mediaReadBytes+size > MaxMediaBatchBytes {
		return fail("batch_limit")
	}
	if c.mediaReadSeen == nil {
		c.mediaReadSeen = make(map[string]bool)
	}
	c.mediaReadSeen[key] = true
	c.mediaReadBytes += size
	return nil
}

func readReservedMedia(r io.Reader, readCap int64) ([]byte, error) {
	data := make([]byte, readCap)
	n, err := io.ReadFull(r, data)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return data[:n], nil
		}
		return nil, err
	}
	var probe [1]byte
	if n, err := io.ReadFull(r, probe[:]); n > 0 {
		return nil, fail("file_too_large")
	} else if err != io.EOF {
		return nil, err
	}
	return data, nil
}

func mediaMIME(data []byte, pdf bool) string {
	if pdf {
		if bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-")) {
			return "application/pdf"
		}
		return ""
	}
	switch mime := http.DetectContentType(data); mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
		return mime
	default:
		return ""
	}
}
