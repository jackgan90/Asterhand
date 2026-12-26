package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type nodeChatReadInput struct {
	Role         string                      `json:"role_id,omitempty"`
	Target       string                      `json:"target_node_id"`
	Action       string                      `json:"action" enum:"list,history,results,reconcile,queue_item,message,image_read,file_read"`
	Conversation string                      `json:"conversation_id,omitempty"`
	Operation    string                      `json:"turn_operation_id,omitempty" description:"Original turn operation returned by node_chat_send for queue_item or reconcile"`
	Message      string                      `json:"message_id,omitempty"`
	Offset       int                         `json:"offset,omitempty" description:"Next offset for list/history/message, or last received sequence for results"`
	Cursor       string                      `json:"cursor,omitempty"`
	Transfer     *conversation.ImageTransfer `json:"transfer,omitempty" description:"For file_read set id, variant=file and byte offset. For image_read use thumbnail, preview, original or pixel."`
	Draft        bool                        `json:"draft,omitempty" description:"For attachment reads, use the local upload ID and the conversation_id used at upload. Otherwise use IDs from remote history."`
}
type nodeChatImageUploadInput struct {
	Role         string                     `json:"role_id,omitempty"`
	Target       string                     `json:"target_node_id"`
	Conversation string                     `json:"conversation_id,omitempty" description:"Use the same conversation_id for every chunk and for node_chat_send. Omit for a new conversation."`
	Transfer     conversation.ImageTransfer `json:"transfer"`
}
type nodeChatSendInput struct {
	AttachmentIDs []string `json:"attachment_ids,omitempty" description:"Ordered file and image IDs, four in total. Complete node_chat_file_sync for each file first. Do not combine with image_ids."`
	Role          string   `json:"role_id,omitempty"`
	Mode          string   `json:"mode,omitempty" enum:"message,quoted_command" description:"Send a message (default) or quote command text literally, as in local chat."`
	Target        string   `json:"target_node_id"`
	Conversation  string   `json:"conversation_id,omitempty" description:"Omit to create a new conversation on the paired node"`
	Text          string   `json:"text,omitempty" description:"Required unless attachments are supplied."`
	ImageIDs      []string `json:"image_ids,omitempty" description:"Up to four ordered IDs staged with node_chat_image_upload for this destination and conversation."`
	Quality       string   `json:"quality,omitempty" enum:"auto,low,high" description:"Image quality. Only supply with images."`
}
type nodeChatStopInput struct {
	Role         string `json:"role_id,omitempty"`
	Target       string `json:"target_node_id"`
	Conversation string `json:"conversation_id"`
	Operation    string `json:"turn_operation_id"`
}

func (v nodeChatSendInput) ReceiptConversation() string        { return v.Conversation }
func (v nodeChatStopInput) ReceiptConversation() string        { return v.Conversation }
func (v nodeChatImageUploadInput) ReceiptConversation() string { return v.Conversation }

type nodeChatReceipt struct {
	Role         string `json:"role_id,omitempty"`
	Target       string `json:"target_node_id"`
	Conversation string `json:"conversation_id"`
	Operation    string `json:"turn_operation_id"`
	Delivery     string `json:"delivery,omitempty"`
	Turn         string `json:"turn_id,omitempty"`
}

