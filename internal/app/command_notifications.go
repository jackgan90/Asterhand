package app

import (
	"context"
	"net/url"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/notifications"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/platform/shellopen"
	"github.com/jackgan90/Asterhand/internal/quickinput"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func (a *App) prepareCommandNotifications(runs *localcommands.RunManager) {
	a.Notifications = notifications.New(quickinput.NewNotificationPresenter(a.Config.Home), a.openNotification)
	runs.SetCompletionObserver(func(c localcommands.Completion) {
		a.Notifications.Enqueue(notifications.Completion{CommandID: c.CommandID, RunID: c.RunID, Name: c.Name,
			Result: c.Result, Reason: c.Reason, Started: c.Started, Ended: c.Ended, Elapsed: c.Elapsed})
	})
}

const (
	// Keep notification frames comfortably inside hostipc.MaxFrameBytes (128 KiB)
	// while delivering full commands up to notifwire.MaxWorkerCommandBytes (32 KiB).
	popupItemBudgetBytes     = notifwire.MaxWorkerCommandBytes
	popupSnapshotBudgetBytes = 96 << 10
)

func buildNotificationWorkerInteractions(details []workers.InteractionDetails) []notifications.WorkerInteraction {
	items := make([]notifications.WorkerInteraction, 0, min(len(details), notifwire.MaxWorkerInteractions))
	remaining := popupSnapshotBudgetBytes
	for _, d := range details {
		if len(items) >= notifwire.MaxWorkerInteractions {
			break
		}
		v := d.InteractionView
		qs := make([]notifications.WorkerQuestion, 0, len(v.Questions))
		for _, q := range v.Questions {
			opts := make([]notifications.WorkerOption, 0, len(q.Options))
			for _, o := range q.Options {
				opts = append(opts, notifications.WorkerOption{Label: o.Label, Description: o.Description})
			}
			qs = append(qs, notifications.WorkerQuestion{
				ID: q.ID, Header: q.Header, Question: q.Question, Multi: q.Multi,
				IsOther: q.IsOther, IsSecret: q.IsSecret, Required: q.Required, Options: opts,
			})
		}
		var paths []string
		if len(d.ReadPaths) == 0 && len(d.WritePaths) == 0 {
			paths = append([]string(nil), v.Paths...)
		}
		item := notifications.WorkerInteraction{
			RequestID:        v.RequestID,
			Kind:             v.Kind,
			WorkerID:         v.WorkerID,
			WorkerAlias:      v.WorkerAlias,
			WorkspaceRoot:    v.WorkspaceRoot,
			HarnessID:        v.HarnessID,
			TurnID:           v.TurnID,
			ToolName:         v.ToolName,
			Summary:          v.Summary,
			Command:          v.Command,
			Workdir:          d.Workdir,
			Paths:            paths,
			ReadPaths:        append([]string(nil), d.ReadPaths...),
			WritePaths:       append([]string(nil), d.WritePaths...),
			NetworkRequested: d.NetworkRequested,
			NetworkTarget:    d.NetworkTarget,
			ScopeIncomplete:  d.ScopeIncomplete,
			DetailsTruncated: v.DetailsTruncated,
			Reason:           v.Reason,
			RiskLevel:        v.RiskLevel,
			HardRedline:      v.HardRedline,
			OutsideWorkspace: v.OutsideWorkspace,
			AllowSessionOK:   v.AllowSessionOK,
			EscalationNote:   v.EscalationNote,
			ExplicitRequired: v.ExplicitRequired,
			Questions:        qs,
		}
		if len(item.Summary) > notifwire.MaxWorkerSummaryBytes {
			item.Summary = truncateWaitText(item.Summary, notifwire.MaxWorkerSummaryBytes-3)
			item.DetailsTruncated = true
		}
		budget := min(popupItemBudgetBytes, remaining)
		if budget < 4<<10 {
			budget = 4 << 10
		}
		if serializedJSONBytes(item) > budget || len(item.Command) > notifwire.MaxWorkerCommandBytes {
			fitNotificationInteraction(&item, budget)
		}
		size := serializedJSONBytes(item)
		if len(items) > 0 && size > remaining {
			break
		}
		remaining -= size
		items = append(items, item)
	}
	return items
}

func fitNotificationInteraction(item *notifications.WorkerInteraction, budget int) {
	if len(item.ReadPaths) > 0 || len(item.WritePaths) > 0 || len(item.Paths) > 0 {
		item.ReadPaths = nil
		item.WritePaths = nil
		item.Paths = nil
		item.DetailsTruncated = true
	}
	if serializedJSONBytes(item) <= budget {
		return
	}
	for (serializedJSONBytes(item) > budget || len(item.Command) > notifwire.MaxWorkerCommandBytes) && len(item.Command) > 256 {
		item.DetailsTruncated = true
		item.Command = truncateWaitText(item.Command, len(item.Command)/2)
	}
	if serializedJSONBytes(item) > budget && len(item.Reason) > 256 {
		item.Reason = truncateWaitText(item.Reason, 256)
		item.DetailsTruncated = true
	}
	if serializedJSONBytes(item) > budget && len(item.Summary) > 256 {
		item.Summary = truncateWaitText(item.Summary, 256)
		item.DetailsTruncated = true
	}
}

func (a *App) wireWorkerNotifications() {
	if a.Workers == nil || a.Notifications == nil {
		return
	}
	a.Workers.SetInteractionDetailsObserver(func(details []workers.InteractionDetails) {
		a.Notifications.SetWorkerInteractions(buildNotificationWorkerInteractions(details))
		a.notifyWorkers()
	})
	a.Notifications.SetWorkerActionHandler(func(act notifications.WorkerActionEvent) {
		_, _ = a.Workers.DecideInteractionHuman(act.RequestID, workers.InteractionDecision{
			Decision: act.Decision,
			Text:     act.Text,
			Answers:  act.Answers,
		})
	})
}

func (a *App) openNotification(ctx context.Context, card notifications.Card) string {
	if a.Stopping() {
		return "err.app.node_stopping"
	}
	var err error
	if card.Count > 0 {
		address := a.Address()
		if address == "" {
			return "err.app.web_not_ready"
		}
		fragment := url.Values{"login": {a.loginToken}, "commands": {""}}
		err = shellopen.Open("http://" + address + "/#" + fragment.Encode())
	} else {
		if _, e := a.Commands.Get(card.CommandID); e != nil {
			return "err.localcmd.deleted_refresh"
		}
		if a.Commands.Run(card.CommandID, card.RunID) == nil {
			return "err.localcmd.run_changed"
		}
		if a.CommandLogs == nil {
			return "err.localcmd.log_window_failed"
		}
		err = a.CommandLogs.Open(quickinput.WithLogRun(ctx, card.RunID), card.CommandID)
	}
	if err == nil {
		return ""
	}
	// Notifications never display raw native errors, paths or credential URLs.
	return "err.localcmd.log_window_failed"
}

func (a *App) updateDesktopAppearance(st quickinput.Status) {
	if a.CommandLogs != nil {
		a.CommandLogs.Update(st.Desired.Theme, st.EffectiveLocale)
	}
	if a.Notifications != nil {
		a.Notifications.Update(st.Desired.Theme, st.EffectiveLocale)
	}
}

func (a *App) notificationStatus() notifications.Status {
	if a.Notifications == nil {
		return notifications.Status{State: "unsupported"}
	}
	return a.Notifications.Status()
}
