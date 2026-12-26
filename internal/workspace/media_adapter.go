package workspace

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/workspace/media"
)

const (
	readImageTool = media.ReadImageTool
	readPDFTool   = media.ReadPDFTool
)

func (s *Service) ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pdf = media.NewPDFRuntime(nodePath, workerScript, clawpdfPath)
}

func (s *Service) NativeReadMedia(ctx context.Context, req bridgeRequest) (mediaReadResult, error) {
	if req.Kind != "image" {
		return mediaReadResult{}, fail("invalid_request")
	}
	ctx, c, access, _, err := s.enterMediaCall(ctx, req, readImageTool)
	if err != nil {
		return mediaReadResult{}, err
	}
	defer s.closeCancellableCall(c.entry)
	return s.readMedia(ctx, c, access, MaxImageBytes)
}

func (s *Service) NativeReadPDF(ctx context.Context, req bridgeRequest) (json.RawMessage, error) {
	if (req.Kind != "" && req.Kind != "pdf") || !media.PDFOptionsValid(req.PDFOptions) {
		return nil, fail("invalid_request")
	}
	ctx, c, access, runtime, err := s.enterMediaCall(ctx, req, readPDFTool)
	if err != nil {
		return nil, err
	}
	defer s.closeCancellableCall(c.entry)
	if runtime.Run == nil && runtime.Node == "" {
		return nil, fail("pdf_runtime_unavailable")
	}
	input, err := s.readMedia(ctx, c, access, MaxPDFBytes)
	if err != nil {
		return nil, err
	}
	return media.RunPDF(ctx, runtime, req.PDFOptions, input.Data)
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
	if err := media.ContextError(ctx); err != nil {
		return nil, nil, readAccess{}, pdfRuntime{}, err
	}
	if e.phase != PhaseRunning {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("invalid_call")
	}
	if !slices.ContainsFunc(e.plan.ReadTargets, func(t ReadTarget) bool { return t.matches(target.Root, target.Key) }) {
		return nil, nil, readAccess{}, pdfRuntime{}, fail("undeclared_target")
	}
	runtime := s.pdf
	runtime.Run = s.runPDF
	if tool == readPDFTool {
		if e.pdfExecuted {
			return nil, nil, readAccess{}, pdfRuntime{}, fail("duplicate_execution")
		}
		ctx, e.cancelFn = context.WithTimeout(ctx, media.PDFTimeout)
		e.pdfExecuted = true
	}
	e.inflight++
	return ctx, c, readAccess{ReadTarget: target, homeRoot: home}, runtime, nil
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
	data, err := media.ReadReserved(f, min(fileLimit, size))
	if err != nil {
		return result, err
	}
	if err := s.mediaReadError(ctx, c.entry); err != nil {
		return result, err
	}
	mime := media.DetectMIME(data, c.entry.plan.PDF)
	if mime == "" {
		return result, fail("unsupported_media_type")
	}
	return mediaReadResult{Data: data, MIMEType: mime}, nil
}

func (s *Service) mediaReadError(ctx context.Context, e *schedEntry) error {
	if err := media.ContextError(ctx); err != nil {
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
