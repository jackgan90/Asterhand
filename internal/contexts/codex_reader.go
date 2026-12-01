package contexts

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type codexHistoryBase struct {
	ThreadID            string `json:"thread_id"`
	EndOrdinalExclusive int64  `json:"end_ordinal_exclusive"`
	EndByteOffset       int64  `json:"end_byte_offset"`
}

type codexSegmentMeta struct {
	relPath     string
	fileName    string
	logicalID   string
	physicalID  string
	cwd         string
	historyMode string
	base        *codexHistoryBase
	fileID      fileIdentity
}

type codexChainStep struct {
	meta          codexSegmentMeta
	maxByteOffset int64 // >0 for ancestor segments, 0 for active leaf
	maxOrdinal    int64 // >0 for ancestor segments, 0 for active leaf
	isLeaf        bool
}

type codexTurnCheckpoint struct {
	turnLen          int
	summaryLen       int
	windowIdx        int
	compactionMode   string
	lastToolSummary  string
	turnHasAssistant bool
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
		FrozenAt:       nowFn().UTC(),
	}
	windowIdx := 0
	var cumulativeOrdinal int64
	var legacyCheckpoints []codexTurnCheckpoint
	turnHasAssistant := false
	for _, step := range chain {
		if err := parseCodexSegment(ctx, sessionsRoot, wsRoot, step, hintCallID, &raw, &totalBytes, &windowIdx, &cumulativeOrdinal, &legacyCheckpoints, &turnHasAssistant); err != nil {
			return RawConversation{}, err
		}
	}
	raw.SourceWindows = windowIdx + 1
	return raw, nil
}

func scanCodexSegments(ctx context.Context, sessionsRoot, targetLogicalID string) (map[string]codexSegmentMeta, []codexSegmentMeta, error) {
	byPhys := map[string]codexSegmentMeta{}
	var matching []codexSegmentMeta
	years, err := safeReadDirNames(sessionsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fail("source_session_unverified", "Codex sessions directory does not exist")
		}
		return nil, nil, err
	}
	for _, y := range years {
		if !y.IsDir() || len(y.Name()) != 4 {
			continue
		}
		months, err := safeReadDirNames(filepath.Join(sessionsRoot, y.Name()))
		if err != nil {
			continue
		}
		for _, m := range months {
			if !m.IsDir() || len(m.Name()) != 2 {
				continue
			}
			days, err := safeReadDirNames(filepath.Join(sessionsRoot, y.Name(), m.Name()))
			if err != nil {
				continue
			}
			for _, d := range days {
				if !d.IsDir() || len(d.Name()) != 2 {
					continue
				}
				dayRel := filepath.Join(y.Name(), m.Name(), d.Name())
				files, err := safeReadDirNames(filepath.Join(sessionsRoot, dayRel))
				if err != nil {
					continue
				}
				for _, f := range files {
					if err := ctx.Err(); err != nil {
						return nil, nil, err
					}
					if f.IsDir() || !strings.HasPrefix(f.Name(), "rollout-") || !strings.HasSuffix(f.Name(), ".jsonl") {
						continue
					}
					rel := filepath.Join(dayRel, f.Name())
					meta, ok, err := readCodexSegmentHeader(sessionsRoot, rel, f.Name())
					if err != nil || !ok {
						continue
					}
					registerCodexSegmentKeys(byPhys, meta)
					if meta.logicalID == targetLogicalID {
						matching = append(matching, meta)
					}
				}
			}
		}
	}
	return byPhys, matching, nil
}

func registerCodexSegmentKeys(byPhys map[string]codexSegmentMeta, meta codexSegmentMeta) {
	if meta.physicalID != "" {
		byPhys[meta.physicalID] = meta
	}
	if meta.logicalID != "" && meta.physicalID != "" && meta.physicalID != meta.logicalID {
		byPhys[meta.logicalID+"_"+meta.physicalID] = meta
	}
}

