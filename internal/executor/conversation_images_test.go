package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func testInputImage(c color.NRGBA) conversation.InputImage {
	return conversation.InputImage{Image: conversation.Image{Format: "png"}, Decode: func(ctx context.Context, fn conversation.PixelConsumer) error {
		im := image.NewNRGBA(image.Rect(0, 0, 1254, 10))
		im.SetNRGBA(1, 1, c)
		return fn(im)
	}}
}

func TestClawImageEncoding(t *testing.T) {
	for quality, side := range map[string]int{"low": 1024, "auto": 1254, "high": 1254} {
		pixel := color.NRGBA{12, 23, 34, 45}
		images, err := clawImages(t.Context(), conversation.Submission{Images: []conversation.InputImage{testInputImage(pixel)}, Quality: quality})
		if err != nil || len(images) != 1 || images[0].Mime != "image/png" {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(images[0].Content))
		if err != nil || im.Bounds().Dx() != side {
			t.Fatal(err, quality)
		}
		if quality != "low" && color.NRGBAModel.Convert(im.At(1, 1)) != pixel {
			t.Fatal("alpha changed")
		}
	}
}

func noisyInput(seed uint64) conversation.InputImage {
	return conversation.InputImage{Image: conversation.Image{Format: "png"}, Decode: func(_ context.Context, fn conversation.PixelConsumer) error {
		im := image.NewNRGBA(image.Rect(0, 0, 500, 500))
		gen := rand.NewPCG(1, seed)
		for i := range im.Pix {
			im.Pix[i] = byte(gen.Uint64())
		}
		return fn(im)
	}}
}

func TestNativeImageExchange(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires locked native runtime")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	root := t.TempDir()
	images, err := clawImages(t.Context(), conversation.Submission{Images: []conversation.InputImage{
		testInputImage(color.NRGBA{R: 111, A: 123}), noisyInput(1), noisyInput(2), noisyInput(3)}})
	if err != nil {
		t.Fatal(err)
	}
	var received atomic.Bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request mediaModelRequest
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("model request invalid")
			return
		}
		for _, m := range request.Messages {
			if m.Role != "user" || !bytes.Contains(m.Content, []byte(`"image_url"`)) {
				continue
			}
			body := m.Content
			for _, img := range images {
				encoded := []byte(base64.StdEncoding.EncodeToString(img.Content))
				index := bytes.Index(body, encoded)
				if index < 0 {
					t.Errorf("missing or reordered image %s, request bytes %d", img.Name, len(m.Content))
					return
				}
				body = body[index+len(encoded):]
			}
			received.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, delta := range []any{map[string]string{"role": "assistant", "content": "MEDIA:./result.png"}, map[string]string{}} {
			var finish any
			if i > 0 {
				finish = "stop"
			}
			data, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "model": "chat", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	binding := conversation.Binding{Runtime: "openclaw", Generation: chatBindingID(), Key: model.ID()}
	run := model.ID()
	for pass := 0; pass < 2; pass++ {
		p := startChatModel(t, root, node, entry, mock.URL, true, true)
		defer p.close()
		if pass == 0 {
			if err = os.WriteFile(filepath.Join(root, "workspace", "result.png"), images[0].Content, 0600); err != nil {
				t.Fatal(err)
			}
			if err = p.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
				t.Fatal(err)
			}
			started := time.Now().UnixMilli()
			if err = p.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Attachments: images}, &conversation.Receipt{}); err != nil {
				t.Fatal(err)
			}
			if obs := waitNativeTurn(t, ctx, p, binding, run, started); obs.Run != "completed" || !received.Load() {
				t.Fatal(obs, received.Load())
			}
		}
		var page conversation.Page
		for attempt := 0; attempt < 20; attempt++ {
			page = conversation.Page{}
			if err = p.call(ctx, chatCommand{Action: "history", Binding: binding}, &page); err != nil {
				t.Fatal(err)
			}
			if len(page.Messages) >= 2 && page.Messages[1].Blocks[0].Image != nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if len(page.Messages) != 2 || len(page.Messages[0].Blocks) != len(images) || page.Messages[0].Turn != run || page.Messages[0].Blocks[0].Type != "image" {
			t.Fatalf("missing input %+v", page)
		}
		out := page.Messages[1].Blocks[0].Image
		if out == nil {
			t.Fatalf("missing output %+v", page)
		}
		body, err := p.readImage(ctx, binding.Key, strings.TrimPrefix(out.ID, "remote_"))
		if err != nil || !bytes.Equal(body, images[0].Content) {
			t.Fatal("original differs", err)
		}
		if err = p.close(); err != nil {
			t.Fatal(err)
		}
	}
}
