package workers

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

var claudeAskHumanAllowedTools = strings.Join([]string{
	"Read", "Glob", "Grep",
	"Bash(git status*)", "Bash(git diff*)", "Bash(git log*)",
}, ",")

const (
	claudeInlineRoleHintThresholdBytes = 4096
	claudeReadOnlyExecHint             = "You are operating in read-only mode. Use Read/Glob/Grep for source files. For read-only shell commands (such as git status/diff/log/show, git -C, rg, pipes, or cross-repo queries), call mcp__asterhand_ro__readonly_exec (backed by an OS write-restricted sandbox where standard-ACL project and global files are write-protected). Do not attempt to modify files."
)

func effectiveClaudeRoleHint(spec ThreadOpenSpec) string {
	base := strings.TrimSpace(spec.RoleHint)
	if spec.AccessMode != harnesses.AccessReadOnly || spec.ReadOnlyMCP == nil {
		return base
	}
	if base == "" {
		return claudeReadOnlyExecHint
	}
	return base + "\n\n" + claudeReadOnlyExecHint
}

func buildClaudeReadOnlyMCPConfig(ep *ReadOnlyMCPEndpoint) string {
	if ep == nil || strings.TrimSpace(ep.URL) == "" || strings.TrimSpace(ep.BearerToken) == "" {
		return ""
	}
	name := firstNonEmpty(ep.ServerName, ReadOnlyMCPServerName)
	raw, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			name: map[string]any{
				"type": "http",
				"url":  ep.URL,
				"headers": map[string]string{
					"Authorization": "Bearer " + ep.BearerToken,
				},
			},
		},
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

func buildClaudeArgs(spec ThreadOpenSpec, sessionID string, resume bool, modelName, effort string) []string {
	return buildClaudeArgsWithPromptFile(spec, sessionID, resume, modelName, effort, "")
}

func buildClaudeArgsWithPromptFile(spec ThreadOpenSpec, sessionID string, resume bool, modelName, effort, roleHintFile string) []string {
	const mcpDenylist = `"deniedMcpServers":[{"serverName":"asterhand"}]`
	settings := `{` + mcpDenylist + `}`
	if spec.MemoryMode == MemoryModeDisabled {
		settings = `{` + mcpDenylist + `,"autoMemoryEnabled":false}`
	}
	args := []string{
		"-p",
		"--verbose",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--settings", settings,
	}
	if spec.AccessMode == harnesses.AccessWorkspaceWrite {
		if spec.ApprovalMode == "" || spec.ApprovalMode == ApprovalModeAuto {
			args = append(args,
				"--tools", "Read,Glob,Grep,Edit,Write,Bash,AskUserQuestion",
				"--permission-mode", "auto",
				"--permission-prompt-tool", "stdio",
			)
		} else {
			args = append(args,
				"--tools", "Read,Glob,Grep,Edit,Write,Bash,AskUserQuestion",
				"--allowed-tools", claudeAskHumanAllowedTools,
				"--permission-mode", "acceptEdits",
				"--permission-prompt-tool", "stdio",
			)
		}
	} else {
		allowed := "Read,Glob,Grep"
		mcpConfig := `{"mcpServers":{}}`
		if spec.ReadOnlyMCP != nil {
			if cfg := buildClaudeReadOnlyMCPConfig(spec.ReadOnlyMCP); cfg != "" {
				allowed += "," + ClaudeReadOnlyMCPToolName
				mcpConfig = cfg
			}
		}
		args = append(args,
			"--tools", "Read,Glob,Grep,AskUserQuestion",
			"--allowed-tools", allowed,
			"--permission-mode", "default",
			"--permission-prompt-tool", "stdio",
			"--mcp-config", mcpConfig,
			"--strict-mcp-config",
		)
	}
	if strings.TrimSpace(modelName) != "" {
		args = append(args, "--model", strings.TrimSpace(modelName))
	}
	if strings.TrimSpace(effort) != "" {
		args = append(args, "--effort", strings.TrimSpace(effort))
	}
	if strings.TrimSpace(roleHintFile) != "" {
		args = append(args, "--append-system-prompt-file", strings.TrimSpace(roleHintFile))
	} else if hint := effectiveClaudeRoleHint(spec); hint != "" {
		args = append(args, "--append-system-prompt", hint)
	}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	return args
}

func buildClaudeWorkerEnv(spec ThreadOpenSpec) []string {
	var env []string
	if spec.MemoryMode == MemoryModeDisabled {
		env = sanitizedWorkerEnvWith(map[string]string{
			"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1",
		})
	} else {
		env = sanitizedWorkerEnv()
	}
	return applyReadOnlyGitEnv(spec.AccessMode, spec.WorkspaceRoot, spec.NodeHome, env)
}

