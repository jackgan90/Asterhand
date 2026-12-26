package app

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

// Keep one ordered list through queueing, replay and archival. Old clients
// can keep their image-only field without two competing orders.
func orderedAttachments(ids, legacy []string) ([]string, error) {
	if len(ids) > 0 && len(legacy) > 0 {
		return nil, automation.Fail("invalid_parameters", "Use attachment_ids or image_ids, not both")
	}
	if len(ids) == 0 {
		for _, id := range legacy {
			if wire.ValidFileID(id) {
				return nil, automation.Fail("invalid_parameters", "Use attachment_ids for files")
			}
		}
		return legacy, nil
	}
	return ids, nil
}

type fileChunkInput struct {
	ID     string `json:"id,omitempty" description:"Upload ID returned for the first chunk, or file ID from a history card."`
	Name   string `json:"name,omitempty" description:"First upload chunk only. A basename up to 200 UTF-8 bytes."`
	Size   int    `json:"size,omitempty" description:"Total byte count on the first chunk, up to 1073741824."`
	SHA256 string `json:"sha256,omitempty" description:"Optional expected lowercase SHA-256 hex on the first chunk."`
	Offset int    `json:"offset,omitempty" description:"Byte offset from next, starting at zero."`
	Data   string `json:"data,omitempty" description:"Base64 of up to 61440 bytes for one local upload chunk."`
	Final  bool   `json:"final,omitempty" description:"Set on the final upload chunk, including an empty file."`
}

type chatFileInput struct {
	Conversation string         `json:"conversation_id"`
	Transfer     fileChunkInput `json:"transfer"`
}

type nodeFileInput struct {
	Target       string         `json:"target_node_id"`
	Role         string         `json:"role_id,omitempty"`
	Conversation string         `json:"conversation_id" description:"Existing paired conversation, or the ID returned by node_chat_prepare."`
	Transfer     fileChunkInput `json:"transfer"`
}

func (v nodeFileInput) ReceiptConversation() string { return v.Conversation }

type prepareNodeInput struct {
	Target string `json:"target_node_id"`
	Role   string `json:"role_id,omitempty"`
}

const uploadFileHelp = "Stage a file locally. Start with name, size and data. Continue with id, next offset and data. Use final for the last chunk. Query progress with id alone. Use a distinct operation ID per chunk."

func (a *App) registerConversationFiles(r *automation.Registry) {
	mediaSchema := automation.Schema[conversation.ImageResult]()
	for _, d := range []automation.Definition{
		{Name: "conversations_file_upload", Description: uploadFileHelp, Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeConversations, DataSchema: mediaSchema, TextProjector: automation.RichMCPText},
		{Name: "conversations_file_discard", Description: "Discard an unreferenced upload by ID, including an unfinished file.", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeConversations, DataSchema: mediaSchema, TextProjector: automation.RichMCPText},
		{Name: "conversations_file_read", Description: "Download a conversation file by ID and byte offset. Decode data as base64 and continue from next until done.", Role: "read", Large: true, ScopeFamily: automation.ScopeConversations, DataSchema: mediaSchema, TextProjector: automation.RichMCPText},
	} {
		action := d.Name[len("conversations_"):]
		automation.Register(r, d, func(v chatFileInput) string { return v.Conversation },
			func(p automation.Principal, v chatFileInput) error { return p.Require("conversations", v.Conversation) },
			func(ctx context.Context, call automation.Call, v chatFileInput) (automation.Outcome, error) {
				req, err := a.chatRequestForExistingConversation(action, v.Conversation)
				if err != nil {
					return automation.Outcome{}, err
				}
				return a.fileOperation(ctx, call, req, v.Conversation, v.Transfer)
			})
	}
}

