package contexts

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type claudeNode struct {
	uuid              string
	parentUUID        string
	logicalParentUUID string
	recordType        string
	subtype           string
	isSidechain       bool
	isCompactSummary  bool
	cwd               string
	timestamp         string
	role              string
	text              string
	toolSummary       string
	order             int
}

func readClaudeConversation(ctx context.Context, userHome, sessionID, hintCallID, wsRoot string, nowFn func() time.Time) (RawConversation, error) {
	projectsRoot := filepath.Join(userHome, ".claude", "projects")
	relPath, err := locateClaudeSessionFile(projectsRoot, sessionID, wsRoot)
	if err != nil {
		return RawConversation{}, err
	}
	pf, err := openPinnedReadOnly(projectsRoot, relPath)
	if err != nil {
		return RawConversation{}, err
	}
	defer pf.Close()
	frozenAt := nowFn().UTC()

	nodes := map[string]*claudeNode{}
	var ordered []*claudeNode
	var lastPromptLeaf string
	orderIdx := 0

	_, err = readJSONLLines(ctx, pf.Reader(), MaxReadLineBytes, MaxChainReadBytes, true, func(line []byte, _, _ int64) error {
		if isClaudeNoiseLine(line) {
			return nil
		}
		var rec struct {
			Type              string          `json:"type"`
			Subtype           string          `json:"subtype"`
			UUID              string          `json:"uuid"`
			ParentUUID        string          `json:"parentUuid"`
			LogicalParentUUID string          `json:"logicalParentUuid"`
			LeafUUID          string          `json:"leafUuid"`
			IsSidechain       bool            `json:"isSidechain"`
			IsCompactSummary  bool            `json:"isCompactSummary"`
			Cwd               string          `json:"cwd"`
			Timestamp         string          `json:"timestamp"`
			Message           json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		if rec.Type == "last-prompt" && strings.TrimSpace(rec.LeafUUID) != "" {
			lastPromptLeaf = strings.TrimSpace(rec.LeafUUID)
			return nil
		}
		if rec.IsSidechain || strings.TrimSpace(rec.UUID) == "" {
			return nil
		}
		if rec.Type != "user" && rec.Type != "assistant" && !(rec.Type == "system" && rec.Subtype == "compact_boundary") {
			return nil
		}
		role, text, toolSummary := parseClaudeMessage(rec.Message, hintCallID)
		node := &claudeNode{
			uuid:              strings.TrimSpace(rec.UUID),
			parentUUID:        strings.TrimSpace(rec.ParentUUID),
			logicalParentUUID: strings.TrimSpace(rec.LogicalParentUUID),
			recordType:        rec.Type,
			subtype:           rec.Subtype,
			isSidechain:       rec.IsSidechain,
			isCompactSummary:  rec.IsCompactSummary,
			cwd:               strings.TrimSpace(rec.Cwd),
			timestamp:         rec.Timestamp,
			role:              role,
			text:              text,
			toolSummary:       toolSummary,
			order:             orderIdx,
		}
		orderIdx++
		nodes[node.uuid] = node
		ordered = append(ordered, node)
		return nil
	})
	if err != nil {
		return RawConversation{}, err
	}
	if err := pf.VerifyStable(); err != nil {
		return RawConversation{}, err
	}

	chain, err := reconstructClaudeAncestry(nodes, ordered, lastPromptLeaf)
	if err != nil {
		return RawConversation{}, err
	}
	// Verify workspace ownership strictly on the reconstructed main ancestry
	// chain (never trusting cwd from filtered sidechains or dead branches).
	foundMainCwd := false
	for _, n := range chain {
		if n.cwd == "" {
			continue
		}
		foundMainCwd = true
		if !harnesses.SamePath(n.cwd, wsRoot) {
			return RawConversation{}, fail("context_workspace_mismatch", "Claude Code session workspace does not match target worker workspace")
		}
	}
	if !foundMainCwd {
		return RawConversation{}, fail("context_workspace_mismatch", "Claude Code main conversation chain is missing workspace cwd metadata")
	}

	raw := RawConversation{
		SourceHarness:  harnesses.HarnessClaudeCode,
		SourceRef:      formatSourceRef(harnesses.HarnessClaudeCode, sessionID),
		WorkspaceRoot:  wsRoot,
		CompactionMode: CompactionNone,
		SourceWindows:  1,
		FrozenAt:       frozenAt,
	}
	windowIdx := 0
	for _, n := range chain {
		if n.recordType == "system" && n.subtype == "compact_boundary" {
			raw.CompactionMode = CompactionStandard
			windowIdx++
			continue
		}
		if n.isCompactSummary {
			if strings.TrimSpace(n.text) != "" {
				raw.Summaries = append(raw.Summaries, WindowSummary{
					WindowIndex:    max(0, windowIdx-1),
					CompactionMode: CompactionStandard,
					SummaryText:    n.text,
				})
			}
			continue
		}
		if n.text == "" && n.toolSummary == "" {
			continue
		}
		raw.Turns = append(raw.Turns, TurnEntry{
			WindowIndex: windowIdx,
			Role:        n.role,
			Text:        n.text,
			ToolSummary: n.toolSummary,
			Timestamp:   n.timestamp,
		})
	}
	raw.SourceWindows = windowIdx + 1
	return raw, nil
}

func locateClaudeSessionFile(projectsRoot, sessionID, wsRoot string) (string, error) {
	fileName := sessionID + ".jsonl"
	encoded := encodeClaudeProjectDir(wsRoot)
	candidateRel := filepath.Join(encoded, fileName)
	if pf, err := openPinnedReadOnly(projectsRoot, candidateRel); err == nil {
		pf.Close()
		return candidateRel, nil
	}
	dirs, err := safeReadDirNames(projectsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fail("source_session_unverified", "Claude Code projects directory does not exist")
		}
		return "", err
	}
	var hits []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		rel := filepath.Join(d.Name(), fileName)
		if pf, err := openPinnedReadOnly(projectsRoot, rel); err == nil {
			pf.Close()
			hits = append(hits, rel)
		}
	}
	if len(hits) == 0 {
		return "", fail("source_session_unverified", "Claude Code session file was not found")
	}
	if len(hits) > 1 {
		return "", fail("source_branch_ambiguous", "Multiple Claude Code project directories matched the same session ID")
	}
	return hits[0], nil
}

