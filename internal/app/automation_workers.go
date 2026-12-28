package app

import (
	"fmt"

	"github.com/jackgan90/Asterhand/internal/automation"
)

func optionalIntRange(opt automation.OptionalInt, name string, def, min, max int) (int, error) {
	if !opt.Set {
		return def, nil
	}
	if opt.Value < min || opt.Value > max {
		return 0, automation.Fail("invalid_parameters", fmt.Sprintf("%s must be between %d and %d", name, min, max))
	}
	return opt.Value, nil
}

func scopeWorkers(p automation.Principal, target string) error {
	return p.Require("workers", target)
}

func (a *App) registerAutomationWorkers(r *automation.Registry) {
	a.registerDesktopPanel(r)
	a.registerWorkerCreate(r)
	a.registerWorkerList(r)
	a.registerWorkerGet(r)
	a.registerWorkerTurns(r)
	a.registerWorkerSend(r)
	a.registerWorkerWait(r)
	a.registerWorkerWaitAny(r)
	a.registerWorkerResult(r)
	a.registerWorkerLogs(r)
	a.registerWorkerCancel(r)
	a.registerWorkerClose(r)
	a.registerWorkerSteer(r)
	a.registerWorkerReply(r)
	a.registerWorkerResolve(r)
}