func (a *App) registerNodeChat(r *automation.Registry) {
	access := func(p automation.Principal, target, conversationID string) error {
		if target == r.Node {
			return automation.Fail("invalid_target", "Use local conversation operations for this node")
		}
		if err := p.Require("node", target); err != nil {
			return err
		}
		return p.Require("conversations", conversationID)
	}
	a.registerNodeFiles(r, access)
	automation.Register(r, automation.Definition{
		Name:          "node_chat_read",
		Description:   "Read paired conversations, history, results and turns. For reconcile use activities.next. For file_read or image_read use media.next as transfer.offset until media.done.",
		Role:          "read",
		Large:         true,
		ScopeFamily:   automation.ScopeNodeChat,
		DataSchema:    nodeChatReadResultSchema(),
		TimeoutPolicy: automation.NodeChatReadTimeoutPolicy,
		TextProjector: automation.RichMCPText,
	},
		func(v nodeChatReadInput) string { return v.Target },
		func(p automation.Principal, v nodeChatReadInput) error { return access(p, v.Target, v.Conversation) }, a.automationNodeChatRead)
	automation.Register(r, automation.Definition{
		Name:          "node_chat_image_upload",
		Description:   "Stage an image locally for a paired chat. Upload at most 24576 decoded bytes per chunk as base64 data. Start with name, continue with id and next offset, mark the last chunk final. Only node_chat_send transfers it to the peer.",
		Role:          "edit",
		Write:         true,
		Batch:         true,
		ScopeFamily:   automation.ScopeNodeChat,
		DataSchema:    automation.Schema[conversation.ImageResult](),
		TextProjector: automation.RichMCPText,
	},
		func(v nodeChatImageUploadInput) string { return v.Target },
		func(p automation.Principal, v nodeChatImageUploadInput) error {
			return access(p, v.Target, v.Conversation)
		}, a.automationNodeChatImageUpload)
	automation.Register(r, automation.Definition{
		Name:          "node_chat_send",
		Description:   "Queue text, images and synced files on a paired node. Save conversation_id and turn_operation_id for follow-ups and status.",
		Role:          "execute",
		Write:         true,
		Batch:         true,
		ScopeFamily:   automation.ScopeNodeChat,
		DataSchema:    automation.Schema[nodeChatReceipt](),
		TimeoutPolicy: automation.MediaSendTimeoutPolicy,
		Reconciler:    a.reconcileNodeChatSend,
		TextProjector: automation.RichMCPText,
	},
		func(v nodeChatSendInput) string { return v.Target },
		func(p automation.Principal, v nodeChatSendInput) error { return access(p, v.Target, v.Conversation) }, a.automationNodeChatSend)
	automation.Register(r, automation.Definition{
		Name:          "node_chat_stop",
		Description:   "Stop one identified remote reply. Background commands and workers continue separately.",
		Role:          "execute",
		Write:         true,
		Batch:         true,
		Control:       true,
		ScopeFamily:   automation.ScopeNodeChat,
		DataSchema:    resultObject("target_node_id conversation_id turn_operation_id", "stop_requested", "", nil),
		TextProjector: automation.RichMCPText,
	},
		func(v nodeChatStopInput) string { return v.Target },
		func(p automation.Principal, v nodeChatStopInput) error { return access(p, v.Target, v.Conversation) }, a.automationNodeChatStop)
}

func nodeChatRequest(target, action, conversationID, operation string) conversation.Request {
	return roleChatRequest(target, "", action, conversationID, operation)
}

func roleChatRequest(node, role, action, conversationID, operation string) conversation.Request {
	if role == "" {
		role = wire.DefaultRole
	}
	return conversation.Request{Target: wire.Target{Node: node, Role: role}, Action: action, Conversation: conversationID, Operation: operation}
}