func encodeClaudeProjectDir(wsRoot string) string {
	cleaned := filepath.Clean(wsRoot)
	var b strings.Builder
	b.Grow(len(cleaned))
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if c == ':' || c == '\\' || c == '/' {
			b.WriteByte('-')
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isClaudeNoiseLine(line []byte) bool {
	if bytes.Contains(line, []byte(`"api-request-blob"`)) ||
		bytes.Contains(line, []byte(`"type":"attachment"`)) ||
		bytes.Contains(line, []byte(`"type": "attachment"`)) ||
		bytes.Contains(line, []byte(`"atis-latch"`)) {
		return true
	}
	return false
}

func parseClaudeMessage(raw json.RawMessage, hintCallID string) (role, text, toolSummary string) {
	if len(raw) == 0 {
		return "", "", ""
	}
	var msg struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return "", "", ""
	}
	role = normalizeTurnRole(msg.Role)
	trimmed := bytes.TrimSpace(msg.Content)
	if len(trimmed) == 0 {
		return role, "", ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return role, strings.TrimSpace(s), ""
		}
		return role, "", ""
	}
	var blocks []struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Text  string          `json:"text"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(trimmed, &blocks) != nil {
		return role, "", ""
	}
	var texts []string
	var tools []string
	for _, blk := range blocks {
		switch blk.Type {
		case "text":
			if t := strings.TrimSpace(blk.Text); t != "" {
				texts = append(texts, t)
			}
		case "thinking":
			continue
		case "tool_use":
			if hintCallID != "" && blk.ID == hintCallID {
				continue
			}
			if strings.Contains(blk.Name, "workers_create") {
				continue
			}
			if blk.Name != "" {
				tools = append(tools, blk.Name)
			}
		}
	}
	return role, strings.Join(texts, "\n"), truncateUTF8(strings.Join(tools, ", "), 240)
}

func reconstructClaudeAncestry(nodes map[string]*claudeNode, ordered []*claudeNode, lastPromptLeaf string) ([]*claudeNode, error) {
	if len(ordered) == 0 {
		return nil, fail("context_source_empty", "Claude Code session contains no conversational nodes")
	}
	var leaf *claudeNode
	if lastPromptLeaf != "" {
		leaf = nodes[lastPromptLeaf]
		if leaf == nil {
			return nil, fail("source_branch_ambiguous", "Explicit last-prompt.leafUuid was not found in main Claude Code session graph")
		}
	}
	if leaf == nil {
		hasChild := map[string]bool{}
		for _, n := range ordered {
			if n.parentUUID != "" {
				hasChild[n.parentUUID] = true
			}
			if n.logicalParentUUID != "" {
				hasChild[n.logicalParentUUID] = true
			}
		}
		var leaves []*claudeNode
		for _, n := range ordered {
			if !hasChild[n.uuid] {
				leaves = append(leaves, n)
			}
		}
		if len(leaves) == 1 {
			leaf = leaves[0]
		} else if len(leaves) > 1 {
			return nil, fail("source_branch_ambiguous", "Multiple Claude Code branch leaves exist without last-prompt.leafUuid")
		}
	}
	if leaf == nil {
		return nil, fail("source_branch_ambiguous", "Unable to determine active Claude Code leaf node")
	}

	var chain []*claudeNode
	seen := map[string]bool{}
	cur := leaf
	for cur != nil {
		if seen[cur.uuid] {
			return nil, fail("source_branch_ambiguous", "Cycle detected in Claude Code ancestry chain")
		}
		seen[cur.uuid] = true
		chain = append(chain, cur)
		parentID := cur.parentUUID
		if cur.recordType == "system" && cur.subtype == "compact_boundary" && cur.logicalParentUUID != "" {
			parentID = cur.logicalParentUUID
		}
		if parentID == "" {
			break
		}
		next, ok := nodes[parentID]
		if !ok {
			return nil, fail("source_branch_ambiguous", "Broken parentUuid link in Claude Code ancestry chain")
		}
		cur = next
	}
	for l, r := 0, len(chain)-1; l < r; l, r = l+1, r-1 {
		chain[l], chain[r] = chain[r], chain[l]
	}
	return chain, nil
}
