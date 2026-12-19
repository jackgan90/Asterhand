package executor

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

// These choices are specific to the pinned chat.send and its hydration policy.
// Leave headroom under the inline threshold and keep the total below 4 MiB.
type clawAttachment struct {
	Mime    string `json:"mimeType"`
	Name    string `json:"fileName"`
	Content []byte `json:"content"`
}

func clawImages(ctx context.Context, sub conversation.Submission) ([]clawAttachment, error) {
	if len(sub.Images) == 0 {
		return nil, nil
	}
	side := map[string]int{"low": 1024, "high": 2048}[sub.Quality]
	if side == 0 {
		side = 1600
	}
	capBytes := min(1900000, (4<<20)/len(sub.Images))
	var out []clawAttachment
	for i, src := range sub.Images {
		err := src.Decode(ctx, func(im image.Image) error {
			for size := side; size >= 256; size = size * 3 / 4 {
				if err := ctx.Err(); err != nil {
					return err
				}
				resized := chatmedia.Resize(im, size)
				if src.Image.Format == "jpeg" {
					var buf bytes.Buffer
					if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 90}); err != nil {
						return err
					}
					if buf.Len() <= capBytes {
						out = append(out, clawAttachment{"image/jpeg", fmt.Sprintf("image-%d.jpg", i+1), buf.Bytes()})
						return nil
					}
				} else {
					data, err := chatmedia.PNG(resized)
					if err != nil {
						return err
					}
					if len(data) <= capBytes {
						out = append(out, clawAttachment{"image/png", fmt.Sprintf("image-%d.png", i+1), data})
						return nil
					}
				}
			}
			return conversation.FailKey("rejected", "err.chatimage.limit")
		})
		if err != nil {
			return nil, conversation.FailKey("rejected", "err.chatimage.invalid")
		}
	}
	return out, nil
}

var clawImageID = regexp.MustCompile("^remote_([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$")

func (r *ConversationRuntime) ReadImage(ctx context.Context, b conversation.Binding, id string) ([]byte, error) {
	match := clawImageID.FindStringSubmatch(id)
	if match == nil || !conversation.ValidID(b.Key) {
		return nil, conversation.FailKey("invalid_image", "err.chatimage.invalid")
	}
	p, err := r.ensureFor(ctx, b, startForRecovery)
	if err != nil {
		return nil, err
	}
	return p.readImage(ctx, b, match[1])
}

func (p *chatProcess) readImage(ctx context.Context, b conversation.Binding, artifact string) ([]byte, error) {
	session, err := openClawMediaSession(b.Role, b.Key)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/api/chat/media/outgoing/%s/%s/full", p.mediaPort, url.QueryEscape(session), artifact)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.mediaToken)
	req.Header.Set("x-openclaw-scopes", "operator.read")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > chatmedia.MaxBytes {
		return nil, conversation.FailKey("invalid_image", "err.chatimage.invalid")
	}
	return io.ReadAll(io.LimitReader(resp.Body, chatmedia.MaxBytes+1))
}