func (a *App) automationNodeChatImageUpload(ctx context.Context, call automation.Call, v nodeChatImageUploadInput) (automation.Outcome, error) {
	if v.Conversation != "" && !conversation.ValidID(v.Conversation) {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Invalid conversation")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	req := roleChatRequest(v.Target, v.Role, "image_upload", "", "")
	req.ImageOwner, req.Transfer = imageOwner(call.Principal, v.Conversation), &v.Transfer
	reply, err := (chatRouter{a}).Call(ctx, req)
	if err != nil {
		return automation.Outcome{}, chatError(err)
	}
	if reply.Media == nil {
		return automation.Outcome{}, automation.Fail("invalid_response", "Missing upload result")
	}
	summary := map[string]any{"target_node_id": v.Target, "conversation_id": v.Conversation,
		"image_id": reply.Media.ID, "next": reply.Media.Next, "done": reply.Media.Done}
	return automation.Outcome{Data: reply.Media, Summary: summary, Accepted: true}, nil
}

func (a *App) automationNodeChatRead(ctx context.Context, call automation.Call, v nodeChatReadInput) (automation.Outcome, error) {
	if v.Action != "image_read" && v.Action != "file_read" && (v.Transfer != nil || v.Draft) {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Attachment fields require image_read or file_read")
	}
	req := roleChatRequest(v.Target, v.Role, v.Action, v.Conversation, v.Operation)
	switch v.Action {
	case "list", "history", "results", "message":
	case "image_read", "file_read":
		if v.Transfer == nil || (!v.Draft || v.Conversation != "") && !conversation.ValidID(v.Conversation) {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "Attachment reads require a transfer and a conversation_id unless reading a new draft")
		}
		req.Transfer = v.Transfer
		if v.Draft {
			req.Conversation = ""
			req.ImageOwner = imageOwner(call.Principal, v.Conversation)
		}
	case "queue_item", "reconcile":
		if !conversation.ValidID(v.Operation) {
			return automation.Outcome{}, automation.Fail("invalid_parameters", "An exact turn_operation_id is required")
		}
	default:
		return automation.Outcome{}, automation.Fail("invalid_parameters", "Unknown chat read action")
	}
	req.Cursor, req.Offset, req.Message = v.Cursor, v.Offset, v.Message
	reply, err := (chatRouter{a}).Call(ctx, req)
	if err != nil {
		return automation.Outcome{}, chatError(err)
	}
	if err = call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	reply.Queue = nil
	data := publicChat(call.Principal, reply)
	delete(data, "active_conversation_id")
	data["target_node_id"] = v.Target
	if v.Action == "list" {
		data["conversations"] = append([]conversation.Conversation{}, reply.Conversations...)
		if len(reply.Conversations) == 50 {
			data["next_offset"] = v.Offset + len(reply.Conversations)
		}
	} else {
		data["conversation_id"] = v.Conversation
	}
	if v.Operation != "" {
		data["turn_operation_id"] = v.Operation
	}
	if reply.Results != nil {
		data["results"] = reply.Results
	}
	if (v.Action == "image_read" || v.Action == "file_read") && reply.Media != nil {
		data["media"] = reply.Media
	}
	if item, ok := data["queue_item"].(map[string]any); ok && len(reply.QueueItem.Images) > 0 {
		item["images"] = reply.QueueItem.Images
	}
	if v.Action == "reconcile" && reply.Activities != nil {
		data["activities"] = map[string]any{"items": reply.Activities.Items, "next": reply.Activities.Next}
	}
	return automation.Outcome{Data: data}, nil
}

// Both platform tools and automation route through this exact target. The
// automation adapter also journals the assigned remote ID before sending.
func (a *App) sendNodeChat(ctx context.Context, node, conversationID, operationID, text string) (conversation.Response, error) {
	req := nodeChatRequest(node, "enqueue", conversationID, operationID)
	req.Text = text
	return a.enqueueNodeChat(ctx, req, nil)
}

func (a *App) enqueueNodeChat(ctx context.Context, req conversation.Request, before func(string) error) (conversation.Response, error) {
	var empty conversation.Response
	node, conversationID, operationID := req.Target.Node, req.Conversation, req.Operation
	if node == a.Chat.Target().Node {
		return empty, deniedChat()
	}
	if conversationID == "" {
		req.Conversation = operationID
	}
	if err := req.Validate(); err != nil {
		return empty, err
	}
	router := chatRouter{a}
	if conversationID == "" {
		prepare := roleChatRequest(node, req.Target.Role, "prepare", "", model.Hash([]string{"node-chat-create", node, req.Target.Role, operationID})[:32])
		prepare.DelegationDepth, prepare.SourceRole, prepare.DelegationID = req.DelegationDepth, req.SourceRole, req.DelegationID
		prepared, err := router.Call(ctx, prepare)
		if err != nil {
			return empty, err
		}
		if prepared.Conversation == nil || !conversation.ValidID(prepared.Conversation.ID) || prepared.Conversation.Target != req.Target {
			return empty, deniedChat()
		}
		req.Conversation = prepared.Conversation.ID
	}
	if before != nil {
		if err := before(req.Conversation); err != nil {
			return empty, err
		}
	}
	reply, err := router.Call(ctx, req)
	reply.Conversation = &conversation.Conversation{ID: req.Conversation, Target: req.Target}
	if err == nil && (reply.Turn == nil || reply.Turn.Operation != req.Operation || reply.Turn.Conversation != req.Conversation) {
		reply.Turn = nil
		return reply, conversation.FailKey("unknown", "quickinput.node.offline")
	}
	return reply, err
}

