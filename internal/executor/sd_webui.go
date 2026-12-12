package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"time"
)

type sdWebUI struct{ endpoint string }

// LocalSDWebUI targets the user's existing API server only. No prompts are
// forwarded via the system proxy or a redirect. Saving is handled by the node.
func LocalSDWebUI() sdWebUI { return sdWebUI{"http://127.0.0.1:7860/sdapi/v1/txt2img"} }

func (g sdWebUI) GeneratePNG(ctx context.Context, prompt string) ([]byte, error) {
	invalid := errors.New("image generation failed")
	body, _ := json.Marshal(map[string]any{"prompt": prompt, "steps": 20, "n_iter": 1, "batch_size": 1, "send_images": true, "save_images": false, "do_not_save_samples": true, "do_not_save_grid": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, invalid
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 80 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, invalid
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, invalid
	}
	const maxBody = 24 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	var result struct {
		Images []string `json:"images"`
	}
	if err != nil || len(data) > maxBody || json.Unmarshal(data, &result) != nil || len(result.Images) != 1 {
		return nil, invalid
	}
	raw, err := base64.StdEncoding.DecodeString(result.Images[0])
	if err != nil {
		return nil, invalid
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (kind != "png" && kind != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, invalid
	}
	im, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, invalid
	}
	var out bytes.Buffer
	if png.Encode(&out, im) != nil {
		return nil, invalid
	}
	return out.Bytes(), nil
}
