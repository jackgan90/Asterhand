//go:build !windows

package workspace

import (
	"context"
	"encoding/json"
)

func runPDFWorker(context.Context, pdfRuntime, pdfOptions, []byte) (json.RawMessage, error) {
	return nil, fail("pdf_runtime_unavailable")
}