func readCodexSegmentHeader(sessionsRoot, rel, fileName string) (codexSegmentMeta, bool, error) {
	pf, err := openPinnedReadOnly(sessionsRoot, rel)
	if err != nil {
		return codexSegmentMeta{}, false, err
	}
	defer pf.Close()
	var meta codexSegmentMeta
	found := false
	_, err = readJSONLLines(context.Background(), io.LimitReader(pf.Reader(), 1<<20), 1<<20, 1<<20, true, func(line []byte, _, _ int64) error {
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil || env.Type != "session_meta" {
			return nil
		}
		var p struct {
			ID          string            `json:"id"`
			Cwd         string            `json:"cwd"`
			HistoryMode string            `json:"history_mode"`
			HistoryBase *codexHistoryBase `json:"history_base"`
		}
		if json.Unmarshal(env.Payload, &p) != nil || strings.TrimSpace(p.ID) == "" {
			return nil
		}
		meta = codexSegmentMeta{
			relPath:     rel,
			fileName:    fileName,
			logicalID:   strings.TrimSpace(p.ID),
			physicalID:  parseCodexPhysicalID(fileName, strings.TrimSpace(p.ID)),
			cwd:         strings.TrimSpace(p.Cwd),
			historyMode: strings.TrimSpace(p.HistoryMode),
			base:        p.HistoryBase,
			fileID:      pf.Identity(),
		}
		found = true
		return errStopScan
	})
	if err != nil && err != errStopScan {
		return codexSegmentMeta{}, false, err
	}
	return meta, found, nil
}

var errStopScan = context.Canceled

func parseCodexPhysicalID(fileName, logicalID string) string {
	stem := strings.TrimSuffix(fileName, ".jsonl")
	if logicalID != "" {
		marker := logicalID + "_"
		if idx := strings.LastIndex(stem, marker); idx >= 0 {
			phys := strings.TrimSpace(stem[idx+len(marker):])
			if phys != "" {
				return phys
			}
		}
	}
	return logicalID
}

func pickCodexActiveLeaf(ctx context.Context, sessionsRoot string, matching []codexSegmentMeta, hintTurnID, hintCallID string, totalBytes *int64) (codexSegmentMeta, error) {
	hasChild := map[string]bool{}
	for _, seg := range matching {
		if seg.base != nil && seg.base.ThreadID != "" {
			hasChild[seg.base.ThreadID] = true
			if idx := strings.LastIndex(seg.base.ThreadID, "_"); idx >= 0 {
				hasChild[seg.base.ThreadID[idx+1:]] = true
			}
		}
	}
	var leaves []codexSegmentMeta
	for _, seg := range matching {
		fullKey := seg.logicalID + "_" + seg.physicalID
		if !hasChild[seg.physicalID] && !hasChild[fullKey] {
			leaves = append(leaves, seg)
		}
	}
	if len(leaves) == 1 {
		return leaves[0], nil
	}
	if len(leaves) == 0 {
		return codexSegmentMeta{}, fail("source_branch_ambiguous", "No active Codex rollout leaf segment found")
	}
	if hintTurnID == "" && hintCallID == "" {
		return codexSegmentMeta{}, fail("source_branch_ambiguous", "Multiple Codex sibling revert branches exist without turn/call hint")
	}
	var matched []codexSegmentMeta
	for _, leaf := range leaves {
		ok, err := codexSegmentContainsHint(ctx, sessionsRoot, leaf.relPath, hintTurnID, hintCallID, totalBytes)
		if err != nil {
			return codexSegmentMeta{}, err
		}
		if ok {
			matched = append(matched, leaf)
		}
	}
	if len(matched) != 1 {
		return codexSegmentMeta{}, fail("source_branch_ambiguous", "Could not uniquely disambiguate active Codex branch")
	}
	return matched[0], nil
}

