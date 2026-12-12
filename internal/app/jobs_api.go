package app

import (
	"net/http"

	"github.com/jackgan90/Asterhand/internal/model"
)

func (a *App) jobsAPI(w http.ResponseWriter, r *http.Request) {
	reqLocale := a.requestLocale(r)
	if r.Method == "GET" {
		var jobs []model.Job
		if err := a.Store.List("job", &jobs); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		for idx := range jobs {
			jobs[idx] = localizeJob(reqLocale, jobs[idx])
		}
		send(w, 200, jobs)
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var req model.Request
	if err := read(w, r, &req); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	if req.Target == "" {
		req.Target = a.Config.Get().NodeID
	}
	req.Mode = "route"
	j, err := a.submitTask(req, "")
	if err != nil {
		failAdmission(w, reqLocale, req, err)
		return
	}
	send(w, 202, localizeJob(reqLocale, j))
}

func (a *App) outboxAPI(w http.ResponseWriter, r *http.Request, reqLocale string) {
	var out []model.Outbox
	if err := a.Store.List("outbox", &out); err != nil {
		a.fail(w, r, 500, err)
		return
	}
	for idx := range out {
		out[idx] = localizeOutbox(reqLocale, out[idx])
	}
	send(w, 200, out)
}
