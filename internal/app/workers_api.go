package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/automation"
)

// Web Coding Workers panel API backed by the same shared workers.Service used by CLI/MCP.
func (a *App) workersAPI(w http.ResponseWriter, r *http.Request) {
	if a.Workers == nil {
		a.fail(w, r, http.StatusServiceUnavailable, automation.Fail("unavailable", "Workers service is unavailable"))
		return
	}
	var method string
	var handle http.HandlerFunc
	switch r.URL.Path {
	case "/api/workers/list":
		method, handle = http.MethodGet, a.workersListAPI
	case "/api/workers/get":
		method, handle = http.MethodGet, a.workersGetAPI
	case "/api/workers/turns":
		method, handle = http.MethodGet, a.workersTurnsAPI
	case "/api/workers/result":
		method, handle = http.MethodGet, a.workersResultAPI
	case "/api/workers/logs":
		method, handle = http.MethodGet, a.workersLogsAPI
	case "/api/workers/action":
		method, handle = http.MethodPost, a.workersActionAPI
	case "/api/workers/close-batch":
		method, handle = http.MethodPost, a.closeWorkerBatch
	case "/api/workers/interactions":
		method, handle = http.MethodGet, a.workersInteractionsAPI
	case "/api/workers/interactions/decide":
		method, handle = http.MethodPost, a.workersDecideAPI
	case "/api/workers/session-auto-approve":
		method, handle = http.MethodPost, a.workersAutoApproveAPI
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != method {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	handle(w, r)
}
