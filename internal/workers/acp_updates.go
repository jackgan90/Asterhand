package workers

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type acpSessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Name          string          `json:"name"`
	Title         string          `json:"title"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	Args          json.RawMessage `json:"args"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	Content       json.RawMessage `json:"content"`
}

func (s *acpSession) handleSessionUpdate(proc workerProcess, raw json.RawMessage) {
	var env struct {
		SessionID string           `json:"sessionId"`
		Update    acpSessionUpdate `json:"update"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	u := env.Update
	s.mu.Lock()
	if s.proc != proc {
		s.mu.Unlock()
		return
	}
	active := s.active
	if active == nil {
		s.mu.Unlock()
		return
	}
	if env.SessionID != "" && s.sessionID != "" && env.SessionID != s.sessionID {
		s.mu.Unlock()
		return
	}
	sessionVerified := env.SessionID != "" && env.SessionID == s.sessionID
	if !s.dialect().shouldAcceptSessionUpdateLocked(s, active, sessionVerified) {
		s.mu.Unlock()
		return
	}
	var acceptEv *AdapterEvent
	claimAcceptLocked := func() {
		if sessionVerified && !active.acceptedSent && active.onEvent != nil {
			active.acceptedSent = true
			acceptEv = &AdapterEvent{
				Kind:            "turn_accepted",
				NativeSessionID: s.sessionID,
				AttemptTurnID:   active.attemptTurnID,
			}
		}
	}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		claimAcceptLocked()
		start := active.answerBuf.Len()
		ev := AdapterEvent{Kind: "delta", Bytes: active.appendMessageLocked(u)}
		if ev.Bytes > 0 && s.dialect().harnessID() == harnesses.HarnessAntigravity {
			ev.VisibleDelta = active.answerBuf.String()[start:]
			ev.ItemID = active.nextCommentaryID()
		}
		onEvent := active.onEvent
		s.mu.Unlock()
		if onEvent != nil {
			if acceptEv != nil {
				onEvent(*acceptEv)
			}
			onEvent(ev)
		}
		return
	case "agent_thought_chunk":
		claimAcceptLocked()
		if active.answerBuf.Len() > 0 {
			active.needParagraphBreak = true
		}
		onEvent := active.onEvent
		s.mu.Unlock()
		if onEvent != nil {
			if acceptEv != nil {
				onEvent(*acceptEv)
			}
			onEvent(AdapterEvent{Kind: "progress", Summary: "Thinking...", Bytes: len(raw)})
		}
		return
	case "tool_call":
		claimAcceptLocked()
		flushed, kind, label := active.recordToolCallLocked(u)
		onEvent := active.onEvent
		s.mu.Unlock()
		u.emitToolCall(onEvent, acceptEv, flushed, kind, label)
		return
	case "tool_call_update":
		kind, label := active.recordToolUpdateLocked(u)
		onEvent := active.onEvent
		s.mu.Unlock()
		u.emitToolUpdate(onEvent, kind, label)
		return
	case "usage_update":
		onEvent := active.onEvent
		s.mu.Unlock()
		if onEvent != nil {
			onEvent(AdapterEvent{Kind: "progress"})
		}
		return
	default:
		s.mu.Unlock()
	}
}

func (active *acpActiveTurn) appendMessageLocked(u acpSessionUpdate) int {
	chunkBytes := 0
	if txt := extractACPChunkText(u.Content); txt != "" {
		chunkBytes = len(txt)
		if active.needParagraphBreak {
			if active.answerBuf.Len() > 0 && !strings.HasSuffix(active.answerBuf.String(), "\n") && !strings.HasPrefix(txt, "\n") {
				active.answerBuf.WriteString("\n\n")
			}
			active.needParagraphBreak = false
		}
		active.answerBuf.WriteString(txt)
	}
	return chunkBytes
}

func extractACPChunkText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Text
	}
	return ""
}

func (active *acpActiveTurn) nextCommentaryID() string {
	return fmt.Sprintf("%s_c%d", active.turnID, active.commentarySeq+1)
}

func (active *acpActiveTurn) recordToolCallLocked(u acpSessionUpdate) (*NativeItem, string, string) {
	var flushed *NativeItem
	if pre := strings.TrimSpace(active.answerBuf.String()); pre != "" {
		it := NativeItem{
			ItemID: active.nextCommentaryID(),
			Type:   "agentMessage",
			Phase:  "commentary",
			Text:   pre,
		}
		active.commentarySeq++
		active.commentaryItems = append(active.commentaryItems, it)
		flushed = &it
	}
	active.answerBuf.Reset()
	active.needParagraphBreak = false

	baseTitle := firstNonEmpty(u.Title, u.Name, u.Kind, "tool")
	kind := classifyACPToolKind(firstNonEmpty(u.Kind, u.Name, u.Title, "tool"))
	label := summarizeACPToolCall(baseTitle, u.RawInput)
	if u.ToolCallID != "" {
		active.toolTitles[u.ToolCallID] = label
		active.toolKinds[u.ToolCallID] = kind
		if len(u.RawInput) > 0 {
			active.toolRawInputs[u.ToolCallID] = append(json.RawMessage(nil), u.RawInput...)
		}
	}
	return flushed, kind, label
}

func (active *acpActiveTurn) recordToolUpdateLocked(u acpSessionUpdate) (string, string) {
	prev := active.toolTitles[u.ToolCallID]
	kind := active.toolKinds[u.ToolCallID]
	if kind == "" {
		kind = classifyACPToolKind(firstNonEmpty(u.Kind, u.Name, u.Title, "tool"))
		if u.ToolCallID != "" {
			active.toolKinds[u.ToolCallID] = kind
		}
	}
	label := prev
	if label == "" || len(u.RawInput) > 0 {
		label = summarizeACPToolCall(firstNonEmpty(u.Title, prev, u.Kind, "tool"), u.RawInput)
		if u.ToolCallID != "" && label != "" {
			active.toolTitles[u.ToolCallID] = label
		}
	}
	return kind, label
}

func (u acpSessionUpdate) emitToolCall(onEvent func(AdapterEvent), acceptEv *AdapterEvent, flushed *NativeItem, kind, label string) {
	if onEvent != nil {
		if acceptEv != nil {
			onEvent(*acceptEv)
		}
		if flushed != nil {
			onEvent(AdapterEvent{
				Kind:    "commentary",
				ItemID:  flushed.ItemID,
				Phase:   "commentary",
				Summary: truncateSummary(flushed.Text, 160),
				Item:    flushed,
			})
		}
		onEvent(AdapterEvent{Kind: kind, ItemID: u.ToolCallID, Summary: truncateSummary(label, 160), ToolStatus: "running"})
	}
}

func (u acpSessionUpdate) emitToolUpdate(onEvent func(AdapterEvent), kind, label string) {
	if onEvent != nil && (u.Status == "completed" || u.Status == "failed") {
		summary := label + " (" + u.Status + ")"
		var code *int
		if kind == "command" {
			code = extractACPExitCode(u.Content)
		}
		if u.Status == "failed" {
			if reason := extractACPToolFailure(u.Content, u.RawOutput); reason != "" {
				summary = label + " (failed: " + reason + ")"
			}
		} else if code != nil && *code != 0 {
			summary = label + " (exit " + strconv.Itoa(*code) + ")"
		}
		onEvent(AdapterEvent{
			Kind:       kind,
			ItemID:     u.ToolCallID,
			Summary:    truncateSummary(summary, 200),
			ToolStatus: u.Status,
			ExitCode:   code,
		})
	}
}