func codexSegmentContainsHint(ctx context.Context, sessionsRoot, relPath, hintTurnID, hintCallID string, totalBytes *int64) (bool, error) {
	pf, err := openPinnedReadOnly(sessionsRoot, relPath)
	if err != nil {
		return false, err
	}
	defer pf.Close()
	found := false
	readN, err := readJSONLLines(ctx, pf.Reader(), MaxReadLineBytes, MaxChainReadBytes-*totalBytes, true, func(line []byte, _, _ int64) error {
		if hintTurnID != "" && bytes.Contains(line, []byte(hintTurnID)) {
			var env struct {
				Type    string `json:"type"`
				Payload struct {
					Type   string `json:"type"`
					TurnID string `json:"turn_id"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &env) == nil && env.Type == "event_msg" && env.Payload.TurnID == hintTurnID {
				found = true
				return errStopScan
			}
		}
		if hintCallID != "" && bytes.Contains(line, []byte(hintCallID)) {
			var env struct {
				Payload struct {
					CallID string `json:"call_id"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &env) == nil && env.Payload.CallID == hintCallID {
				found = true
				return errStopScan
			}
		}
		return nil
	})
	*totalBytes += readN
	if err != nil && err != errStopScan {
		return false, err
	}
	return found, nil
}

func buildCodexLineageChain(leaf codexSegmentMeta, byPhys map[string]codexSegmentMeta) ([]codexChainStep, error) {
	chain := []codexChainStep{{meta: leaf, isLeaf: true}}
	visited := map[string]bool{leaf.relPath: true}
	cur := leaf
	for cur.base != nil {
		if len(chain) >= MaxLineageDepth {
			return nil, fail("source_lineage_incomplete", "Codex rollout lineage depth exceeds limit")
		}
		parentKey := strings.TrimSpace(cur.base.ThreadID)
		if parentKey == "" {
			return nil, fail("source_lineage_incomplete", "Codex history_base is missing thread_id")
		}
		parent, ok := byPhys[parentKey]
		if !ok {
			if idx := strings.LastIndex(parentKey, "_"); idx >= 0 {
				parent, ok = byPhys[parentKey[idx+1:]]
			}
		}
		if !ok {
			return nil, fail("source_lineage_incomplete", "Missing ancestor Codex rollout segment")
		}
		if visited[parent.relPath] {
			return nil, fail("source_lineage_incomplete", "Cycle detected in Codex rollout lineage")
		}
		visited[parent.relPath] = true
		if cur.base.EndByteOffset <= 0 || cur.base.EndOrdinalExclusive <= 0 {
			return nil, fail("source_lineage_incomplete", "Invalid ancestor end_byte_offset or end_ordinal_exclusive in Codex history_base")
		}
		chain = append(chain, codexChainStep{
			meta:          parent,
			maxByteOffset: cur.base.EndByteOffset,
			maxOrdinal:    cur.base.EndOrdinalExclusive,
			isLeaf:        false,
		})
		cur = parent
	}
	for l, r := 0, len(chain)-1; l < r; l, r = l+1, r-1 {
		chain[l], chain[r] = chain[r], chain[l]
	}
	return chain, nil
}

func codexHistoryBaseEqual(a, b *codexHistoryBase) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return strings.TrimSpace(a.ThreadID) == strings.TrimSpace(b.ThreadID) &&
		a.EndByteOffset == b.EndByteOffset &&
		a.EndOrdinalExclusive == b.EndOrdinalExclusive
}

