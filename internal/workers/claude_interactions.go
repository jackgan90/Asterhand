package workers

import (
	"encoding/json"
	"fmt"
	"strings"
)

func parseClaudeInteractionRequest(toolName string, input json.RawMessage) InteractionRequest {
	if strings.EqualFold(toolName, "AskUserQuestion") {
		var p struct {
			Questions []struct {
				ID          string `json:"id"`
				Header      string `json:"header"`
				Question    string `json:"question"`
				MultiSelect bool   `json:"multiSelect"`
				Options     []struct {
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(input, &p)
		qs := make([]InteractionQuestion, 0, len(p.Questions))
		for i, q := range p.Questions {
			id := firstNonEmptyStr(q.ID, q.Question, fmt.Sprintf("q%d", i+1))
			opts := make([]InteractionOption, 0, len(q.Options))
			for _, o := range q.Options {
				opts = append(opts, InteractionOption{Label: o.Label, Description: o.Description})
			}
			qs = append(qs, InteractionQuestion{
				ID:       id,
				Header:   q.Header,
				Question: q.Question,
				Multi:    q.MultiSelect,
				IsOther:  true,
				Options:  opts,
			})
		}
		summary := "Claude Code asked a question"
		if len(qs) > 0 && strings.TrimSpace(qs[0].Question) != "" {
			summary = truncateSummary(qs[0].Question, 160)
		}
		return InteractionRequest{
			Kind:      InteractionInput,
			ToolName:  toolName,
			Summary:   summary,
			Questions: qs,
		}
	}

	var fields struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		FilePath    string `json:"file_path"`
		Path        string `json:"path"`
		URL         string `json:"url"`
	}
	_ = json.Unmarshal(input, &fields)
	var paths []string
	if fields.FilePath != "" {
		paths = append(paths, fields.FilePath)
	}
	if fields.Path != "" && fields.Path != fields.FilePath {
		paths = append(paths, fields.Path)
	}
	_, toolDesc := summarizeClaudeToolUse(toolName, input)
	summary := firstNonEmptyStr(toolDesc, fields.Description, truncateSummary(fields.Command, 160), fields.URL, toolName)
	return InteractionRequest{
		Kind:     InteractionApproval,
		ToolName: toolName,
		Summary:  truncateSummary(summary, 160),
		Command:  fields.Command,
		Paths:    paths,
		Reason:   fields.Description,
	}
}

func buildClaudeInteractionReply(toolName string, origInput json.RawMessage, req InteractionRequest, dec InteractionDecision) (map[string]any, bool) {
	if strings.EqualFold(toolName, "AskUserQuestion") {
		if dec.Decision == DecisionCancelTurn {
			return map[string]any{
				"behavior":  "deny",
				"message":   firstNonEmptyStr(dec.Message, "User cancelled the turn"),
				"interrupt": true,
			}, true
		}
		updated := map[string]any{}
		_ = json.Unmarshal(origInput, &updated)
		ansMap := map[string]string{}
		for _, q := range req.Questions {
			vals := dec.Answers[q.ID]
			if len(vals) == 0 {
				vals = dec.Answers[q.Question]
			}
			val := strings.Join(vals, ", ")
			if val == "" {
				val = strings.TrimSpace(dec.Text)
			}
			if q.Question != "" {
				ansMap[q.Question] = val
			}
			if q.ID != "" {
				ansMap[q.ID] = val
			}
		}
		if len(ansMap) == 0 && strings.TrimSpace(dec.Text) != "" {
			ansMap["answer"] = strings.TrimSpace(dec.Text)
		}
		updated["answers"] = ansMap
		return map[string]any{
			"behavior":     "allow",
			"updatedInput": updated,
		}, false
	}

	switch dec.Decision {
	case DecisionAllowOnce, DecisionAllowSession:
		var updated any
		if len(origInput) > 0 {
			_ = json.Unmarshal(origInput, &updated)
		}
		if updated == nil {
			updated = map[string]any{}
		}
		return map[string]any{
			"behavior":     "allow",
			"updatedInput": updated,
		}, false
	case DecisionDeny:
		return map[string]any{
			"behavior":  "deny",
			"message":   firstNonEmptyStr(dec.Message, "User denied this tool invocation; continue with a safer alternative if possible."),
			"interrupt": false,
		}, false
	default:
		return map[string]any{
			"behavior":  "deny",
			"message":   firstNonEmptyStr(dec.Message, "Turn cancelled by user"),
			"interrupt": true,
		}, true
	}
}
