package automation

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	SourceHintOriginMCPMeta = "mcp_meta"
	SourceHintOriginMCPEnv  = "mcp_env"
	SourceHintOriginCLIEnv  = "cli_env"
)

// SourceHint carries caller-side session/turn/call attribution hints from
// trusted local CLI/MCP adapters to the daemon. It is intentionally excluded
// from operations.Hash so retries/replays never change idempotency digests
// and never re-resolve source sessions. Never carries client directory paths.
type SourceHint struct {
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Origin    string `json:"origin,omitempty"`
}

type sourceHintContextKey struct{}

func WithSourceHint(ctx context.Context, hint *SourceHint) context.Context {
	if hint == nil {
		return ctx
	}
	return context.WithValue(ctx, sourceHintContextKey{}, cloneSourceHint(hint))
}

func SourceHintFromContext(ctx context.Context) *SourceHint {
	if ctx == nil {
		return nil
	}
	h, _ := ctx.Value(sourceHintContextKey{}).(*SourceHint)
	return cloneSourceHint(h)
}

func cloneSourceHint(h *SourceHint) *SourceHint {
	if h == nil {
		return nil
	}
	cp := *h
	return &cp
}

func ValidateSourceHint(h *SourceHint) error {
	if h == nil {
		return nil
	}
	hasValue := h.SessionID != "" || h.TurnID != "" || h.CallID != ""
	switch h.Origin {
	case "":
		if hasValue {
			return Fail("invalid_parameters", "source_hint.origin is required when hint identifiers are present")
		}
	case SourceHintOriginMCPMeta, SourceHintOriginMCPEnv, SourceHintOriginCLIEnv:
	default:
		return Fail("invalid_parameters", "Invalid source_hint.origin")
	}
	for _, field := range []struct {
		name string
		val  string
	}{
		{"session_id", h.SessionID},
		{"turn_id", h.TurnID},
		{"call_id", h.CallID},
	} {
		if field.val != "" && !isSafeHintIdentifier(field.val) {
			return &Error{Code: "invalid_parameters", Message: "Invalid source_hint identifier", Field: "source_hint." + field.name}
		}
	}
	return nil
}

func isSafeHintIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 128 || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func wantsCallerSessionContext(raw []byte) bool {
	var envelope struct {
		ContextSource *struct {
			Mode string `json:"mode"`
		} `json:"context_source"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.ContextSource == nil {
		return false
	}
	return envelope.ContextSource.Mode == "caller_session"
}

// cliSourceHint reads only the calling harness's own whitelisted session env vars
// (preventing nested outer-harness env leakage, e.g. Antigravity spawning Codex).
func cliSourceHint(callerID string, rawArgs []byte, getenv func(string) string) *SourceHint {
	if callerID == "" || !wantsCallerSessionContext(rawArgs) {
		return nil
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	var h SourceHint
	switch callerID {
	case "codex":
		h.SessionID = strings.TrimSpace(getenv("CODEX_THREAD_ID"))
		if h.SessionID == "" {
			h.SessionID = strings.TrimSpace(getenv("CODEX_SESSION_ID"))
		}
		h.CallID = strings.TrimSpace(getenv("CODEX_TOOL_CALL_ID"))
	case "claude-code":
		h.SessionID = strings.TrimSpace(getenv("CLAUDE_CODE_SESSION_ID"))
	case "antigravity":
		h.SessionID = strings.TrimSpace(getenv("ANTIGRAVITY_CONVERSATION_ID"))
	default:
		return nil
	}
	if h.SessionID == "" && h.CallID == "" {
		return nil
	}
	h.Origin = SourceHintOriginCLIEnv
	if ValidateSourceHint(&h) != nil {
		return nil
	}
	return &h
}

// mcpSourceHint extracts trusted per-caller session attribution for MCP calls.
// Antigravity MCP strictly accepts only per-request _meta conversation IDs
// ("antigravity.google/conversation_id", with compatibility fallback to
// "conversationId") and never reads process-level ANTIGRAVITY_CONVERSATION_ID.
func mcpSourceHint(callerID string, req *mcp.CallToolRequest, getenv func(string) string) *SourceHint {
	if callerID == "" {
		return nil
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	var meta mcp.Meta
	if req != nil && req.Params != nil {
		meta = req.Params.Meta
	}
	switch callerID {
	case "codex":
		return extractCodexMCPMetaHint(meta)
	case "claude-code":
		sid := strings.TrimSpace(getenv("CLAUDE_CODE_SESSION_ID"))
		if sid == "" {
			return nil
		}
		h := &SourceHint{SessionID: sid, Origin: SourceHintOriginMCPEnv}
		if ValidateSourceHint(h) != nil {
			return nil
		}
		return h
	case "antigravity":
		cid := metaString(meta, "antigravity.google/conversation_id")
		if cid == "" {
			cid = metaString(meta, "conversationId")
		}
		if cid == "" {
			return nil
		}
		h := &SourceHint{SessionID: cid, Origin: SourceHintOriginMCPMeta}
		if ValidateSourceHint(h) != nil {
			return nil
		}
		return h
	default:
		return nil
	}
}

func extractCodexMCPMetaHint(meta mcp.Meta) *SourceHint {
	if len(meta) == 0 {
		return nil
	}
	turnMeta := parseTurnMetaMap(meta["x-codex-turn-metadata"])
	sid := metaString(meta, "threadId")
	if sid == "" {
		sid = metaString(meta, "sessionId")
	}
	if sid == "" {
		sid = mapString(turnMeta, "thread_id")
	}
	turnID := mapString(turnMeta, "turn_id")
	if turnID == "" {
		turnID = metaString(meta, "turnId")
	}
	callID := metaString(meta, "callId")
	if callID == "" {
		callID = mapString(turnMeta, "call_id")
	}
	if sid == "" && turnID == "" && callID == "" {
		return nil
	}
	h := &SourceHint{
		SessionID: sid,
		TurnID:    turnID,
		CallID:    callID,
		Origin:    SourceHintOriginMCPMeta,
	}
	if ValidateSourceHint(h) != nil {
		return nil
	}
	return h
}

func parseTurnMetaMap(raw any) map[string]any {
	switch v := raw.(type) {
	case map[string]any:
		return v
	case string:
		s := strings.TrimSpace(v)
		if s == "" || s[0] != '{' {
			return nil
		}
		var out map[string]any
		if json.Unmarshal([]byte(s), &out) == nil {
			return out
		}
	}
	return nil
}

func metaString(meta mcp.Meta, key string) string {
	if len(meta) == 0 {
		return ""
	}
	s, _ := meta[key].(string)
	return strings.TrimSpace(s)
}

func mapString(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}
