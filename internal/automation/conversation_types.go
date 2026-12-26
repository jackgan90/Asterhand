package automation

import "strings"

type ConversationTarget struct {
	Role string `json:"role_id,omitempty"`
}
type ConversationID struct {
	ID   string `json:"conversation_id"`
	Role string `json:"role_id,omitempty"`
}
type ConversationList struct {
	RelationNode string `json:"relation_node_id,omitempty" description:"Filter by originating node. Use this node for local-only chats."`
	Membership   string `json:"membership,omitempty" enum:"current,former" description:"former for conversations from past group memberships, current to exclude them. Omit for all."`
	Role         string `json:"role_id,omitempty"`
	Cursor       string `json:"cursor,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	IncludeEmpty bool   `json:"include_empty,omitempty" description:"Include empty conversations that have no accepted or queued messages (default false)"`
}
type ConversationSend struct {
	AttachmentIDs []string `json:"attachment_ids,omitempty" description:"Up to four ordered IDs from conversations_file_upload or conversations_image_upload. Do not combine with image_ids."`
	JoinShared    bool     `json:"join_shared,omitempty" description:"Required for each send into a received shared conversation. Its origin can read the message and reply."`
	ImageIDs      []string `json:"image_ids,omitempty" description:"Up to four ordered image IDs from conversations_image_upload"`
	Quality       string   `json:"quality,omitempty" description:"auto, low or high"`
	ID            string   `json:"conversation_id"`
	Role          string   `json:"role_id,omitempty"`
	Text          string   `json:"text,omitempty" description:"Required unless attachments are supplied."`
	Mode          string   `json:"mode,omitempty" description:"message (default) or quoted_command, matching the UI's Send as text action"`
}
type TurnInput struct {
	Conversation string `json:"conversation_id"`
	Operation    string `json:"turn_operation_id"`
	Role         string `json:"role_id,omitempty"`
}
type TurnWait struct {
	Conversation string `json:"conversation_id"`
	Operation    string `json:"turn_operation_id"`
	Role         string `json:"role_id,omitempty"`
	Seconds      int    `json:"timeout_seconds,omitempty"`
}
type MessagesList struct {
	Conversation string `json:"conversation_id"`
	Role         string `json:"role_id,omitempty"`
	Cursor       string `json:"cursor,omitempty"`
}
type MessageInput struct {
	Conversation string `json:"conversation_id"`
	Role         string `json:"role_id,omitempty"`
	Message      string `json:"message_id"`
	Cursor       string `json:"cursor,omitempty"`
}

// SendText normalizes the public send mode for local and paired chat.
func SendText(mode, text string) (string, error) {
	switch mode {
	case "", "message":
		return text, nil
	case "quoted_command":
		return QuoteCommand(text), nil
	default:
		return "", Fail("invalid_parameters", "Unknown send mode")
	}
}

// QuoteCommand matches quickinput/assets/command-model.mjs quotedCommand.
func QuoteCommand(text string) string {
	longest, current := 0, 0
	for _, r := range text {
		if r == '`' {
			current++
			longest = max(longest, current)
		} else {
			current = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "text\n" + text + "\n" + fence
}
