package app

import (
	"encoding/json"
	"strconv"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func chatTaskSummary(ref chatTaskReference) map[string]any {
	out := map[string]any{}
	if j := ref.route; j != nil {
		out["task_id"], out["route_state"], out["effective_state"] = j.ID, j.State, j.State
		out["target_node_id"], out["project_id"], out["created"] = taskTarget(*j), j.Request.ProjectID, j.Created
		if j.Request.Mode == "route" {
			out["route_job_id"] = j.ID
		}
	}
	if o := ref.outbox; o != nil {
		if ref.route == nil {
			out["task_id"] = o.ID
		}
		out["outbox_id"], out["delivery_state"], out["effective_state"] = o.ID, o.State, o.State
		out["target_node_id"], out["project_id"], out["cancel_requested"] = o.PeerID, o.Request.ProjectID, o.Cancel
	}
	if j := ref.executed(); j != nil {
		if j.Request.Mode != "route" {
			out["execution_job_id"] = j.ID
		}
		out["effective_state"], out["attempt"], out["interaction"] = j.State, j.Attempt, interactionSummary(j.Interaction)
		out["execution_outcome"], out["artifact_count"] = j.Execution, len(j.Artifacts)
	}
	return out
}

func (a *App) chatTaskList(v workspace.PlatformArgs) (any, error) {
	kind := v.String("kind")
	if kind == "auto" {
		kind = "job"
	}
	binding := []string{"chat-task-list", kind}
	_, before, err := platformOffset(v.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	records, next, err := a.Store.PageRows(kind, before, v.Int("limit"))
	if err != nil {
		return nil, err
	}
	rows := make([]platformRow, 0, len(records))
	for _, record := range records {
		var ref chatTaskReference
		if kind == "job" {
			var j model.Job
			if err = json.Unmarshal(record.Body, &j); err != nil {
				return nil, err
			}
			ref = chatTaskReference{route: &j}
			if j.Request.Mode == "route" {
				ref, err = a.chatTaskLoad("auto", j.ID)
				if err != nil {
					return nil, err
				}
			}
		} else {
			var o model.Outbox
			if err = json.Unmarshal(record.Body, &o); err != nil {
				return nil, err
			}
			ref.outbox = &o
		}
		rows = append(rows, platformRow{chatTaskSummary(ref), strconv.FormatInt(record.RowID, 10)})
	}
	return platformPage(map[string]any{"kind": kind}, "items", "next_cursor", "truncated", rows, next != 0, func(after string) string {
		return automation.EncodeCursor(binding, "", after)
	})
}

func (a *App) chatTaskGet(ref chatTaskReference, v workspace.PlatformArgs) (any, error) {
	out := chatTaskSummary(ref)
	part := v.String("part")
	if part != "" && part != "summary" {
		return chatTaskPart(ref, v, out)
	}
	j := ref.executed()
	if j != nil {
		out["result_preview"], out["error_preview"] = platformPreview(j.Result, 2048), platformPreview(j.Error, 2048)
		if j.Interaction != nil {
			out["question_preview"] = platformPreview(j.Interaction.Question, 2048)
		}
	} else if ref.outbox != nil {
		out["error_preview"] = platformPreview(ref.outbox.Error, 2048)
	}
	if ref.outbox != nil {
		if ref.outbox.Error != "" {
			out["delivery_error"] = platformPreview(ref.outbox.Error, 512)
		}
		answer, err := a.latestChatAnswer(ref.outbox.ID)
		if err != nil {
			return nil, err
		}
		if answer != nil {
			out["answer_delivery"] = map[string]any{"state": answer.State, "error": platformPreview(answer.Error, 512)}
		}
	}
	if !workspace.PlatformJSONFits(out) {
		out["truncated"] = true
		for _, key := range []string{"result_preview", "error_preview", "question_preview"} {
			if preview, ok := out[key].(string); ok {
				out[key] = platformPreview(preview, 1024)
			}
		}
	}
	return out, nil
}

func (a *App) latestChatAnswer(outboxID string) (*pendingAnswer, error) {
	var before int64
	for {
		rows, next, err := a.Store.Page("answer-outbox", before, 50)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var answer pendingAnswer
			if err := json.Unmarshal(row, &answer); err != nil {
				return nil, err
			}
			if answer.OutboxID == outboxID {
				return &answer, nil
			}
		}
		if next == 0 {
			return nil, nil
		}
		before = next
	}
}

func chatTaskPart(ref chatTaskReference, v workspace.PlatformArgs, out map[string]any) (any, error) {
	part := v.String("part")
	j := ref.executed()
	if j == nil {
		j = ref.route
	}
	var jobID string
	var sequence int64
	var text string
	var artifacts []model.Artifact
	if j != nil {
		jobID, sequence, artifacts = j.ID, j.Seq, j.Artifacts
		switch part {
		case "goal":
			text = j.Request.Goal
		case "result":
			text = j.Result
		case "error":
			text = j.Error
		case "question":
			if j.Interaction != nil {
				text = j.Interaction.Question
			}
		}
	}
	if ref.outbox != nil && ref.outbox.Job == nil {
		if part == "goal" {
			text = ref.outbox.Request.Goal
		}
		if part == "error" {
			text = ref.outbox.Error
		}
	}
	binding := []string{"chat-task-part", v.String("kind"), v.String("task_id"), part}
	revision := model.Hash([]any{jobID, sequence, text, len(artifacts)})
	c, offset, err := platformOffset(v.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	if c.Revision != "" && c.Revision != revision {
		return nil, platformError("conflict")
	}
	cursor := func(after string) string { return automation.EncodeCursor(binding, revision, after) }
	out["part"], out["revision"] = part, revision
	if part == "artifacts" {
		if offset > int64(len(artifacts)) {
			return nil, platformError("invalid_cursor")
		}
		end := min(len(artifacts), int(offset)+25)
		rows := make([]platformRow, 0, end-int(offset))
		for i := int(offset); i < end; i++ {
			item := artifacts[i]
			item.Preview = platformPreview(item.Preview, 2048)
			rows = append(rows, platformRow{item, strconv.Itoa(i + 1)})
		}
		return platformPage(out, "items", "next_cursor", "truncated", rows, end < len(artifacts), cursor)
	}
	if offset > int64(len(text)) {
		return nil, platformError("invalid_cursor")
	}
	partText, _, err := textFragment(text, int(offset), 8192)
	if err != nil {
		return nil, err
	}
	return fitPlatformText(partText, 8192, func(prefix string) any {
		end := int(offset) + len(prefix)
		complete := end == len(text)
		out["text"], out["offset"], out["complete"], out["truncated"] = prefix, offset, complete, !complete
		if complete {
			delete(out, "next_cursor")
		} else {
			out["next_cursor"] = cursor(strconv.Itoa(end))
		}
		return out
	})
}
