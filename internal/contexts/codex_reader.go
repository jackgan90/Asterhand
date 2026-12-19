package contexts

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type codexTurnCheckpoint struct {
	turnLen          int
	summaryLen       int
	windowIdx        int
	compactionMode   string
	lastToolSummary  string
	turnHasAssistant bool
}

type codexParseState struct {
	raw               *RawConversation
	nowFn             func() time.Time
	totalBytes        int64
	windowIdx         int
	cumulativeOrdinal int64
	legacyCheckpoints []codexTurnCheckpoint
	turnHasAssistant  bool
}

func readCodexConversation(ctx context.Context, userHome, logicalID, hintTurnID, hintCallID, wsRoot string, nowFn func() time.Time) (RawConversation, error) {
	sessionsRoot := filepath.Join(userHome, ".codex", "sessions")
	byPhys, matching, err := scanCodexSegments(ctx, sessionsRoot, logicalID)
	if err != nil {
		return RawConversation{}, err
	}
	if len(matching) == 0 {
		return RawConversation{}, fail("source_session_unverified", "Codex session rollout was not found")
	}

	var totalBytes int64
	leaf, err := pickCodexActiveLeaf(ctx, sessionsRoot, matching, hintTurnID, hintCallID, &totalBytes)
	if err != nil {
		return RawConversation{}, err
	}
	chain, err := buildCodexLineageChain(leaf, byPhys)
	if err != nil {
		return RawConversation{}, err
	}
	for _, step := range chain {
		if step.meta.cwd == "" || !harnesses.SamePath(step.meta.cwd, wsRoot) {
			return RawConversation{}, fail("context_workspace_mismatch", "Codex session workspace does not match target worker workspace")
		}
	}

	raw := RawConversation{
		SourceHarness:  harnesses.HarnessCodex,
		SourceRef:      formatSourceRef(harnesses.HarnessCodex, logicalID),
		WorkspaceRoot:  wsRoot,
		CompactionMode: CompactionNone,
		SourceWindows:  1,
	}
	st := &codexParseState{
		raw:        &raw,
		nowFn:      nowFn,
		totalBytes: totalBytes,
	}
	for _, step := range chain {
		if err := parseCodexSegment(ctx, sessionsRoot, wsRoot, step, hintCallID, st); err != nil {
			return RawConversation{}, err
		}
	}
	raw.SourceWindows = st.windowIdx + 1
	return raw, nil
}

func verifyCodexSegmentSessionMeta(payload json.RawMessage, step codexChainStep, wsRoot string) (bool, error) {
	var p struct {
		ID          string            `json:"id"`
		Cwd         string            `json:"cwd"`
		HistoryMode string            `json:"history_mode"`
		HistoryBase *codexHistoryBase `json:"history_base"`
	}
	if json.Unmarshal(payload, &p) != nil || strings.TrimSpace(p.ID) != step.meta.logicalID {
		return false, fail("source_lineage_incomplete", "Codex rollout session_meta changed during extraction")
	}
	if strings.TrimSpace(p.Cwd) == "" || !harnesses.SamePath(strings.TrimSpace(p.Cwd), wsRoot) {
		return false, fail("context_workspace_mismatch", "Codex session workspace does not match target worker workspace")
	}
	if !codexHistoryBaseEqual(p.HistoryBase, step.meta.base) {
		return false, fail("source_lineage_incomplete", "Codex rollout history_base changed during extraction")
	}
	return strings.EqualFold(strings.TrimSpace(p.HistoryMode), "paginated"), nil
}

