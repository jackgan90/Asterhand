package app

import (
	"errors"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// Harness onboarding, external MCP registration, permission switches, and active
// turn overrides remain on the authenticated human Web settings surface per AUTO-19.
func (a *App) harnessesAPI(w http.ResponseWriter, r *http.Request) {
	if a.Harnesses == nil || a.Workers == nil {
		a.fail(w, r, http.StatusServiceUnavailable, automation.Fail("unavailable", "Harness service is unavailable"))
		return
	}
	switch r.URL.Path {
	case "/api/harnesses/status":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.sendHarnessStatus(w, a.Harnesses.Status())
	case "/api/harnesses/policy":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in harnesses.UpdatePolicyInput
		if err := read(w, r, &in); err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		st, err := a.Harnesses.UpdatePolicy(in)
		var confirmation *harnesses.WorkerConfirmation
		if errors.As(err, &confirmation) {
			payload := errorPayload(a.requestLocale(r), err)
			payload["code"] = "dev_worker_confirmation_required"
			payload["nodes"] = confirmation.Nodes
			send(w, http.StatusConflict, payload)
			return
		}
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		a.sendHarnessStatus(w, st)
	case "/api/harnesses/turn-action":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Action string `json:"action"` // cancel | reconcile | resolve
			TurnID string `json:"turn_id"`
			Reason string `json:"reason,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		var (
			turn workers.Turn
			err  error
		)
		switch in.Action {
		case "cancel":
			turn, err = a.Workers.Cancel(r.Context(), in.TurnID, "")
		case "reconcile":
			turn, err = a.Workers.ReconcileTurn(r.Context(), in.TurnID)
		case "resolve":
			if in.Reason == "" {
				in.Reason = "Closed by local human operator"
			}
			turn, err = a.Workers.ResolveTurn(in.TurnID, "human:web", in.Reason)
		default:
			a.fail(w, r, http.StatusBadRequest, automation.Fail("invalid_parameters", "action must be cancel, reconcile, or resolve"))
			return
		}
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		send(w, http.StatusOK, map[string]any{"turn": turn, "active_turns": a.Workers.ActiveTurnsSnapshot()})
	default:
		http.NotFound(w, r)
	}
}

func (a *App) sendHarnessStatus(w http.ResponseWriter, st harnesses.StatusView) {
	// Keep Web-only settings out of the shared harnesses_get/list contract.
	type settingsView struct {
		harnesses.HarnessView
		DesktopPanelEnabled         *bool `json:"desktop_panel_enabled,omitempty"`
		DesktopPanelReviewSupported *bool `json:"desktop_panel_review_supported,omitempty"`
	}
	items := make([]settingsView, len(st.Harnesses))
	for i, h := range st.Harnesses {
		items[i].HarnessView = h
		if h.Capabilities.SupportsDesktopPanel && h.Capabilities.CallerManaged {
			enabled := h.DesktopPanelEnabled
			reviewSupported := h.Capabilities.SupportsDesktopPanelReview
			items[i].DesktopPanelEnabled = &enabled
			items[i].DesktopPanelReviewSupported = &reviewSupported
		}
	}
	payload := map[string]any{
		"revision":     st.Revision,
		"harnesses":    items,
		"active_turns": a.Workers.ActiveTurnsSnapshot(),
	}
	if _, dev := devnodes.Current(); dev {
		payload["development"] = true
	}
	send(w, http.StatusOK, payload)
}
