package executor

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
)

func chatFingerprint(c config.Config, options openClawOptions, key string) string {
	type roleFP struct {
		ID            string
		ModelOverride string
		Archived      bool
		ToolsEnabled  bool
		ToolsRevision string
	}
	roles := make([]roleFP, 0, len(c.Roles))
	if len(c.Roles) == 0 && c.ConfigVersion < config.CurrentConfigVersion {
		def := c.DefaultRole()
		roles = append(roles, roleFP{
			ID:            def.ID,
			ModelOverride: def.ModelOverride,
			Archived:      def.Archived,
			ToolsEnabled:  def.EffectiveToolsEnabled(),
			ToolsRevision: def.Tools.Revision,
		})
	} else {
		for _, r := range c.Roles {
			roles = append(roles, roleFP{
				ID:            r.ID,
				ModelOverride: r.ModelOverride,
				Archived:      r.Archived,
				ToolsEnabled:  r.EffectiveToolsEnabled(),
				ToolsRevision: r.Tools.Revision,
			})
		}
	}
	return model.Hash(struct {
		Options              openClawOptions
		Provider, Model, Key string
		Roles                []roleFP
	}{options, c.LLM.Provider, c.LLM.Model, model.Digest([]byte(key)), roles})
}

// Connection never submits a model message. Only an explicit connect may
// cold-start the shared runtime or retry a failed startup.
func (r *ConversationRuntime) Connection(ctx context.Context, connect bool) string {
	return r.ConnectionForRole(ctx, config.DefaultRoleID, connect)
}

// ConnectionForRole checks or establishes the chatbridge connection for a
// specific role without invoking the model.
func (r *ConversationRuntime) ConnectionForRole(ctx context.Context, roleID string, connect bool) string {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	descriptor, err := r.DescribeRole(roleID)
	if err != nil || r.ctx.Err() != nil {
		return "unavailable"
	}
	if !descriptor.CanSend {
		// Explicit refresh may retry a read-only history even without a
		// provider credential. A connection check alone never starts it.
		if connect && descriptor.Capabilities.History {
			r.gate <- struct{}{}
			r.failedStartup, r.failedRecovery = "", false
			<-r.gate
		}
		return "unavailable"
	}
	intent := refreshRunning
	if connect {
		intent = startOnDemand
	}
	binding := conversation.Binding{Runtime: "openclaw", Generation: chatBindingID(), Role: roleID}
	process, attempt, err := r.beginStartupFor(ctx, binding, intent)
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
	if process.call(readCtx, chatCommand{Action: action, Binding: binding}, &snapshot) != nil {
		return "unavailable"
	}
	switch snapshot.State {
	case "connecting", "connected":
		return snapshot.State
	default:
		return "unavailable"
	}
}
