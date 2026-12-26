package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type ReadResult struct {
	Data     []byte `json:"data"`
	MIMEType string `json:"mime_type"`
}

func ContextError(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return contract.Fail("timeout")
	case context.Canceled:
		return contract.Fail("cancelled")
	default:
		return nil
	}
}

func ReadReserved(r io.Reader, readCap int64) ([]byte, error) {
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
		return nil, contract.Fail("file_too_large")
	} else if err != io.EOF {
		return nil, err
	}
	return data, nil
}

func DetectMIME(data []byte, pdf bool) string {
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
