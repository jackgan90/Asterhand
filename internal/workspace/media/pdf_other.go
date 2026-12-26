//go:build !windows

package media

import (
	"context"
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func RunPDFWorker(context.Context, PDFRuntime, contract.PDFOptions, []byte) (json.RawMessage, error) {
	return nil, contract.Fail("pdf_runtime_unavailable")
}