func (a *App) registerNodeFiles(r *automation.Registry, access func(automation.Principal, string, string) error) {
	mediaSchema := automation.Schema[conversation.ImageResult]()
	automation.Register(r, automation.Definition{
		Name:          "node_chat_prepare",
		Description:   "Prepare a paired conversation for attachments without sending a message. Reuse the returned conversation_id.",
		Role:          "execute",
		Write:         true,
		ScopeFamily:   automation.ScopeNodeChat,
		DataSchema:    automation.Schema[nodeChatReceipt](),
		TextProjector: automation.RichMCPText,
	},
		func(v prepareNodeInput) string { return v.Target },
		func(p automation.Principal, v prepareNodeInput) error { return access(p, v.Target, "") },
		func(ctx context.Context, call automation.Call, v prepareNodeInput) (automation.Outcome, error) {
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			req := roleChatRequest(v.Target, v.Role, "prepare", "", call.Identity.NativeID())
			reply, err := (chatRouter{a}).Call(ctx, req)
			ref := nodeChatReceipt{Target: v.Target, Role: req.Target.Role, Operation: req.Operation}
			if err == nil {
				if reply.Conversation == nil || !conversation.ValidID(reply.Conversation.ID) || reply.Conversation.Target != req.Target {
					return automation.Outcome{}, automation.Fail("invalid_response", "Missing conversation identity")
				}
				ref.Conversation = reply.Conversation.ID
			}
			return automation.Outcome{Data: ref, Summary: ref, Accepted: err == nil, Unknown: uncertainNodeChat(err)}, chatError(err)
		})
	for _, d := range []automation.Definition{
		{Name: "node_chat_file_upload", Description: uploadFileHelp, Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNodeChat, DataSchema: mediaSchema, TextProjector: automation.RichMCPText},
		{Name: "node_chat_file_sync", Description: "Transfer up to 2 MiB from this caller's upload to the paired conversation. Supply id and previous next offset until done. Then use the local ID with node_chat_send.", Role: "execute", Write: true, ScopeFamily: automation.ScopeNodeChat, DataSchema: mediaSchema, TimeoutPolicy: automation.FixedChatTimeoutPolicy("node_chat_file_sync", 15*time.Second), TextProjector: automation.RichMCPText},
		{Name: "node_chat_file_cancel", Description: "Cancel a peer transfer by local ID. Keep the local upload available for retry.", Role: "execute", Write: true, ScopeFamily: automation.ScopeNodeChat, DataSchema: mediaSchema, TimeoutPolicy: automation.FixedChatTimeoutPolicy("node_chat_file_cancel", 15*time.Second), TextProjector: automation.RichMCPText},
		{Name: "node_chat_file_discard", Description: "Release the local staged file by ID. Cancel any partial peer transfer first.", Role: "edit", Write: true, Batch: true, ScopeFamily: automation.ScopeNodeChat, DataSchema: mediaSchema, TextProjector: automation.RichMCPText},
	} {
		action := d.Name[len("node_chat_"):]
		automation.Register(r, d, func(v nodeFileInput) string { return v.Target },
			func(p automation.Principal, v nodeFileInput) error { return access(p, v.Target, v.Conversation) },
			func(ctx context.Context, call automation.Call, v nodeFileInput) (automation.Outcome, error) {
				return a.fileOperation(ctx, call, roleChatRequest(v.Target, v.Role, action, "", ""), v.Conversation, v.Transfer)
			})
	}
}

func (a *App) fileOperation(ctx context.Context, call automation.Call, req conversation.Request, conv string, v fileChunkInput) (automation.Outcome, error) {
	if !conversation.ValidID(conv) {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Use a prepared conversation ID")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	req.ImageOwner = imageOwner(call.Principal, conv)
	req.Transfer = &wire.ImageTransfer{ID: v.ID, Name: v.Name, Size: v.Size, SHA256: v.SHA256, Data: v.Data, Final: v.Final, Offset: v.Offset}
	switch req.Action {
	case "file_read":
		req.Conversation, req.Transfer.Variant = conv, "file"
	case "file_sync", "file_cancel":
		req.Conversation = conv
	case "file_discard":
		if !wire.ValidFileID(v.ID) || v != (fileChunkInput{ID: v.ID}) {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Only the upload ID is required")
		}
		req.Action, req.ImageIDs, req.Transfer = "image_discard", []string{v.ID}, nil
	}
	result, err := (chatRouter{a}).Call(ctx, req)
	if err != nil {
		return automation.Outcome{}, chatError(err)
	}
	if req.Action == "image_discard" {
		result.Media = &wire.ImageResult{ID: v.ID, Done: true}
	}
	m := result.Media
	if m == nil {
		return automation.Outcome{}, automation.Fail("invalid_response", "Missing file progress")
	}
	summary := map[string]any{"target_node_id": req.Target.Node, "conversation_id": conv, "file_id": m.ID, "next": m.Next, "done": m.Done}
	return automation.Outcome{Data: m, Summary: summary, Accepted: req.Action != "file_read"}, nil
}
