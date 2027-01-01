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
	candidates := make([]string, 0, 3)
	if len(rawOutput) > 0 {
		var obj struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(rawOutput, &obj) == nil {
			if msg := strings.TrimSpace(obj.Error); msg != "" {
				candidates = append(candidates, msg)
			}
			if msg := strings.TrimSpace(obj.Message); msg != "" {
				candidates = append(candidates, msg)
			}
		}
	}
	if txt := extractACPContentText(contentRaw); txt != "" {
		candidates = append(candidates, txt)
	}
	for _, raw := range candidates {
		if safe := safeACPFailureDiagnostic(raw); safe != "" {
			return safe
		}
	}
	return ""
}

func containsSensitiveFailureText(s string) bool {
	lower := strings.ToLower(s)
	for _, marker := range []string{
		"api_key", "apikey", "api key",
		"token", "secret", "password", "passwd",
		"authorization", "bearer ", "private key",
		"-----begin ", "cookie", "credential",
		"sk-", "ghp_", "gho_", "github_pat_", "xoxb-", "xoxp-", "akia", "aws_secret",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if idx := strings.Index(lower, "://"); idx >= 0 {
		rest := lower[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			rest = rest[:slash]
		}
		if strings.Contains(rest, "@") {
			return true
		}
	}
	return false
}

func safeACPFailureDiagnostic(raw string) string {
	line := firstLine(raw, 140)
	if line == "" || containsSensitiveFailureText(line) {
		return ""
	}
	lower := strings.ToLower(line)
	if start := strings.Index(lower, "[sandbox:"); start >= 0 {
		if endRel := strings.IndexByte(lower[start:], ']'); endRel > 0 {
			inner := lower[start+len("[sandbox:") : start+endRel]
			for _, entry := range []struct {
				needle string
				label  string
			}{
				{"read-only", "sandbox: read-only mode"},
				{"permission denied", "sandbox: permission denied"},
				{"access denied", "sandbox: access denied"},
				{"operation not permitted", "sandbox: operation not permitted"},
				{"network", "sandbox: network blocked"},
				{"timed out", "sandbox: timed out"},
				{"timeout", "sandbox: timed out"},
				{"policy", "sandbox: blocked by policy"},
				{"denied", "sandbox: denied"},
				{"blocked", "sandbox: blocked"},
			} {
				if strings.Contains(inner, entry.needle) {
					return entry.label
				}
			}
			return "sandbox error"
		}
		return ""
	}
	for _, entry := range []struct {
		needle string
		label  string
	}{
		{"permission check failed", "permission check failed"},
		{"permission denied", "permission denied"},
		{"access denied", "access denied"},
		{"operation not permitted", "operation not permitted"},
		{"read-only file system", "read-only file system"},
		{"read-only mode", "read-only mode"},
		{"blocked by policy", "blocked by policy"},
		{"approval denied", "approval denied"},
		{"user declined", "user declined"},
		{"not allowed", "not allowed"},
		{"timed out", "timed out"},
	} {
		if strings.Contains(lower, entry.needle) {
			return entry.label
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

func extractACPExitCode(contentRaw json.RawMessage) *int {
	txt := strings.TrimSpace(extractACPContentText(contentRaw))
	if txt == "" {
		return nil
	}
	last := txt
	if idx := strings.LastIndexAny(txt, "\r\n"); idx >= 0 {
		last = strings.TrimSpace(txt[idx+1:])
	}
	const prefix = "[exit code:"
	lower := strings.ToLower(last)
	if !strings.HasPrefix(lower, prefix) || !strings.HasSuffix(last, "]") {
		return nil
	}
	numStr := strings.TrimSpace(last[len(prefix) : len(last)-1])
	n, err := strconv.Atoi(numStr)
	if err != nil {
		return nil
	}
	return &n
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
