package media

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const (
	PDFTimeout            = 25 * time.Second
	maxPDFOutputBytes     = 16 << 20
	maxPDFDiagnosticBytes = 16 << 10
)

type PDFRunner func(context.Context, PDFRuntime, contract.PDFOptions, []byte) (json.RawMessage, error)

type PDFRuntime struct {
	Node       string
	Worker     string
	ClawpdfURL string
	Run        PDFRunner
}

func NewPDFRuntime(nodePath, workerScript, clawpdfPath string) PDFRuntime {
	if !filepath.IsAbs(nodePath) || !filepath.IsAbs(workerScript) || !filepath.IsAbs(clawpdfPath) {
		return PDFRuntime{}
	}
	path := filepath.ToSlash(clawpdfPath)
	if filepath.VolumeName(clawpdfPath) != "" {
		path = "/" + path
	}
	return PDFRuntime{
		Node:       nodePath,
		Worker:     workerScript,
		ClawpdfURL: (&url.URL{Scheme: "file", Path: path}).String(),
	}
}

func RunPDF(ctx context.Context, runtime PDFRuntime, options contract.PDFOptions, input []byte) (json.RawMessage, error) {
	run := runtime.Run
	if run == nil {
		if runtime.Node == "" {
			return nil, contract.Fail("pdf_runtime_unavailable")
		}
		run = RunPDFWorker
	}
	output, err := run(ctx, runtime, options, input)
	if ctxErr := ContextError(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	return output, err
}
