package conversation

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestOpenAttachmentRequiresArchivedFileInBoundConversation(t *testing.T) {
	s, _ := imageService(t)
	root := t.TempDir()
	s.EnableImages(root)
	conv := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
	other := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
	data := []byte{0, 0xff, 0x7f, 0, 0xfe, 42}
	file := queueCallOK(t, s, Request{Action: "file_upload", Transfer: &ImageTransfer{
		Name: "二进制.bin", Size: len(data), Data: base64.StdEncoding.EncodeToString(data), Final: true,
	}}).Media
	image := uploadDraft(t, s, "")
	deny := func(role, conversation, id string) {
		t.Helper()
		name, digest, n, src, err := s.OpenAttachment(t.Context(), role, conversation, id)
		if err == nil || src != nil || name != "" || digest != "" || n != 0 {
			t.Fatalf("unexpected attachment access: role=%s conv=%s id=%s", role, conversation, id)
		}
	}
	deny(DefaultRole, "", file.ID)
	deny(DefaultRole, conv, file.ID)
	queueCallOK(t, s, Request{Action: "submit", Operation: model.ID(), Conversation: conv, ImageIDs: []string{image, file.ID}})
	deny(DefaultRole, other, file.ID)
	deny(DefaultRole, conv, image)
	deny(DefaultRole, conv, "file_"+model.ID())
	deny("r_1122334455667788", conv, file.ID)
	deny("", conv, file.ID)
	// Drop the in-memory staging table. Historical messages resolve through
	// the same durable, conversation-scoped reference as this turn's file.
	s.EnableImages(root)
	name, digest, n, src, err := s.OpenAttachment(t.Context(), DefaultRole, conv, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	got, err := io.ReadAll(src)
	if err != nil || !bytes.Equal(got, data) || name != file.Image.Name || digest != model.Digest(data) || n != int64(len(data)) {
		t.Fatal("archived file or metadata changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, src, err := s.OpenAttachment(ctx, DefaultRole, conv, file.ID); !errors.Is(err, context.Canceled) || src != nil {
		t.Fatal("cancelled request opened an attachment")
	}
	s.SetRoleLookup(func(string) RoleState { return RoleState{Exists: true, Archived: true} })
	deny(DefaultRole, conv, file.ID)
}