type claudeToolResultBlock struct {
	ToolUseID string
	IsError   bool
}

func extractClaudeToolResults(raw json.RawMessage) []claudeToolResultBlock {
	if len(raw) == 0 {
		return nil
	}
	var msg struct {
		Content []struct {
			Type      string `json:"type"`
			ToolUseID string `json:"tool_use_id"`
			IsError   bool   `json:"is_error"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	var out []claudeToolResultBlock
	for _, b := range msg.Content {
		if b.Type == "tool_result" {
			out = append(out, claudeToolResultBlock{
				ToolUseID: strings.TrimSpace(b.ToolUseID),
				IsError:   b.IsError,
			})
		}
	}
	return out
}

func claudeMessageHasToolResult(raw json.RawMessage) bool {
	return len(extractClaudeToolResults(raw)) > 0
}

type claudeStreamEvent struct {
	ParentToolUseID  string
	EventType        string
	Index            int
	MessageID        string
	ContentBlockType string
	ContentBlockName string
	DeltaType        string
	DeltaText        string
}

func parseClaudeStreamEvent(line string) (claudeStreamEvent, bool) {
	var env struct {
		ParentToolUseID string `json:"parent_tool_use_id"`
		Event           struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
			ContentBlock struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
	}
	if json.Unmarshal([]byte(line), &env) != nil || strings.TrimSpace(env.Event.Type) == "" {
		return claudeStreamEvent{}, false
	}
	return claudeStreamEvent{
		ParentToolUseID:  strings.TrimSpace(env.ParentToolUseID),
		EventType:        strings.TrimSpace(env.Event.Type),
		Index:            env.Event.Index,
		MessageID:        strings.TrimSpace(env.Event.Message.ID),
		ContentBlockType: strings.TrimSpace(env.Event.ContentBlock.Type),
		ContentBlockName: strings.TrimSpace(env.Event.ContentBlock.Name),
		DeltaType:        strings.TrimSpace(env.Event.Delta.Type),
		DeltaText:        env.Event.Delta.Text,
	}, true
}

func summarizeClaudeStreamEventStart(ev claudeStreamEvent) string {
	if ev.EventType != "content_block_start" {
		return ""
	}
	switch ev.ContentBlockType {
	case "tool_use":
		if ev.ContentBlockName != "" {
			return "Generating " + ev.ContentBlockName + " tool input..."
		}
		return "Generating tool input..."
	case "thinking":
		return "Thinking..."
	case "text":
		return "Writing response..."
	default:
		return ""
	}
}

func claudeTextItemID(msgID string, ord int) string {
	return fmt.Sprintf("%s:text:%d", msgID, ord)
}

func formatClaudeMCPToolSummary(name string) string {
	rest := strings.TrimPrefix(name, "mcp__")
	server, tool, ok := strings.Cut(rest, "__")
	server = strings.TrimSpace(server)
	tool = strings.TrimSpace(tool)
	if ok && server != "" && tool != "" {
		return "MCP: " + server + "/" + tool
	}
	return "MCP: " + name
}

func summarizeClaudeToolUse(name string, raw json.RawMessage) (string, string) {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Path         string `json:"path"`
		Pattern      string `json:"pattern"`
		Command      string `json:"command"`
	}
	_ = json.Unmarshal(raw, &in)
	switch name {
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		target := firstNonEmpty(in.FilePath, in.NotebookPath, in.Path)
		if target != "" {
			return "edit", truncateSummary(name+" "+target, 160)
		}
		return "edit", name
	case "Bash":
		if in.Command != "" {
			return "command", truncateSummary("Bash: "+in.Command, 160)
		}
		return "command", "Bash"
	case ClaudeReadOnlyMCPToolName:
		if in.Command != "" {
			return "command", truncateSummary(ReadOnlyMCPToolName+": "+in.Command, 160)
		}
		return "command", ReadOnlyMCPToolName
	case "Glob", "Grep":
		target := firstNonEmpty(in.Pattern, in.Path)
		if target != "" {
			return "search", truncateSummary(name+" "+target, 160)
		}
		return "search", name
	case "Read":
		if in.FilePath != "" {
			return "tool", truncateSummary("Read "+in.FilePath, 160)
		}
		return "tool", "Read"
	default:
		if strings.HasPrefix(name, "mcp__") {
			return "mcp", truncateSummary(formatClaudeMCPToolSummary(name), 160)
		}
		return "tool", truncateSummary("Tool: "+firstNonEmpty(name, "unknown"), 160)
	}
}

func isClaudeSessionMissing(msg, stderr string) bool {
	combined := strings.ToLower(msg + "\n" + stderr)
	return strings.Contains(combined, "no conversation found with session id") ||
		strings.Contains(combined, "session not found")
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
