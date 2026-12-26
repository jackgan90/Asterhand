// Command asterhand-media-decoder runs a short-lived isolated subprocess that
// executes one bounded JSON texture decode request from stdin and writes one
// JSON response to stdout.
package main

import (
	"encoding/json"
	"io"
	"os"

	"github.com/jackgan90/Asterhand/internal/mediadecoder"
)

func run(stdin io.Reader, stdout io.Writer) (code int) {
	write := func(resp mediadecoder.Response) {
		_ = json.NewEncoder(stdout).Encode(resp)
	}
	defer func() {
		if r := recover(); r != nil {
			write(mediadecoder.Response{
				OK:        false,
				ErrorCode: mediadecoder.CodeInvalidImage,
				Error:     "decoder panic",
			})
			code = 1
		}
	}()

	dec := json.NewDecoder(io.LimitReader(stdin, mediadecoder.MaxRequestBytes+1))
	dec.DisallowUnknownFields()
	var req mediadecoder.Request
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		write(mediadecoder.Response{
			OK:        false,
			ErrorCode: mediadecoder.CodeInvalidImage,
			Error:     "invalid request",
		})
		return 2
	}
	write(mediadecoder.Execute(req))
	return 0
}

func main() {
	os.Exit(run(os.Stdin, os.Stdout))
}
