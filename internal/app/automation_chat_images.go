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

type generateImageInput struct {
	Conversation string `json:"conversation_id"`
	Prompt       string `json:"prompt" description:"Generate a single image draft from this text, up to 4096 UTF-8 bytes"`
}

func (a *App) chatRequestForExistingConversation(action, convID string) (conversation.Request, error) {
	roleID, ok := a.conversationRoleID(convID)
	if !ok {
		return conversation.Request{}, chatError(conversation.FailKey("not_found", "err.conv.not_found"))
	}
	return a.chatRequest(action, roleID), nil
}

func (a *App) registerChatImages(r *automation.Registry) {
	imageSchema := automation.Schema[conversation.ImageResult]()
	automation.Register(r, automation.Definition{Name: "conversations_image_generate", Description: "Generate one image draft using the explicitly enabled local image service. Does not send it.", Role: "execute", Write: true, Batch: true, ScopeFamily: automation.ScopeConversations, DataSchema: imageSchema},
		func(v generateImageInput) string { return v.Conversation },
		func(p automation.Principal, v generateImageInput) error {
			return p.Require("conversations", v.Conversation)
		},
		func(ctx context.Context, call automation.Call, v generateImageInput) (automation.Outcome, error) {
			if !conversation.ValidID(v.Conversation) {
				return automation.Outcome{}, automation.Fail("invalid_parameters", "Invalid conversation")
			}
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			req, err := a.chatRequestForExistingConversation("image_generate", v.Conversation)
			if err != nil {
				return automation.Outcome{}, err
			}
			req.ImagePrompt = v.Prompt
			req.ImageOwner = imageOwner(call.Principal, v.Conversation)
			result, err := a.Chat.Call(ctx, req)
			if err != nil {
				return automation.Outcome{}, chatError(err)
			}
			return automation.Outcome{Data: result.Media, Accepted: true, Summary: map[string]string{"image_id": result.Media.ID, "conversation_id": v.Conversation}}, nil
		})
	for _, action := range []string{"image_upload", "image_read"} {
		role, desc := "read", "Read original, thumbnail or preview as base64 by ID and byte offset, or pixel at x,y as RGBA. Preview supports mip, layer, face, slice, exposure and channel."
		if action == "image_upload" {
			role, desc = "edit", "Stage one image chunk (up to 24576 decoded bytes). First chunk: name, data. Continue with returned id and next offset. Mark last chunk final."
		}
		automation.Register(r, automation.Definition{Name: "conversations_" + action, Description: desc, Role: role, Write: action == "image_upload", Batch: true, ScopeFamily: automation.ScopeConversations, DataSchema: imageSchema},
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
				var req conversation.Request
				if action == "image_upload" {
					var reqErr error
					req, reqErr = a.chatRequestForExistingConversation(action, v.Conversation)
					if reqErr != nil {
						return automation.Outcome{}, reqErr
					}
				} else {
					req = a.chatRequestForConversation(action, "", v.Conversation)
					req.Conversation = v.Conversation
				}
				req.ImageOwner = imageOwner(call.Principal, v.Conversation)
				req.Transfer = &v.Transfer
				result, err := a.Chat.Call(ctx, req)
				if err != nil {
					return automation.Outcome{}, chatError(err)
				}
				return automation.Outcome{Data: result.Media, Accepted: action == "image_upload", Summary: map[string]string{"image_id": result.Media.ID, "conversation_id": v.Conversation}}, nil
			})
	}
}
