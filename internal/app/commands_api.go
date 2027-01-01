package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
)

// commandsAPI is only reachable after the normal local session/Origin/CSRF
// checks. There is deliberately no HTTP launch route or remote API equivalent.
func (a *App) commandsAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/local-commands/delete-batch" && r.Method == http.MethodPost {
		a.deleteCommandBatch(w, r)
		return
	}
	if r.URL.Path == "/api/local-commands/browse" && r.Method == http.MethodPost {
		a.browseCommandScript(w, r)
		return
	}
	var result any
	var err error
	switch {
	case r.URL.Path == "/api/local-commands" && r.Method == http.MethodGet:
		result, err = a.commandDirectory(r.URL.Query())
	case r.URL.Path == "/api/local-commands/state" && r.Method == http.MethodGet && r.URL.Query().Has("ids"):
		result, err = a.commandStates(r.URL.Query()["ids"])
	case r.URL.Path == "/api/local-commands/state" && r.Method == http.MethodGet:
		result = map[string]any{"runs": a.Commands.RunStates(), "managed_available": a.Commands.ManagedAvailable(), "notifications": a.notificationStatus()}
	case (r.URL.Path == "/api/local-commands/stop" || r.URL.Path == "/api/local-commands/stop-all" || r.URL.Path == "/api/local-commands/logs") && r.Method == http.MethodPost:
		var input commandRunInput
		if err = readCommand(w, r, &input); err == nil {
			op := map[string]string{"/api/local-commands/stop": "stop", "/api/local-commands/stop-all": "stop_all", "/api/local-commands/logs": "logs"}[r.URL.Path]
			result, err = a.commandRunAction(r.Context(), op, input)
		}
	case r.URL.Path == "/api/local-commands" && r.Method == http.MethodPost:
		var input struct {
			commandSaveInput
			CatalogRevision string `json:"revision"`
		}
		if err = readCommand(w, r, &input); err == nil {
			if input.CatalogRevision != "" && input.Operation == "" && input.Revision == "" {
				result, err = a.Commands.Save(localcommands.Mutation{Command: input.Command, Revision: input.CatalogRevision})
				if err == nil {
					a.notifyRefresh("commands")
				}
			} else if input.CatalogRevision != "" {
				err = commandswire.FailKey("invalid", "err.localcmd.invalid_wire_req")
			} else {
				result, err = a.saveHumanCommand(r.Context(), a.Automation.Registry.DispatchHuman, input.commandSaveInput)
			}
		}
	case r.URL.Path == "/api/local-commands/delete" && r.Method == http.MethodPost:
		var input struct {
			commandDeleteInput
			CatalogRevision string `json:"revision"`
		}
		if err = readCommand(w, r, &input); err == nil {
			if input.CatalogRevision != "" && input.Operation == "" && input.Revision == "" {
				result, err = a.Commands.Delete(input.ID, input.CatalogRevision)
				if err == nil {
					a.notifyRefresh("commands")
				}
			} else if input.CatalogRevision != "" {
				err = commandswire.FailKey("invalid", "err.localcmd.invalid_wire_req")
			} else {
				result, err = a.deleteHumanCommand(r.Context(), a.Automation.Registry.DispatchHuman, input.commandDeleteInput)
			}
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		a.commandFailure(w, r, err)
		return
	}
	send(w, http.StatusOK, result)
}

func (a *App) commandDirectory(query url.Values) (any, error) {
	if query.Has("id") {
		return a.commandDetail(query.Get("id"))
	}
	if !query.Has("page") && !query.Has("offset") && !query.Has("limit") && !query.Has("revision") {
		return a.Commands.Snapshot()
	}
	offset, err := queryNumber(query, "offset", 0)
	if err != nil {
		return nil, err
	}
	limit, err := queryNumber(query, "limit", 0)
	if err != nil {
		return nil, err
	}
	return a.Commands.ListPage(query.Get("revision"), offset, limit)
}

func queryNumber(query url.Values, key string, fallback int) (int, error) {
	if !query.Has(key) {
		return fallback, nil
	}
	n, err := strconv.Atoi(query.Get(key))
	if err != nil {
		return 0, i18n.Err("err.management.protocol")
	}
	return n, nil
}

