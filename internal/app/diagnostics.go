package app

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func (a *App) probeSnapshot(locale string) map[string]any {
	return a.probes.Snapshot(locale, func() string {
		return string(a.Config.Get().DiagnosticStatus())
	})
}

// The human button and automation share admission and execution. A durable
// acceptance record precedes the model call; recovery only reads that record.
func (a *App) startProbe(identity *operations.Identity, check func() error) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if a.probes.IsRunning() {
		return i18n.Err("err.app.probe_running")
	}
	var state *operations.State
	token := model.ID()
	err := a.shutdown.Admit(func() error {
		if a.probes.IsRunning() {
			return i18n.Err("err.app.probe_running")
		}
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		if identity != nil {
			state = &operations.State{Identity: *identity, Instance: a.Automation.Registry.Instance, Updated: time.Now().UnixMilli(), Data: compactResult(map[string]string{"state": "running"})}
			if err := a.Store.SaveAutomationState(*state); err != nil {
				return err
			}
		}
		if !a.probes.Begin(token) {
			return i18n.Err("err.app.probe_running")
		}
		a.shutdown.Add(1)
		return nil
	})
	if err != nil {
		if errors.Is(err, errNodeStopping) {
			return i18n.Err("err.app.node_stopping")
		}
		return err
	}
	go a.executeProbe(token, state)
	return nil
}

func (a *App) executeProbe(token string, state *operations.State) {
	defer a.shutdown.DoneTask()
	baseCtx, _ := a.shutdown.LifetimeContext()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
	defer cancel()
	_, err := a.diagnosticExecutor.Execute(ctx, executor.Run{ID: model.ID(), Mode: "probe", Callback: "http://" + a.webAddress + "/internal/tool", Token: token, Goal: "Call asterhand_probe exactly once to check this node. This tool has no side effects. Then reply with a short readiness confirmation. Do not use any other tools."})
	called := a.probes.ConsumeToken(token)
	if err == nil && !called {
		err = i18n.Err("err.app.probe_tool_not_called")
	}
	_, saveErr := a.Config.Update(func(latest config.Config) (config.Config, error) {
		latest.ModelVerified = err == nil
		if err == nil {
			latest.ModelDiagnostic, latest.VerifiedBundle, latest.VerifiedExecution = config.DiagnosticPassed, executor.BundleIdentity(), executor.ExecutionIdentity(latest)
		} else {
			latest.ModelDiagnostic = config.DiagnosticFailed
		}
		return latest, nil
	})
	if saveErr != nil {
		err = saveErr
	}
	status, key := a.probes.Complete(err)
	if state != nil {
		// Store stable status and translation metadata, not runtime error text
		// which can contain paths or a provider's response.
		state.Data = compactResult(map[string]string{"state": status, "message_key": key})
		state.Complete, state.Updated = true, time.Now().UnixMilli()
		_ = a.Store.SaveAutomationState(*state)
	}
}
