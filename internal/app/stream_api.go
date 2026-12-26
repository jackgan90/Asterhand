package app

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

func (a *App) stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	editorCtx, cancelEditors := context.WithCancel(r.Context())
	defer cancelEditors()
	pages := a.Editors.Commands(editorCtx, "web", r.URL.Query().Get("editor_page"))
	for {
		refresh := a.refreshDone()
		workersCh := a.workersDone()
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: refresh\ndata: %s\n\n", model.Now()); err != nil {
			return
		}
		flusher.Flush()
	waitRefresh:
		for {
			select {
			case <-r.Context().Done():
				return
			case <-refresh:
				break waitRefresh
			case <-workersCh:
				workersCh = a.workersDone()
				http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := fmt.Fprintf(w, "event: workers\ndata: %s\n\n", model.Now()); err != nil {
					return
				}
				flusher.Flush()
			case <-tick.C:
				break waitRefresh
			case msg, ok := <-pages:
				if !ok {
					pages = nil
					continue
				}
				http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := fmt.Fprintf(w, "event: editor\ndata: %s\n\n", compactResult(map[string]any{"node_id": a.Config.Get().NodeID, "request": msg})); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
