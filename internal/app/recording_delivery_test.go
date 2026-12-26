package app

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/quickinput/recordsend"
)

type recordingTransport struct {
	desktopChatRouter
	actions                []string
	operation              string
	loseReceipt, loseQuery bool
}

func (c *recordingTransport) Call(ctx context.Context, r wire.Request) (wire.Response, error) {
	c.actions = append(c.actions, r.Action)
	if r.Action == "enqueue" {
		c.operation = r.Operation
	}
	if r.Action == "queue_item" && (c.operation == "" || c.operation != r.Operation) {
		return wire.Response{}, wire.FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	reply, err := c.desktopChatRouter.Call(ctx, r)
	if (r.Action == "enqueue" && c.loseReceipt || r.Action == "queue_item" && c.loseQuery) && err == nil {
		return wire.Response{}, wire.FailKey("unavailable", "quickinput.node.offline")
	}
	return reply, err
}

func recordingPackets(t *testing.T, a *App, target wire.Target, size int, format string) (hostipc.CapturePacket, hostipc.CapturePacket) {
	t.Helper()
	offer := hostipc.CapturePacket{Op: "record_offer", ID: model.ID(), Token: model.ID(), Take: "take-5362", Format: format, Total: size}
	answer := hostipc.CapturePacket{Op: "record_send", ID: offer.ID, Token: offer.Token, NodeID: target.Node, RoleID: target.Role}
	if target != a.Chat.Target() {
		p, err := a.Peers.Get(target.Node)
		if err != nil {
			t.Fatal(err)
		}
		answer.Scope = model.Digest([]byte(p.PairID))[:16]
	}
	return offer, answer
}

func TestRecordingChecksCaptionBeforeUpload(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	offer, choice := recordingPackets(t, a, b.Chat.Target(), 4, "mp4")
	choice.Text = " \n\u3000/api/reports 页面会闪烁"
	c := &recordingTransport{desktopChatRouter: desktopChatRouter{a}}
	src := strings.NewReader("demo")
	id, code := recordsend.Send(t.Context(), t.Context(), c, offer, choice, src, func(int) bool { return true })
	if id != "" || code != "quickinput.record.error.caption_slash" || src.Len() != 4 || len(c.actions) != 0 {
		t.Fatalf("invalid caption reached transfer: %q %q %v", id, code, c.actions)
	}
}

func TestRecordingDirectSend(t *testing.T) {
	for _, format := range []string{"gif", "mp4"} {
		t.Run(format, func(t *testing.T) {
			a, b, rt := peerImageFixture(t)
			rt.mu.Lock()
			rt.vision = false
			rt.mu.Unlock()
			target := b.Chat.Target()
			var text, topic string
			if format == "gif" {
				a = b
				topic = callChatForImage(t, a, target, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
			} else {
				text = "第 3 秒发生了什么？"
			}
			draft := stagePeerFile(t, a, target, 17)
			callChatForImage(t, a, target, conversation.Request{Action: "image_draft", ImageIDs: []string{draft.ID}})
			data := bytes.Repeat([]byte{0x47, 0x49, 0x46, 0, 0xff}, wire.PeerFileChunk/5+2)
			offer, choice := recordingPackets(t, a, target, len(data), format)
			choice.Text, choice.ConversationID = text, topic
			client := &recordingTransport{desktopChatRouter: desktopChatRouter{a}, loseReceipt: format == "mp4"}
			last := -1
			id, code := recordsend.Send(t.Context(), t.Context(), client, offer, choice, bytes.NewReader(data), func(offset int) bool {
				if offset < last || offset > len(data) {
					t.Fatal("progress", last, offset)
				}
				last = offset
				return true
			})
			if code != "" || !wire.ValidID(id) || (topic != "" && topic != id) || last != len(data) {
				t.Fatalf("delivery id=%q code=%q offset=%d actions=%v", id, code, last, client.actions)
			}
			if slices.Contains(client.actions, "file_sync") != (format == "mp4") || slices.Contains(client.actions, "queue_item") != client.loseReceipt {
				t.Fatalf("wrong transfer: %v", client.actions)
			}
			sub := peerFileSubmission(t, rt)
			if len(sub.Files) != 1 || len(sub.Images) != 0 || sub.Text != text || !strings.HasSuffix(sub.Files[0].Name, "."+format) {
				t.Fatalf("wrong attachment: %+v", sub.Files)
			}
			_, _, size, src, err := b.Chat.OpenAttachment(t.Context(), target.Role, id, sub.Files[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(src)
			src.Close()
			if err != nil || size != int64(len(data)) || !bytes.Equal(got, data) {
				t.Fatal("recording bytes changed", err)
			}
			if files := callChatForImage(t, a, target, conversation.Request{Action: "peer_hello"}).DraftImages; len(files) != 1 || files[0] != draft {
				t.Fatal("direct send affected the original draft")
			}
			if strings.Count(strings.Join(client.actions, ","), "enqueue") != 1 {
				t.Fatal("duplicate enqueue")
			}
		})
	}
}

func TestRecordingTransferRejectsChangedPairAndCancelsBeforeEnqueue(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	buf := make([]byte, wire.PeerFileChunk+1)
	offer, choice := recordingPackets(t, a, b.Chat.Target(), len(buf), "mp4")
	send := func(reply hostipc.CapturePacket, progress func(int) bool) ([]string, string) {
		c := &recordingTransport{desktopChatRouter: desktopChatRouter{a}}
		_, code := recordsend.Send(t.Context(), t.Context(), c, offer, reply, bytes.NewReader(buf), progress)
		if slices.Contains(c.actions, "enqueue") {
			t.Fatal("enqueued despite cancellation")
		}
		return c.actions, code
	}
	for _, scope := range []string{"", "0000000000000000"} {
		wrong := choice
		wrong.Scope = scope
		if calls, code := send(wrong, func(int) bool { return true }); code == "" || len(calls) != 1 {
			t.Fatal("stale pairing", code, calls)
		}
	}
	calls, code := send(choice, func(offset int) bool { return offset <= len(buf)/2 })
	if code != "cancel" || len(calls) < 2 || !slices.Equal(calls[len(calls)-2:], []string{"file_cancel", "image_discard"}) {
		t.Fatal("cancel did not discard staging", code, calls)
	}
}

func TestRecordingUnresolvedReceiptDoesNotRetry(t *testing.T) {
	_, b, rt := peerImageFixture(t)
	offer, choice := recordingPackets(t, b, b.Chat.Target(), 4, "gif")
	c := &recordingTransport{desktopChatRouter: desktopChatRouter{b}, loseReceipt: true, loseQuery: true}
	id, code := recordsend.Send(t.Context(), t.Context(), c, offer, choice, strings.NewReader("test"), func(int) bool { return true })
	if id != "" || code != "quickinput.record.error.send_unknown" || !slices.Equal(c.actions, []string{"file_upload", "prepare", "enqueue", "queue_item"}) {
		t.Fatal(id, code, c.actions)
	}
	peerFileSubmission(t, rt)
}
