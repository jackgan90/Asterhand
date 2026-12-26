// Package recordsend sends a native preview through the normal chat file API.
package recordsend

import (
	"context"
	"encoding/base64"
	"io"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

const (
	SendError   = "quickinput.record.error.send"
	SendUnknown = "quickinput.record.error.send_unknown"
)

// A preview has its own upload owner and never participates in the editor's
// draft acknowledgements. The selected pairing is checked by the app router
// on every request, including receipt lookup.
type recordingDelivery struct {
	client                    wire.Transport
	choice                    hostipc.CapturePacket
	offer                     hostipc.CapturePacket
	progress                  func(int) bool
	owner, file, conversation string
}

func (d *recordingDelivery) call(ctx context.Context, r wire.Request) (wire.Response, error) {
	if err := ctx.Err(); err != nil {
		return wire.Response{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, wire.ChatTimeout(r.Action, len(r.ImageIDs)))
	defer cancel()
	r.Target = wire.Target{Node: d.choice.NodeID, Role: d.choice.RoleID}
	r.ImageOwner, r.DesktopScope = d.owner, &d.choice.Scope
	reply, err := d.client.Call(ctx, r)
	if err == nil && reply.Error != nil {
		err = reply.Error
	}
	if err == nil && reply.Target != r.Target {
		return wire.Response{}, wire.FailKey("unavailable", SendError)
	}
	return reply, err
}

// Send returns the confirmed conversation, or a localized error key. ctx
// controls the cancellable upload and lifetime follows the desktop service.
func Send(ctx, lifetime context.Context, client wire.Transport, offer, choice hostipc.CapturePacket, source io.Reader, progress func(int) bool) (string, string) {
	if offer.Op != "record_offer" || choice.Op != "record_send" || offer.Token != choice.Token || offer.ID != choice.ID ||
		!offer.Valid(true) || !choice.Valid(true) {
		return "", SendError
	}
	if wire.StartsWithSlashCommand(choice.Text) {
		return "", "quickinput.record.error.caption_slash"
	}
	d := recordingDelivery{offer: offer, choice: choice, client: client, owner: "recording-" + model.ID(), progress: progress}
	if err := d.stage(ctx, source); err != nil {
		d.discard()
		if ctx.Err() != nil {
			return "", "cancel"
		}
		return "", recordingDeliveryError(err)
	}
	// Commit is the cancellation boundary. A close after this point cannot
	// undo an enqueue. Wait for the original operation's receipt instead.
	if ctx.Err() != nil || !d.progress(d.offer.Total) {
		d.discard()
		return "", "cancel"
	}
	code := d.enqueue(lifetime)
	if code != "" {
		if code != SendUnknown {
			d.discard()
		}
		return "", code
	}
	return d.conversation, ""
}

func (d *recordingDelivery) stage(ctx context.Context, source io.Reader) error {
	if err := d.upload(ctx, source); err != nil {
		return err
	}
	request := wire.Request{Action: "select", Conversation: d.choice.ConversationID}
	if request.Conversation == "" {
		request.Action, request.Operation = "prepare", model.ID()
	}
	reply, err := d.call(ctx, request)
	if err != nil {
		return err
	}
	c := reply.Conversation
	if c == nil || !wire.ValidID(c.ID) || c.Target != reply.Target || c.AccessClosed || c.RoleArchived ||
		reply.RoleArchived || c.PastMembership || (d.choice.Scope == "" && c.Shared) ||
		(request.Conversation != "" && c.ID != request.Conversation) {
		return wire.FailKey("forbidden", "quickinput.capture.native.changed")
	}
	d.conversation = c.ID
	if d.choice.Scope == "" {
		return nil
	}
	for offset := 0; ; {
		resp, err := d.call(ctx, wire.Request{Action: "file_sync", Conversation: c.ID, Transfer: &wire.ImageTransfer{ID: d.file, Offset: offset}})
		if err != nil {
			return err
		}
		m := resp.Media
		if m == nil || m.ID != d.file || m.Next <= offset || m.Next > d.offer.Total || m.Done != (m.Next == d.offer.Total) {
			return wire.FailKey("invalid_file", "err.chatfile.transfer")
		}
		if m.Done {
			return nil
		}
		offset = m.Next
		if !d.progress((d.offer.Total + offset) / 2) {
			return context.Canceled
		}
	}
}

func (d *recordingDelivery) upload(ctx context.Context, source io.Reader) error {
	buf := make([]byte, wire.FileChunk)
	size := d.offer.Total
	for offset := 0; offset < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(size-offset, len(buf))
		if _, err := io.ReadFull(source, buf[:n]); err != nil {
			return wire.FailKey("invalid_file", "err.chatfile.invalid")
		}
		t := wire.ImageTransfer{ID: d.file, Offset: offset, Final: offset+n == size, Data: base64.StdEncoding.EncodeToString(buf[:n])}
		if offset == 0 {
			t.Name, t.Size = time.Now().Format("Asterhand-20060102-150405")+"."+d.offer.Format, size
		}
		resp, err := d.call(ctx, wire.Request{Action: "file_upload", Transfer: &t})
		if err != nil {
			return err
		}
		m := resp.Media
		if m == nil || !wire.ValidFileID(m.ID) || d.file != "" && d.file != m.ID {
			return wire.FailKey("invalid_file", "err.chatfile.invalid")
		}
		d.file = m.ID
		if m.Next != offset+n || m.Done != t.Final || m.Done && (m.Image == nil || m.Image.ID != d.file || m.Image.Kind != "file" || m.Image.Size != size) {
			return wire.FailKey("invalid_file", "err.chatfile.invalid")
		}
		offset = m.Next
		done := offset
		if d.choice.Scope != "" {
			done /= 2
		}
		if done < size && !d.progress(done) {
			return context.Canceled
		}
	}
	return nil
}

func (d *recordingDelivery) discard() {
	if d.file == "" {
		return
	}
	if d.choice.Scope != "" && d.conversation != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = d.call(ctx, wire.Request{Action: "file_cancel", Conversation: d.conversation, Transfer: &wire.ImageTransfer{ID: d.file}})
		cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = d.call(ctx, wire.Request{Action: "image_discard", ImageIDs: []string{d.file}})
}

func (d *recordingDelivery) enqueue(ctx context.Context) string {
	op := model.ID()
	resp, err := d.call(ctx, wire.Request{Action: "enqueue", Conversation: d.conversation, Operation: op, Text: d.choice.Text, ImageIDs: []string{d.file}})
	receipt := func(reply wire.Response) string {
		t := reply.Turn
		if t == nil && reply.QueueItem != nil {
			t = reply.QueueItem.Turn
		}
		if reply.Target.Node == d.choice.NodeID && reply.Target.Role == d.choice.RoleID && t != nil &&
			t.Operation == op && t.Conversation == d.conversation {
			switch t.Delivery {
			case "queued", "accepted":
				return ""
			case "rejected":
				return SendError
			}
		}
		return SendUnknown
	}
	if code := receipt(resp); code != SendUnknown {
		return code
	}
	if err != nil {
		if code := wire.PublicError(err).Code; code != "unavailable" && code != "unknown" {
			return recordingDeliveryError(err)
		}
	}
	// A lost acknowledgement is never grounds to issue another enqueue.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, _ := d.call(ctx, wire.Request{Action: "queue_item", Conversation: d.conversation, Operation: op})
	return receipt(reply)
}

func recordingDeliveryError(err error) string {
	if err == context.Canceled {
		return "cancel"
	}
	// Never relay arbitrary peer message keys or editor-specific claims that
	// a draft was saved. This send owns an independent preview.
	switch key := wire.PublicError(err).MessageKey; key {
	case "err.chatfile.quota", "err.chatfile.digest", "err.conv.queue_full_handle_existing",
		"err.peer.chat_denied", "err.conv.role_archived", "quickinput.capture.native.changed":
		return key
	case "err.conv.send_queue_full":
		return "err.conv.queue_full_handle_existing"
	}
	return SendError
}
