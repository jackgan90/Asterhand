package executor

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSDWebUI(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("unexpected request")
			return
		}
		var args map[string]any
		if json.NewDecoder(r.Body).Decode(&args) != nil || args["batch_size"] != float64(1) || args["save_images"] != false {
			t.Error("request")
		}
		switch args["prompt"] {
		case "one":
			json.NewEncoder(w).Encode(map[string][]string{"images": {base64.StdEncoding.EncodeToString(b.Bytes())}})
		case "redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "bad":
			w.Write([]byte(`{"images":["abcd"]}`))
		default:
			t.Error("unknown prompt")
		}
	}))
	defer ts.Close()
	g := LocalSDWebUI()
	g.endpoint = ts.URL
	if d, e := g.GeneratePNG(t.Context(), "one"); e != nil || !bytes.Equal(d, b.Bytes()) {
		t.Fatal(e)
	}
	for _, p := range []string{"redirect", "bad"} {
		if _, e := g.GeneratePNG(t.Context(), p); e == nil {
			t.Fatal(p)
		}
	}
}
