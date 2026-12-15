package executor

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func chatFingerprint(c config.Config, options openClawOptions, key string) string {
	return model.Hash(struct {
		Options              openClawOptions
		Provider, Model, Key string
		ToolsEnabled         bool
		ToolsRevision        string
	}{options, c.LLM.Provider, c.LLM.Model, model.Digest([]byte(key)), c.LocalTools.Enabled, c.LocalTools.Revision})
}

// Connection never submits a model message. Only an explicit connect may
// cold-start the shared runtime or retry a failed startup.
func (r *ConversationRuntime) Connection(ctx context.Context, connect bool) string {
	descriptor, err := r.Describe()
	if err != nil || !descriptor.CanSend || r.ctx.Err() != nil {
		return "unavailable"
	}
	intent := refreshRunning
	if connect {
		intent = startOnDemand
	}
	process, attempt, err := r.beginStartupFor(ctx, conversation.Binding{Runtime: "openclaw", Generation: chatBindingID()}, intent)
	if err != nil {
		return "unavailable"
	}
	if attempt != nil {
		return "connecting"
	}
	snapshot := struct {
		State string `json:"state"`
	}{}
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	action := "connection"
	if connect {
		action = "connect"
	}
	if process.call(readCtx, chatCommand{Action: action}, &snapshot) != nil {
		return "unavailable"
	}
	switch snapshot.State {
	case "connecting", "connected":
		return snapshot.State
	default:
		return "unavailable"
	}
}