func parseCodexSegment(ctx context.Context, sessionsRoot, wsRoot string, step codexChainStep, hintCallID string, st *codexParseState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pf, err := openPinnedReadOnly(sessionsRoot, step.meta.relPath)
	if err != nil {
		return err
	}
	defer pf.Close()
	if !pf.SameIdentity(step.meta.fileID) {
		return fail("source_lineage_incomplete", "Codex rollout segment changed between discovery and extraction")
	}
	if step.isLeaf {
		nowFn := st.nowFn
		if nowFn == nil {
			nowFn = time.Now
		}
		st.raw.FrozenAt = nowFn().UTC()
	}
	var reader io.Reader = pf.Reader()
	if !step.isLeaf {
		if pf.EndOffset() < step.maxByteOffset {
			return fail("source_lineage_incomplete", "Ancestor Codex segment shorter than history_base.end_byte_offset")
		}
		reader = io.LimitReader(pf.Reader(), step.maxByteOffset)
	}
	paginated := strings.EqualFold(step.meta.historyMode, "paginated")
	var lastEnd int64
	stopAtCall := false
	metaVerified := false
	readN, err := readJSONLLines(ctx, reader, MaxReadLineBytes, MaxChainReadBytes-st.totalBytes, step.isLeaf, func(line []byte, _, endOffset int64) error {
		lastEnd = endOffset
		if !step.isLeaf && st.cumulativeOrdinal >= step.maxOrdinal {
			return fail("source_lineage_incomplete", "Ancestor Codex segment ordinal exceeded history_base.end_ordinal_exclusive")
		}
		var env struct {
			Type      string          `json:"type"`
			Timestamp string          `json:"timestamp"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil {
			if !step.isLeaf {
				return fail("source_lineage_incomplete", "Corrupt JSON record in ancestor Codex segment")
			}
			return nil
		}
		st.cumulativeOrdinal++
		if env.Type == "session_meta" && !metaVerified {
			pMode, vErr := verifyCodexSegmentSessionMeta(env.Payload, step, wsRoot)
			if vErr != nil {
				return vErr
			}
			paginated = pMode
			metaVerified = true
			return nil
		}
		if stopAtCall {
			return nil
		}
		switch env.Type {
		case "compacted":
			handleCodexCompacted(env.Payload, st)
		case "event_msg":
			handleCodexEventMsg(env.Payload, env.Timestamp, paginated, st)
		case "response_item":
			if handleCodexResponseItem(env.Payload, env.Timestamp, paginated, hintCallID, st) {
				stopAtCall = true
			}
		}
		return nil
	})
	st.totalBytes += readN
	if err != nil {
		return err
	}
	if !metaVerified {
		return fail("source_lineage_incomplete", "Codex rollout segment missing verified session_meta")
	}
	if !step.isLeaf {
		if lastEnd != step.maxByteOffset {
			return fail("source_lineage_incomplete", "Ancestor Codex segment end_byte_offset did not align with record boundary")
		}
		if st.cumulativeOrdinal != step.maxOrdinal {
			return fail("source_lineage_incomplete", "Ancestor Codex segment cumulative ordinal did not match history_base.end_ordinal_exclusive")
		}
	}
	return pf.VerifyStable()
}

func handleCodexCompacted(payload json.RawMessage, st *codexParseState) {
	var p struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(payload, &p)
	msg := strings.TrimSpace(p.Message)
	isReset := msg == "" || strings.Contains(string(payload), "<context_window>")
	if isReset {
		st.raw.CompactionMode = CompactionWindowReset
	} else if st.raw.CompactionMode != CompactionWindowReset {
		st.raw.CompactionMode = CompactionStandard
	}
	if msg != "" && !strings.Contains(msg, "gAAAAAB") {
		st.raw.Summaries = append(st.raw.Summaries, WindowSummary{
			WindowIndex:    st.windowIdx,
			CompactionMode: st.raw.CompactionMode,
			SummaryText:    msg,
		})
	}
	st.windowIdx++
}

func handleCodexEventMsg(payload json.RawMessage, ts string, paginated bool, st *codexParseState) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(payload, &head) != nil {
		return
	}
	switch head.Type {
	case "item_completed":
		if !paginated {
			return
		}
		var ev struct {
			Item struct {
				Type    string `json:"type"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"item"`
		}
		if json.Unmarshal(payload, &ev) != nil {
			return
		}
		role := ""
		switch ev.Item.Type {
		case "UserMessage":
			role = "user"
			st.turnHasAssistant = false
		case "AgentMessage":
			role = "assistant"
		default:
			return
		}
		var parts []string
		for _, c := range ev.Item.Content {
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			st.raw.Turns = append(st.raw.Turns, TurnEntry{
				WindowIndex: st.windowIdx,
				Role:        role,
				Text:        strings.Join(parts, "\n"),
				Timestamp:   ts,
			})
			if role == "assistant" {
				st.turnHasAssistant = true
			}
		}
	case "thread_rolled_back":
		if paginated {
			return
		}
		var rb struct {
			NumTurns int `json:"num_turns"`
		}
		if json.Unmarshal(payload, &rb) == nil && rb.NumTurns > 0 {
			rollbackLegacyTurns(st, rb.NumTurns)
		}
	}
}

func rollbackLegacyTurns(st *codexParseState, numTurns int) {
	if numTurns <= 0 {
		return
	}
	if len(st.legacyCheckpoints) > 0 {
		n := numTurns
		if n > len(st.legacyCheckpoints) {
			n = len(st.legacyCheckpoints)
		}
		cp := st.legacyCheckpoints[len(st.legacyCheckpoints)-n]
		st.legacyCheckpoints = st.legacyCheckpoints[:len(st.legacyCheckpoints)-n]
		if cp.turnLen <= len(st.raw.Turns) {
			st.raw.Turns = st.raw.Turns[:cp.turnLen]
		}
		if len(st.raw.Turns) > 0 {
			st.raw.Turns[len(st.raw.Turns)-1].ToolSummary = cp.lastToolSummary
		}
		if cp.summaryLen <= len(st.raw.Summaries) {
			st.raw.Summaries = st.raw.Summaries[:cp.summaryLen]
		}
		st.windowIdx = cp.windowIdx
		st.raw.CompactionMode = cp.compactionMode
		st.turnHasAssistant = cp.turnHasAssistant
		return
	}
	removed := 0
	for len(st.raw.Turns) > 0 && removed < numTurns {
		last := st.raw.Turns[len(st.raw.Turns)-1]
		st.raw.Turns = st.raw.Turns[:len(st.raw.Turns)-1]
		if last.Role == "user" {
			removed++
		}
	}
	st.turnHasAssistant = len(st.raw.Turns) > 0 && st.raw.Turns[len(st.raw.Turns)-1].Role == "assistant"
}

func handleCodexResponseItem(payload json.RawMessage, ts string, paginated bool, hintCallID string, st *codexParseState) bool {
	var item struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		Name      string `json:"name"`
		CallID    string `json:"call_id"`
		Arguments string `json:"arguments"`
		Input     string `json:"input"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(payload, &item) != nil {
		return false
	}
	if hintCallID != "" && item.CallID == hintCallID {
		return true
	}
	switch item.Type {
	case "reasoning":
		return false
	case "function_call", "custom_tool_call":
		rawArg := item.Arguments
		if rawArg == "" {
			rawArg = item.Input
		}
		if strings.HasPrefix(item.Name, "notes.") || strings.HasPrefix(item.Name, "history.") || strings.Contains(rawArg, "gAAAAAB") {
			st.raw.Warnings = appendWarning(st.raw.Warnings, WarnCodexEncryptedNotesOmitted)
			return false
		}
		if item.Name == "update_plan" {
			if summary := summarizeCodexTool(item.Name, rawArg); summary != "" {
				st.raw.Summaries = append(st.raw.Summaries, WindowSummary{
					WindowIndex:    st.windowIdx,
					CompactionMode: st.raw.CompactionMode,
					PlanText:       summary,
				})
			}
			return false
		}
		if summary := summarizeCodexTool(item.Name, rawArg); summary != "" && st.turnHasAssistant && len(st.raw.Turns) > 0 {
			last := &st.raw.Turns[len(st.raw.Turns)-1]
			if last.Role == "assistant" {
				if last.ToolSummary != "" {
					last.ToolSummary += "; "
				}
				last.ToolSummary = truncateUTF8(last.ToolSummary+summary, 320)
			}
		}
	case "message":
		if paginated {
			return false
		}
		if item.Role != "user" && item.Role != "assistant" {
			return false
		}
		if item.Role == "user" {
			lastToolSummary := ""
			if len(st.raw.Turns) > 0 {
				lastToolSummary = st.raw.Turns[len(st.raw.Turns)-1].ToolSummary
			}
			st.legacyCheckpoints = append(st.legacyCheckpoints, codexTurnCheckpoint{
				turnLen:          len(st.raw.Turns),
				summaryLen:       len(st.raw.Summaries),
				windowIdx:        st.windowIdx,
				compactionMode:   st.raw.CompactionMode,
				lastToolSummary:  lastToolSummary,
				turnHasAssistant: st.turnHasAssistant,
			})
			st.turnHasAssistant = false
		}
		var parts []string
		for _, c := range item.Content {
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			st.raw.Turns = append(st.raw.Turns, TurnEntry{
				WindowIndex: st.windowIdx,
				Role:        item.Role,
				Text:        strings.Join(parts, "\n"),
				Timestamp:   ts,
			})
			if item.Role == "assistant" {
				st.turnHasAssistant = true
			}
		}
	}
	return false
}

// summarizeCodexTool extracts only whitelisted metadata fields and runs full
// RedactText BEFORE any length truncation so PEM blocks or secrets cannot lose
// their closing markers prior to redaction. Unknown or unparseable payloads
// degrade strictly to the tool name (never raw args).
func summarizeCodexTool(name, args string) string {
	var extracted string
	switch name {
	case "update_plan":
		var p struct {
			Explanation string `json:"explanation"`
			Plan        []struct {
				Step   string `json:"step"`
				Status string `json:"status"`
			} `json:"plan"`
		}
		if json.Unmarshal([]byte(args), &p) == nil && (len(p.Plan) > 0 || strings.TrimSpace(p.Explanation) != "") {
			var parts []string
			if exp := strings.TrimSpace(p.Explanation); exp != "" {
				parts = append(parts, exp)
			}
			for _, st := range p.Plan {
				if s := strings.TrimSpace(st.Step); s != "" {
					if st.Status != "" {
						parts = append(parts, "["+st.Status+"] "+s)
					} else {
						parts = append(parts, s)
					}
				}
			}
			extracted = strings.Join(parts, "; ")
		}
		if strings.TrimSpace(extracted) == "" {
			return "update_plan"
		}
	case "shell_command", "exec_command":
		var p struct {
			Cmd     string `json:"cmd"`
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(args), &p) == nil {
			extracted = strings.TrimSpace(p.Cmd)
			if extracted == "" {
				extracted = strings.TrimSpace(p.Command)
			}
		}
		if extracted == "" {
			return name
		}
	case "apply_patch":
		patchBody := ""
		trimmedArgs := strings.TrimSpace(args)
		if strings.HasPrefix(trimmedArgs, "{") {
			var p struct {
				Input string `json:"input"`
				Patch string `json:"patch"`
			}
			if json.Unmarshal([]byte(trimmedArgs), &p) == nil {
				if p.Input != "" {
					patchBody = p.Input
				} else if p.Patch != "" {
					patchBody = p.Patch
				}
			}
		} else {
			patchBody = args
		}
		files := extractApplyPatchFiles(patchBody)
		if len(files) == 0 {
			return "apply_patch"
		}
		extracted = strings.Join(files, ", ")
	default:
		return ""
	}
	redacted := RedactText(extracted)
	flat := strings.Join(strings.Fields(redacted), " ")
	if flat == "" {
		return ""
	}
	return name + "(" + truncateUTF8(flat, 140) + ")"
}

// extractApplyPatchFiles parses strictly column-0 patch file headers within a
// single complete *** Begin Patch ... *** End Patch envelope so indented/diff
// source lines and truncated or malformed envelopes degrade safely to nil.
func extractApplyPatchFiles(patchBody string) []string {
	lines := strings.Split(patchBody, "\n")
	inPatch := false
	seenComplete := false
	var files []string
	for _, line := range lines {
		rawLine := strings.TrimRight(line, "\r")
		if rawLine == "*** Begin Patch" {
			if inPatch || seenComplete {
				return nil
			}
			inPatch = true
			continue
		}
		if rawLine == "*** End Patch" {
			if !inPatch {
				return nil
			}
			inPatch = false
			seenComplete = true
			continue
		}
		if !inPatch {
			continue
		}
		for _, prefix := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "} {
			if strings.HasPrefix(rawLine, prefix) {
				if name := strings.TrimSpace(strings.TrimPrefix(rawLine, prefix)); name != "" {
					files = append(files, name)
				}
				break
			}
		}
	}
	if inPatch || !seenComplete {
		return nil
	}
	return files
}