func parseCodexSegment(ctx context.Context, sessionsRoot, wsRoot string, step codexChainStep, hintCallID string, raw *RawConversation, totalBytes *int64, windowIdx *int, cumulativeOrdinal *int64, legacyCheckpoints *[]codexTurnCheckpoint, turnHasAssistant *bool) error {
	pf, err := openPinnedReadOnly(sessionsRoot, step.meta.relPath)
	if err != nil {
		return err
	}
	defer pf.Close()
	if !pf.SameIdentity(step.meta.fileID) {
		return fail("source_lineage_incomplete", "Codex rollout segment changed between discovery and extraction")
	}
	if step.isLeaf {
		raw.FrozenAt = time.Now().UTC()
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
	readN, err := readJSONLLines(ctx, reader, MaxReadLineBytes, MaxChainReadBytes-*totalBytes, step.isLeaf, func(line []byte, _, endOffset int64) error {
		lastEnd = endOffset
		if !step.isLeaf && *cumulativeOrdinal >= step.maxOrdinal {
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
		*cumulativeOrdinal++
		if env.Type == "session_meta" && !metaVerified {
			var p struct {
				ID          string            `json:"id"`
				Cwd         string            `json:"cwd"`
				HistoryMode string            `json:"history_mode"`
				HistoryBase *codexHistoryBase `json:"history_base"`
			}
			if json.Unmarshal(env.Payload, &p) != nil || strings.TrimSpace(p.ID) != step.meta.logicalID {
				return fail("source_lineage_incomplete", "Codex rollout session_meta changed during extraction")
			}
			if strings.TrimSpace(p.Cwd) == "" || !harnesses.SamePath(strings.TrimSpace(p.Cwd), wsRoot) {
				return fail("context_workspace_mismatch", "Codex session workspace does not match target worker workspace")
			}
			if !codexHistoryBaseEqual(p.HistoryBase, step.meta.base) {
				return fail("source_lineage_incomplete", "Codex rollout history_base changed during extraction")
			}
			paginated = strings.EqualFold(strings.TrimSpace(p.HistoryMode), "paginated")
			metaVerified = true
			return nil
		}
		if stopAtCall {
			return nil
		}
		switch env.Type {
		case "compacted":
			handleCodexCompacted(env.Payload, raw, windowIdx)
		case "event_msg":
			handleCodexEventMsg(env.Payload, env.Timestamp, paginated, raw, windowIdx, legacyCheckpoints, turnHasAssistant)
		case "response_item":
			if handleCodexResponseItem(env.Payload, env.Timestamp, paginated, hintCallID, raw, *windowIdx, legacyCheckpoints, turnHasAssistant) {
				stopAtCall = true
			}
		}
		return nil
	})
	*totalBytes += readN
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
		if *cumulativeOrdinal != step.maxOrdinal {
			return fail("source_lineage_incomplete", "Ancestor Codex segment cumulative ordinal did not match history_base.end_ordinal_exclusive")
		}
	}
	return pf.VerifyStable()
}

func handleCodexCompacted(payload json.RawMessage, raw *RawConversation, windowIdx *int) {
	var p struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(payload, &p)
	msg := strings.TrimSpace(p.Message)
	isReset := msg == "" || strings.Contains(string(payload), "<context_window>")
	if isReset {
		raw.CompactionMode = CompactionWindowReset
	} else if raw.CompactionMode != CompactionWindowReset {
		raw.CompactionMode = CompactionStandard
	}
	if msg != "" && !strings.Contains(msg, "gAAAAAB") {
		raw.Summaries = append(raw.Summaries, WindowSummary{
			WindowIndex:    *windowIdx,
			CompactionMode: raw.CompactionMode,
			SummaryText:    msg,
		})
	}
	*windowIdx++
}

func handleCodexEventMsg(payload json.RawMessage, ts string, paginated bool, raw *RawConversation, windowIdx *int, legacyCheckpoints *[]codexTurnCheckpoint, turnHasAssistant *bool) {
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
			if turnHasAssistant != nil {
				*turnHasAssistant = false
			}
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
			raw.Turns = append(raw.Turns, TurnEntry{
				WindowIndex: *windowIdx,
				Role:        role,
				Text:        strings.Join(parts, "\n"),
				Timestamp:   ts,
			})
			if role == "assistant" && turnHasAssistant != nil {
				*turnHasAssistant = true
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
			rollbackLegacyTurns(raw, windowIdx, legacyCheckpoints, turnHasAssistant, rb.NumTurns)
		}
	}
}

