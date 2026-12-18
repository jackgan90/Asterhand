package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

func validateNodeName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 80 {
		return i18n.Err("err.app.name_required")
	}
	return nil
}

func nameOnlyChange(before, next config.Config) bool {
	p := before
	p.Name, p.NameDefault = next.Name, next.NameDefault
	return model.Hash(p) == model.Hash(next)
}

// Caller holds a.mu. Both the human form and public settings operations use
// these admission rules before changing model configuration or ordinary fields.
func (a *App) settingsAdmissionLocked(ctx context.Context, before, next config.Config, credentialsChanged bool) (func(), error) {
	nameOnly := !credentialsChanged && nameOnlyChange(before, next)
	if !nameOnly && a.probeRunning {
		return nil, i18n.Err("err.app.wait_probe")
	}
	if a.stopping {
		return nil, i18n.Err("err.app.node_stopping")
	}
	if credentialsChanged || model.Hash(before.LLM) != model.Hash(next.LLM) || before.AgentRuntime != next.AgentRuntime {
		release, _, err := a.acquireFullL1Barrier(ctx)
		return release, err
	}
	return func() {}, nil
}
