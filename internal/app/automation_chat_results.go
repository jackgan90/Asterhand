package app

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

type conversationResultsInput struct {
	Conversation string `json:"conversation_id"`
	Role         string `json:"role_id,omitempty"`
	After        int    `json:"after,omitempty" description:"Last received result sequence. Start with 0 and continue with next."`
}

func (a *App) registerChatResults(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "conversation_results",
		Description:   "Read background completion messages for this conversation without starting a model turn",
		Role:          "read",
		ScopeFamily:   automation.ScopeConversations,
		DataSchema:    automation.Schema[conversation.ResultPage](),
		TextProjector: automation.RichMCPText,
	}, func(v conversationResultsInput) string { return v.Conversation }, func(p automation.Principal, v conversationResultsInput) error {
		return p.Require("conversations", v.Conversation)
	}, func(ctx context.Context, call automation.Call, v conversationResultsInput) (automation.Outcome, error) {
		request := a.chatRequestForConversation("results", v.Role, v.Conversation)
		request.Conversation, request.Offset = v.Conversation, v.After
		reply, err := a.Chat.Call(ctx, request)
		if err != nil {
			return automation.Outcome{}, chatError(err)
		}
		return automation.Outcome{Data: reply.Results}, nil
	})
}
