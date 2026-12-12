package workers

import (
	"encoding/json"
	"strconv"
	"strings"
)

func summarizeACPToolCall(title string, rawInput json.RawMessage) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "tool"
	}
	if len(rawInput) == 0 {
		return title
	}
	var in struct {
		FilePath    string `json:"file_path"`
		Path        string `json:"path"`
		Pattern     string `json:"pattern"`
		Glob        string `json:"glob"`
		Directory   string `json:"directory"`
		Command     string `json:"command"`
		CommandLine string `json:"commandLine"`
		Script      string `json:"script"`
		Query       string `json:"query"`
		URL         string `json:"url"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return title
	}
	cmd := firstNonEmpty(in.Command, in.CommandLine, in.Script)
	if cmd != "" {
		cmdLine := firstLine(cmd, 120)
		if strings.Contains(title, cmdLine) {
			return title
		}
		return title + ": " + cmdLine
	}
	target := firstNonEmpty(in.FilePath, in.Path, in.Pattern, in.Glob, in.Directory, in.Query, in.URL)
	if target != "" {
		targetLine := firstLine(target, 120)
		if strings.Contains(title, targetLine) {
			return title
		}
		return title + " " + targetLine
	}
	return title
}

func extractACPToolFailure(contentRaw, rawOutput json.RawMessage) string {
	if txt := extractACPContentText(contentRaw); txt != "" {
		return firstLine(txt, 140)
	}
	if len(rawOutput) > 0 {
		var obj struct {
			Error   string `json:"error"`
			Message string `json:"message"`
			Stderr  string `json:"stderr"`
		}
		if json.Unmarshal(rawOutput, &obj) == nil {
			if msg := firstNonEmpty(obj.Error, obj.Message, obj.Stderr); msg != "" {
				return firstLine(msg, 140)
			}
		}
	}
	return ""
}

func extractACPContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var items []struct {
		Text    string `json:"text"`
		Content *struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &items) == nil {
		for _, it := range items {
			if it.Content != nil && strings.TrimSpace(it.Content.Text) != "" {
				return strings.TrimSpace(it.Content.Text)
			}
			if strings.TrimSpace(it.Text) != "" {
				return strings.TrimSpace(it.Text)
			}
		}
		return ""
	}
	return strings.TrimSpace(extractACPChunkText(raw))
}

func firstLine(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return truncateSummary(s, maxChars)
}

func extractACPNonZeroExitCode(contentRaw json.RawMessage) string {
	txt := strings.TrimSpace(extractACPContentText(contentRaw))
	if txt == "" {
		return ""
	}
	last := txt
	if idx := strings.LastIndexAny(txt, "\r\n"); idx >= 0 {
		last = strings.TrimSpace(txt[idx+1:])
	}
	const prefix = "[exit code:"
	lower := strings.ToLower(last)
	if !strings.HasPrefix(lower, prefix) || !strings.HasSuffix(last, "]") {
		return ""
	}
	numStr := strings.TrimSpace(last[len(prefix) : len(last)-1])
	n, err := strconv.Atoi(numStr)
	if err != nil || n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func classifyACPToolKind(title string) string {
	lower := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.Contains(lower, "write") || strings.Contains(lower, "edit") || strings.Contains(lower, "patch"):
		return "edit"
	case strings.Contains(lower, "pwsh") || strings.Contains(lower, "bash") || strings.Contains(lower, "shell") || strings.Contains(lower, "exec") || strings.Contains(lower, "command"):
		return "command"
	case strings.Contains(lower, "glob") || strings.Contains(lower, "grep") || strings.Contains(lower, "search") || strings.Contains(lower, "web"):
		return "search"
	default:
		return "tool"
	}
}
