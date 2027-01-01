package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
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

// Caller holds a.settingsMu. Both the human form and public settings operations
// use these admission rules before changing model configuration or ordinary fields.
func (a *App) settingsAdmissionLocked(ctx context.Context, before, next config.Config, credentialsChanged bool) (func(), error) {
	nameOnly := !credentialsChanged && nameOnlyChange(before, next)
	if !nameOnly && a.probes.IsRunning() {
		return nil, i18n.Err("err.app.wait_probe")
	}
	if a.Stopping() {
		return nil, i18n.Err("err.app.node_stopping")
	}
	if credentialsChanged || model.Hash(before.LLM) != model.Hash(next.LLM) || before.AgentRuntime != next.AgentRuntime {
		release, _, err := a.acquireFullL1Barrier(ctx)
		return release, err
	}
	return func() {}, nil
}

// Role model menus inherit the node default, even when the roles themselves
// have not changed. Name-only edits do not require another roles.list.
func (a *App) notifyNodeSettings(before, after llm.Selection) {
	a.requestPeerSync()
	if before.Provider != after.Provider || before.Model != after.Model {
		a.notifyRefresh("nodes", "settings", "roles")
	} else {
		a.notifyRefresh("nodes", "settings")
	}
}

// nodeConfigPatch carries the explicit domain fields modified by node settings
// updates (never merging raw JSON maps via reflection). Unrelated fields such
// as ConfigVersion, Roles, RolesRevision, WebSearch, Endpoint, and PeerListen
// remain authoritative on the latest config under Config.Manager's lock.
type nodeConfigPatch struct {
	Name              string
	NameDefault       bool
	LLM               llm.Selection
	AgentRuntime      string
	Configured        bool
	DiagnosticChanged bool
	Identity          *operations.Identity
}

// commitNodeConfigPatch applies patch against the latest config snapshot,
// preserves Publication commit ordering when Identity is provided, and resets
// probe coordinator state whenever the effective execution identity changed.
func (a *App) commitNodeConfigPatch(patch nodeConfigPatch) (config.Config, bool, error) {
	apply := func(latest config.Config) (config.Config, error) {
		latest.Name = patch.Name
		latest.NameDefault = patch.NameDefault
		latest.LLM = patch.LLM
		latest.AgentRuntime = patch.AgentRuntime
		latest.Configured = patch.Configured
		latest.WebSearch = latest.EffectiveWebSearch()
		latest.LocalTools = config.LocalToolPolicy{}
		if patch.DiagnosticChanged {
			latest.InvalidateModelDiagnostic()
		}
		return latest, nil
	}
	var (
		saved config.Config
		err   error
	)
	if patch.Identity != nil {
		saved, err = a.Config.UpdateOperation(*patch.Identity, apply)
	} else {
		saved, err = a.Config.Update(apply)
	}
	current := saved
	published := err == nil
	if patch.Identity != nil {
		current = a.Config.Get()
		published = current.Publication != nil && current.Publication.Identity == *patch.Identity
	}
	if published && a.Management != nil {
		a.updateManagementAppearance(a.Input.Status())
	}
	if published && patch.DiagnosticChanged {
		a.probes.Reset(string(current.DiagnosticStatus()))
	}
	return current, published, err
}