func rollbackLegacyTurns(raw *RawConversation, windowIdx *int, checkpoints *[]codexTurnCheckpoint, turnHasAssistant *bool, numTurns int) {
	if numTurns <= 0 {
		return
	}
	if checkpoints != nil && len(*checkpoints) > 0 {
		n := numTurns
		if n > len(*checkpoints) {
			n = len(*checkpoints)
		}
		cp := (*checkpoints)[len(*checkpoints)-n]
		*checkpoints = (*checkpoints)[:len(*checkpoints)-n]
		if cp.turnLen <= len(raw.Turns) {
			raw.Turns = raw.Turns[:cp.turnLen]
		}
		if len(raw.Turns) > 0 {
			raw.Turns[len(raw.Turns)-1].ToolSummary = cp.lastToolSummary
		}
		if cp.summaryLen <= len(raw.Summaries) {
			raw.Summaries = raw.Summaries[:cp.summaryLen]
		}
		*windowIdx = cp.windowIdx
		raw.CompactionMode = cp.compactionMode
		if turnHasAssistant != nil {
			*turnHasAssistant = cp.turnHasAssistant
		}
		return
	}
	removed := 0
	for len(raw.Turns) > 0 && removed < numTurns {
		last := raw.Turns[len(raw.Turns)-1]
		raw.Turns = raw.Turns[:len(raw.Turns)-1]
		if last.Role == "user" {
			removed++
		}
	}
	if turnHasAssistant != nil {
		*turnHasAssistant = len(raw.Turns) > 0 && raw.Turns[len(raw.Turns)-1].Role == "assistant"
	}
}

func handleCodexResponseItem(payload json.RawMessage, ts string, paginated bool, hintCallID string, raw *RawConversation, windowIdx int, legacyCheckpoints *[]codexTurnCheckpoint, turnHasAssistant *bool) bool {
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
			raw.Warnings = appendWarning(raw.Warnings, WarnCodexEncryptedNotesOmitted)
			return false
		}
		if item.Name == "update_plan" {
			if summary := summarizeCodexTool(item.Name, rawArg); summary != "" {
				raw.Summaries = append(raw.Summaries, WindowSummary{
					WindowIndex:    windowIdx,
					CompactionMode: raw.CompactionMode,
					PlanText:       summary,
				})
			}
			return false
		}
		if summary := summarizeCodexTool(item.Name, rawArg); summary != "" && turnHasAssistant != nil && *turnHasAssistant && len(raw.Turns) > 0 {
			last := &raw.Turns[len(raw.Turns)-1]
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
			if legacyCheckpoints != nil {
				lastToolSummary := ""
				if len(raw.Turns) > 0 {
					lastToolSummary = raw.Turns[len(raw.Turns)-1].ToolSummary
				}
				hadAssistant := turnHasAssistant != nil && *turnHasAssistant
				*legacyCheckpoints = append(*legacyCheckpoints, codexTurnCheckpoint{
					turnLen:          len(raw.Turns),
					summaryLen:       len(raw.Summaries),
					windowIdx:        windowIdx,
					compactionMode:   raw.CompactionMode,
					lastToolSummary:  lastToolSummary,
					turnHasAssistant: hadAssistant,
				})
			}
			if turnHasAssistant != nil {
				*turnHasAssistant = false
			}
		}
		var parts []string
		for _, c := range item.Content {
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			raw.Turns = append(raw.Turns, TurnEntry{
				WindowIndex: windowIdx,
				Role:        item.Role,
				Text:        strings.Join(parts, "\n"),
				Timestamp:   ts,
			})
			if item.Role == "assistant" && turnHasAssistant != nil {
				*turnHasAssistant = true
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
