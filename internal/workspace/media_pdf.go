package workspace

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"time"
)

const (
	pdfTimeout            = 25 * time.Second
	maxPDFOutputBytes     = 16 << 20
	maxPDFDiagnosticBytes = 16 << 10
)

type pdfOptions struct {
	Pages          []int  `json:"pages"`
	MaxPages       int    `json:"max_pages"`
	PagesTruncated bool   `json:"pages_truncated"`
	Mode           string `json:"mode"`
	MaxChars       int    `json:"max_chars"`
	ModelHasVision bool   `json:"model_has_vision"`
}

func (o pdfOptions) valid() bool {
	if o.MaxPages < 1 || o.MaxPages > 20 || len(o.Pages) > o.MaxPages ||
		o.MaxChars < 500 || o.MaxChars > 40000 ||
		!slices.Contains([]string{"auto", "text", "images"}, o.Mode) {
		return false
	}
	seen := make(map[int]bool, len(o.Pages))
	for _, page := range o.Pages {
		if page < 1 || page > 100000 || seen[page] {
			return false
		}
		seen[page] = true
	}
	return true
}

type pdfRunner func(context.Context, pdfRuntime, pdfOptions, []byte) (json.RawMessage, error)

type pdfRuntime struct {
	node, worker, clawpdfURL string
	run                      pdfRunner
}

func (s *Service) ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pdf = pdfRuntime{}
	if filepath.IsAbs(nodePath) && filepath.IsAbs(workerScript) && filepath.IsAbs(clawpdfPath) {
		path := filepath.ToSlash(clawpdfPath)
		if filepath.VolumeName(clawpdfPath) != "" {
			path = "/" + path
		}
		s.pdf = pdfRuntime{node: nodePath, worker: workerScript, clawpdfURL: (&url.URL{Scheme: "file", Path: path}).String()}
	}
}

func (s *Service) NativeReadPDF(ctx context.Context, req bridgeRequest) (json.RawMessage, error) {
	if (req.Kind != "" && req.Kind != "pdf") || !req.PDFOptions.valid() {
		return nil, fail("invalid_request")
	}
	ctx, c, access, runtime, err := s.enterMediaCall(ctx, req, readPDFTool)
	if err != nil {
		return nil, err
	}
	defer s.closeCancellableRead(c.entry)
	run := runtime.run
	if run == nil {
		if runtime.node == "" {
			return nil, fail("pdf_runtime_unavailable")
		}
		run = runPDFWorker
	}
	input, err := s.readMedia(ctx, c, access, MaxPDFBytes)
	if err != nil {
		return nil, err
	}
	output, err := run(ctx, runtime, req.PDFOptions, input.Data)
	if ctxErr := mediaContextError(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	return output, err
}
