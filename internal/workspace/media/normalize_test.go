package media

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func TestMediaNormalizationVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "media-normalize-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name  string          `json:"name"`
		Tool  string          `json:"tool"`
		Args  json.RawMessage `json:"args"`
		PDF   *PDFArgs        `json:"pdf"`
		Image *ImageArgs      `json:"image"`
		Error string          `json:"error"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			switch v.Tool {
			case ReadPDFTool:
				got, err := NormalizePDFArgs(v.Args, path.Clean)
				if v.Error != "" {
					if contract.Code(err) != v.Error {
						t.Fatalf("NormalizePDFArgs error=%v, want %s", err, v.Error)
					}
					return
				}
				if err != nil {
					t.Fatalf("NormalizePDFArgs unexpected error: %v", err)
				}
				if !reflect.DeepEqual(got, *v.PDF) {
					t.Fatalf("got=%+v, want=%+v", got, *v.PDF)
				}
				// Verify bridge PDFOptions validation accepts the normalized options.
				opts := contract.PDFOptions{
					Pages: got.Pages, MaxPages: got.MaxPages, PagesTruncated: got.PagesTruncated,
					Mode: got.Mode, MaxChars: got.MaxChars,
				}
				if !PDFOptionsValid(opts) {
					t.Fatalf("normalized PDFOptions failed PDFOptionsValid: %+v", opts)
				}
			case ReadImageTool:
				got, err := NormalizeImageArgs(v.Args, path.Clean)
				if v.Error != "" {
					if contract.Code(err) != v.Error {
						t.Fatalf("NormalizeImageArgs error=%v, want %s", err, v.Error)
					}
					return
				}
				if err != nil {
					t.Fatalf("NormalizeImageArgs unexpected error: %v", err)
				}
				if !reflect.DeepEqual(got, *v.Image) {
					t.Fatalf("got=%+v, want=%+v", got, *v.Image)
				}
			default:
				t.Fatalf("unknown tool %q", v.Tool)
			}
		})
	}
}
