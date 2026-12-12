package app

import (
	"context"
	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

type chatImageInput struct {
	Conversation string                     `json:"conversation_id"`
	Transfer     conversation.ImageTransfer `json:"transfer"`
}

func imageOwner(p automation.Principal, conv string) string { return model.Hash([2]string{p.ID, conv}) }

func (a *App) registerChatImages(r *automation.Registry) {
	for _, action := range []string{"image_upload", "image_read"} {
		role, desc := "read", "Read original, thumbnail or preview as base64, using image ID and byte offset"
		if action == "image_upload" {
			role, desc = "edit", "Stage one image chunk (up to 24576 decoded bytes). First chunk: name, data. Continue with returned id and next offset. Mark last chunk final."
		}
		automation.Register(r, automation.Definition{Name: "conversations_" + action, Description: desc, Role: role, Write: action == "image_upload", Batch: true},
			func(v chatImageInput) string { return v.Conversation },
			func(p automation.Principal, v chatImageInput) error {
				return p.Require("conversations", v.Conversation)
			},
			func(ctx context.Context, call automation.Call, v chatImageInput) (automation.Outcome, error) {
				if !conversation.ValidID(v.Conversation) {
					return automation.Outcome{}, automation.Fail("invalid_parameters", "Invalid conversation")
				}
				if err := call.Check(); err != nil {
					return automation.Outcome{}, err
				}
				req := a.chatRequest(action, "")
				req.ImageOwner = imageOwner(call.Principal, v.Conversation)
				if action == "image_read" {
					req.Conversation = v.Conversation
				}
				req.Transfer = &v.Transfer
				result, err := a.Chat.Call(ctx, req)
				if err != nil {
					return automation.Outcome{}, chatError(err)
				}
				return automation.Outcome{Data: result.Media, Accepted: action == "image_upload", Summary: map[string]string{"image_id": result.Media.ID, "conversation_id": v.Conversation}}, nil
			})
	}
}
