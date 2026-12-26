//go:build windows

package quickinput

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	screenrec "github.com/jackgan90/Asterhand/internal/recording"
)

type pickerTransport struct {
	content, file, topic string
	sends                int
}

func (f *pickerTransport) Call(_ context.Context, request wire.Request) (wire.Response, error) {
	resp := wire.Response{Target: request.Target}
	if err := request.Validate(); err != nil {
		return resp, err
	}
	switch request.Action {
	case "file_upload":
		raw, err := base64.StdEncoding.DecodeString(request.Transfer.Data)
		if err != nil || string(raw) != f.content || !strings.HasSuffix(request.Transfer.Name, ".mp4") {
			return resp, wire.FailKey("invalid_file", "err.chatfile.invalid")
		}
		resp.Media = &wire.ImageResult{ID: f.file, Next: len(raw), Done: true, Image: &wire.Image{Kind: "file", ID: f.file, Size: len(raw)}}
	case "select":
		resp.Conversation = &wire.Conversation{ID: f.topic, Target: request.Target}
	case "enqueue":
		if request.Text != "说明" || request.Conversation != f.topic || len(request.ImageIDs) != 1 || request.ImageIDs[0] != f.file {
			return resp, wire.FailKey("invalid_request", "err.conv.wire.invalid_ids")
		}
		f.sends++
		resp.Turn = &wire.Turn{Delivery: "queued", Operation: request.Operation, Conversation: request.Conversation}
	default:
		return resp, wire.FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	return resp, nil
}

func TestRecordingPickerDispatchesOnce(t *testing.T) {
	peer := func() *remoteSurface {
		return &remoteSurface{process: &pipeHost{}, out: make(chan hostipc.Message, 12), done: make(chan struct{})}
	}
	input, host := peer(), peer()
	c := &Controller{surface: input, home: t.TempDir()}
	c.status.Surface = "ready"
	transport := &pickerTransport{content: "test\x00fixture", file: "file_" + model.ID(), topic: model.ID()}
	c.SetConversationClient(transport)
	defer c.chat.close()
	take := "take-712"
	dir := filepath.Join(c.home, screenrec.CacheDir, take)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "recording.mp4"), []byte(transport.content), 0600); err != nil {
		t.Fatal(err)
	}
	id, token := model.ID(), model.ID()
	a := &captureRequest{begin: capturePacket{Op: "start", ID: id}, recording: true, origin: input}
	router := &captureRouter{controller: c, host: host, pending: a}
	router.fromCapture(capturePacket{Op: "record_offer", ID: id, Token: token, Take: take, Format: "mp4", Total: len(transport.content)})
	router.fromInput(input, capturePacket{Op: "record_ready", ID: id, Token: token})
	choice := capturePacket{Op: "record_send", ID: id, Token: token, NodeID: model.ID(), RoleID: "default", ConversationID: transport.topic, Text: "说明"}
	router.fromInput(input, choice)
	router.fromInput(input, choice)
	if a.picker == nil || a.picker.done == nil {
		t.Fatal("no pending send")
	}
	select {
	case result := <-a.picker.done:
		if result.code != "" || result.conversation != transport.topic {
			t.Fatal(result)
		}
		router.finishRecordingPicker(result)
	case <-time.After(5 * time.Second):
		t.Fatal("no receipt")
	}
	router.fromInput(input, choice)
	if transport.sends != 1 || len(input.out) != 4 || len(host.out) != 1 {
		t.Fatal("unexpected dispatch", transport.sends, len(input.out), len(host.out))
	}
	for _, op := range []string{"reveal", "record_offer", "record_progress", "record_result"} {
		p := (<-input.out).Capture
		if p.Op != op || !p.Valid(false) || p.Take != "" || op == "record_result" && p.ConversationID != transport.topic {
			t.Fatal(p)
		}
	}
	if p := (<-host.out).Capture; p.Op != "record_result" || !p.Valid(false) || p.Token != token || p.Code != "" || p.ConversationID != "" {
		t.Fatal(p)
	}
}