func uncertainNodeChat(err error) bool {
	if err == nil {
		return false
	}
	switch conversation.PublicError(err).Code {
	case "unknown", "unavailable", "timeout":
		return true
	}
	return false
}

func (a *App) automationNodeChatSend(ctx context.Context, call automation.Call, v nodeChatSendInput) (automation.Outcome, error) {
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	ref := nodeChatReceipt{Target: v.Target, Conversation: v.Conversation, Operation: call.Identity.NativeID()}
	requested := false
	req := roleChatRequest(v.Target, v.Role, "enqueue", v.Conversation, ref.Operation)
	req.Automation, ref.Role = true, req.Target.Role
	text, err := automation.SendText(v.Mode, v.Text)
	if err != nil {
		return automation.Outcome{}, err
	}
	ids, err := orderedAttachments(v.AttachmentIDs, v.ImageIDs)
	if err != nil {
		return automation.Outcome{}, err
	}
	req.Text, req.ImageIDs, req.Quality = text, ids, v.Quality
	if len(ids) > 0 {
		// Keep the staging owner stable even when prepare assigns a new conversation.
		req.ImageOwner = imageOwner(call.Principal, v.Conversation)
	}
	reply, err := a.enqueueNodeChat(ctx, req, func(id string) error {
		ref.Conversation = id
		rec, err := a.Store.Lookup(call.Identity.Actor, call.Identity.Node, call.Identity.ID)
		if err != nil {
			return err
		}
		rec.State, rec.Result = "unknown", compactResult(ref)
		if err = a.Store.Finish(rec, time.Now()); err != nil {
			return err
		}
		if err = call.Check(); err != nil {
			return err
		}
		requested = true
		return nil
	})
	if reply.Turn != nil {
		ref.Delivery, ref.Turn = reply.Turn.Delivery, reply.Turn.ID
	}
	out := automation.Outcome{Data: ref, Summary: ref, Accepted: reply.Turn != nil, Unknown: requested && uncertainNodeChat(err)}
	var ae *automation.Error
	if errors.As(err, &ae) {
		return out, ae
	}
	return out, chatError(err)
}

func (a *App) automationNodeChatStop(ctx context.Context, call automation.Call, v nodeChatStopInput) (automation.Outcome, error) {
	if !conversation.ValidID(v.Operation) {
		return automation.Outcome{}, automation.Fail("invalid_parameters", "An exact turn_operation_id is required")
	}
	if err := call.Check(); err != nil {
		return automation.Outcome{}, err
	}
	_, err := (chatRouter{a}).Call(ctx, roleChatRequest(v.Target, v.Role, "cancel", v.Conversation, v.Operation))
	data := map[string]any{"target_node_id": v.Target, "conversation_id": v.Conversation, "turn_operation_id": v.Operation, "stop_requested": err == nil}
	return automation.Outcome{Data: data, Summary: data, Accepted: err == nil, Unknown: uncertainNodeChat(err)}, chatError(err)
}

func (a *App) recoverNodeChat(receipt operations.Receipt) *nodeChatReceipt {
	return a.recoverNodeChatContext(context.Background(), receipt)
}

func (a *App) recoverNodeChatContext(ctx context.Context, receipt operations.Receipt) *nodeChatReceipt {
	var ref nodeChatReceipt
	if json.Unmarshal(receipt.Result, &ref) != nil || ref.Target != receipt.Target || ref.Target == a.Config.Get().NodeID || ref.Operation != receipt.NativeID() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, peerReadTimeout)
	defer cancel()
	reply, err := (chatRouter{a}).Call(ctx, roleChatRequest(ref.Target, ref.Role, "queue_item", ref.Conversation, ref.Operation))
	if err != nil || reply.QueueItem == nil || reply.QueueItem.Turn == nil {
		return nil
	}
	turn := reply.QueueItem.Turn
	if turn.Operation != ref.Operation || turn.Conversation != ref.Conversation {
		return nil
	}
	ref.Delivery, ref.Turn = turn.Delivery, turn.ID
	return &ref
}
