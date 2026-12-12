package app

import (
	"fmt"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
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

func describeWorkerAutomationResults(r *automation.Registry) {
	r.DescribeData("workers_create", automation.Schema[workers.Worker]())
	r.DescribeData("workers_list", automation.Schema[workerListView]())
	r.DescribeData("workers_get", automation.Schema[workerGetView]())
	r.DescribeData("workers_turns", automation.Schema[workerTurnsView]())
	r.DescribeData("workers_send", automation.Schema[workers.Turn]())
	r.DescribeData("workers_wait", automation.Schema[workerWaitView]())
	r.DescribeData("workers_wait_any", automation.Schema[workerWaitAnyView]())
	r.DescribeData("workers_steer", automation.Schema[workerSteerView]())
	r.DescribeData("workers_reply", automation.Schema[workerReplyView]())
	r.DescribeData("workers_result", automation.Schema[workers.ResultPage]())
	r.DescribeData("workers_logs", automation.Schema[workerLogsView]())
	r.DescribeData("workers_cancel", automation.Schema[workers.Turn]())
	r.DescribeData("workers_close", automation.Schema[workers.Worker]())
	r.DescribeData("workers_resolve", automation.Schema[workers.Turn]())
}
