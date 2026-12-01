package contexts

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func readAntigravityConversation(ctx context.Context, userHome, convID, hintCallID, wsRoot string, nowFn func() time.Time) (RawConversation, error) {
	agRoot := filepath.Join(userHome, ".gemini", "antigravity")
	workspaceURIs, parentID, found, err := queryAntigravitySummaryRow(ctx, agRoot, convID)
	if err != nil {
		return RawConversation{}, err
	}
	if !found {
		return RawConversation{}, fail("source_session_unverified", "Antigravity conversation was not found in index")
	}
	if parentID != "" {
		return RawConversation{}, fail("source_branch_ambiguous", "Subagent conversation cannot be used as caller_session root")
	}
	if err := verifyAntigravityWorkspace(workspaceURIs, wsRoot); err != nil {
		return RawConversation{}, err
	}

	relTranscript := filepath.Join("brain", convID, ".system_generated", "logs", "transcript.jsonl")
	pf, err := openPinnedReadOnly(agRoot, relTranscript)
	if err != nil {
		return RawConversation{}, err
	}
	defer pf.Close()
	frozenAt := nowFn().UTC()

	raw := RawConversation{
		SourceHarness:  harnesses.HarnessAntigravity,
		SourceRef:      formatSourceRef(harnesses.HarnessAntigravity, convID),
		WorkspaceRoot:  wsRoot,
		CompactionMode: CompactionNone,
		SourceWindows:  1,
		FrozenAt:       frozenAt,
	}

	_, err = readJSONLLines(ctx, pf.Reader(), MaxReadLineBytes, MaxChainReadBytes, true, func(line []byte, _, _ int64) error {
		var rec struct {
			Type      string `json:"type"`
			CreatedAt string `json:"created_at"`
			Content   string `json:"content"`
			ToolCalls []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		switch rec.Type {
		case "USER_INPUT":
			cleaned := cleanAntigravityUserText(rec.Content)
			if cleaned != "" {
				raw.Turns = append(raw.Turns, TurnEntry{
					WindowIndex: 0,
					Role:        "user",
					Text:        cleaned,
					Timestamp:   rec.CreatedAt,
				})
			}
		case "PLANNER_RESPONSE":
			var tools []string
			for _, tc := range rec.ToolCalls {
				if hintCallID != "" && tc.ID == hintCallID {
					continue
				}
				if strings.Contains(tc.Name, "workers_create") {
					continue
				}
				if tc.Name != "" {
					tools = append(tools, tc.Name)
				}
			}
			text := strings.TrimSpace(rec.Content)
			toolSum := truncateUTF8(strings.Join(tools, ", "), 240)
			if text != "" || toolSum != "" {
				raw.Turns = append(raw.Turns, TurnEntry{
					WindowIndex: 0,
					Role:        "assistant",
					Text:        text,
					ToolSummary: toolSum,
					Timestamp:   rec.CreatedAt,
				})
			}
		case "GENERIC":
			// Fold generic tool results only as compact annotation if needed; omit bulk tool output.
		}
		return nil
	})
	if err != nil {
		return RawConversation{}, err
	}
	if err := pf.VerifyStable(); err != nil {
		return RawConversation{}, err
	}
	return raw, nil
}

func verifyAntigravityWorkspace(rawURIs, wsRoot string) error {
	uris := parseAntigravityWorkspaceURIs(rawURIs)
	if len(uris) != 1 {
		return fail("context_workspace_mismatch", "Antigravity conversation must map to a single matching workspace root")
	}
	resolved, ok := cleanFileURIPath(uris[0])
	if !ok || !harnesses.SamePath(resolved, wsRoot) {
		return fail("context_workspace_mismatch", "Antigravity conversation workspace does not match target worker workspace")
	}
	return nil
}

func parseAntigravityWorkspaceURIs(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if json.Unmarshal([]byte(s), &arr) == nil {
			var out []string
			for _, u := range arr {
				if t := strings.TrimSpace(u); t != "" {
					out = append(out, t)
				}
			}
			return out
		}
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func cleanAntigravityUserText(s string) string {
	out := strings.TrimSpace(s)
	if idx := strings.Index(out, "<USER_REQUEST>"); idx >= 0 {
		rest := out[idx+len("<USER_REQUEST>"):]
		if end := strings.Index(rest, "</USER_REQUEST>"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		return strings.TrimSpace(rest)
	}
	if idx := strings.Index(out, "<ADDITIONAL_METADATA>"); idx >= 0 {
		out = strings.TrimSpace(out[:idx])
	}
	return out
}