func (a *App) commandFailure(w http.ResponseWriter, r *http.Request, err error) {
	public := localcommands.Failure(err).Error
	var failure *automation.Error
	if errors.As(err, &failure) {
		key := failure.MessageKey
		if key == "" {
			key = "err.management.failed"
		}
		public = commandswire.FailKey(failure.Code, key, failure.Args)
	}
	if public.MessageKey == "err.management.protocol" || public.MessageKey == "web.management.too_large" {
		public.Code = "invalid"
	}
	status := http.StatusBadRequest
	if public.Code == "conflict" || public.Code == "name_conflict" {
		status = http.StatusConflict
	}
	if public.Code == "configuration" || public.Code == "unavailable" {
		status = http.StatusServiceUnavailable
	}
	msg := i18n.LocalizeMessage(a.requestLocale(r), public.MessageKey, public.MessageArgs, public.Message)
	payload := map[string]any{"error": msg, "code": public.Code}
	if public.MessageKey != "" {
		payload["message_key"] = public.MessageKey
	}
	if len(public.MessageArgs) > 0 {
		payload["message_args"] = i18n.CloneArgs(public.MessageArgs)
	}
	send(w, status, payload)
}

func readCommand(w http.ResponseWriter, r *http.Request, value any) error {
	limit := ipc.MaxRequestBytes
	if r.URL.Path == "/api/local-commands" {
		limit = ipc.MaxCommandBytes
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil {
		return i18n.Err("web.management.too_large")
	}
	if len(raw) == 0 {
		return i18n.Err("err.management.protocol")
	}
	return decodeManagement(raw, value)
}

func (a *App) commandCall(ctx context.Context, request commandswire.Request) commandswire.Response {
	if err := request.Validate(); err != nil {
		return localcommands.Failure(err)
	}
	if a.Stopping() {
		return localcommands.Failure(i18n.Err("err.app.node_stopping"))
	}
	switch request.Action {
	case "list":
		return a.Commands.List(request)
	case "launch":
		return a.Commands.Launch(ctx, request.ID, request.Revision)
	case "status":
		run := a.Commands.Run(request.ID, request.RunID)
		if run == nil && request.RunID != "" {
			return localcommands.Failure(commandswire.FailKey("conflict", "err.localcmd.run_changed"))
		}
		data, _ := json.Marshal(run)
		return commandswire.Response{Run: data}
	case "runs":
		data, _ := json.Marshal(a.Commands.Runs(request.ID))
		return commandswire.Response{Runs: data}
	case "stop_all":
		if err := a.Commands.StopRuns(request.ID, request.RunIDs); err != nil {
			return localcommands.Failure(err)
		}
		return commandswire.Response{}
	case "stop":
		run, err := a.Commands.StopRun(request.ID, request.RunID)
		if err != nil {
			return localcommands.Failure(err)
		}
		data, _ := json.Marshal(run)
		return commandswire.Response{Run: data}
	case "read_log", "tail_log":
		cursor := request.Cursor
		if request.Action == "tail_log" {
			cursor = -1
		}
		page, err := a.Commands.ReadLog(request.ID, request.RunID, cursor, request.NodeID, request.Before)
		if err != nil {
			return localcommands.Failure(err)
		}
		data, _ := json.Marshal(page)
		return commandswire.Response{Log: data}
	case "logs":
		if err := a.openCommandLogs(ctx, request.ID); err != nil {
			return localcommands.Failure(err)
		}
		return commandswire.Response{}
	case "settings":
		// The Quick Input home button uses an empty ID. A missing script
		// and desktop_open both address the existing command editor.
		target := activation.Target{}
		if request.ID != "" {
			target = activation.Target{View: "commands", CommandID: request.ID}
		}
		if err := a.openManagement(target); err != nil {
			return localcommands.Failure(err)
		}
	}
	return commandswire.Response{}
}

func (a *App) openCommandLogs(ctx context.Context, id string) error {
	if !commandswire.ValidID(id) {
		return i18n.Err("err.localcmd.invalid_wire_req")
	}
	if a.Commands.CurrentRun(id) == nil {
		return i18n.Err("err.localcmd.no_run")
	}
	if a.CommandLogs == nil {
		return i18n.Err("err.localcmd.log_window_failed")
	}
	return a.CommandLogs.Open(ctx, id)
}
