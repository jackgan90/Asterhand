package workers

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// --- Native ACP elicitation/create (ask_question) ---

type agyElicitationField struct {
	key         string
	otherKey    string
	multi       bool
	exactLabels bool
	optionByID  map[string]string // displayed label (or legacy alias) -> native value
	question    InteractionQuestion
}

func (f *agyElicitationField) optionKey(value string) string {
	if f.exactLabels {
		return value
	}
	return strings.ToLower(value)
}

type agyElicitationSchema struct {
	SessionID       string `json:"sessionId"`
	ToolCallID      string `json:"toolCallId"`
	Mode            string `json:"mode"`
	Message         string `json:"message"`
	RequestedSchema struct {
		Properties map[string]agySchemaProperty `json:"properties"`
		Required   []string                     `json:"required"`
	} `json:"requestedSchema"`
}

type agySchemaOption struct {
	Const string `json:"const"`
	Title string `json:"title"`
}

type agySchemaProperty struct {
	Type        string            `json:"type"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Enum        []string          `json:"enum"`
	OneOf       []agySchemaOption `json:"oneOf"`
	Items       *struct {
		Type  string            `json:"type"`
		Enum  []string          `json:"enum"`
		OneOf []agySchemaOption `json:"oneOf"`
		AnyOf []agySchemaOption `json:"anyOf"`
	} `json:"items"`
}

func (s *acpSession) handleAgyElicitationRequest(proc workerProcess, idVal any, params json.RawMessage) {
	var ep agyElicitationSchema
	if err := json.Unmarshal(params, &ep); err != nil {
		_ = s.writeJSONForProc(proc, map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error":   map[string]any{"code": -32602, "message": "invalid elicitation/create params"},
		})
		return
	}
	if ep.Mode != "" && ep.Mode != "form" {
		_ = s.writeJSONForProc(proc, map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error":   map[string]any{"code": -32602, "message": "unsupported elicitation mode"},
		})
		return
	}

	s.mu.Lock()
	active, sid := s.active, s.sessionID
	var handler InteractionHandler
	var turnCtx context.Context
	if active != nil {
		handler, turnCtx = active.onInteraction, active.turnCtx
	}
	live := active != nil && !active.interrupted && (ep.SessionID == "" || ep.SessionID == sid)
	s.mu.Unlock()

	if !live || handler == nil {
		_ = s.writeJSONForProc(proc, map[string]any{"jsonrpc": "2.0", "id": idVal, "result": map[string]any{"action": "cancel"}})
		return
	}

	fields, qs := parseAgyElicitationFields(ep)
	summary := firstNonEmpty(ep.Message, "Antigravity requested user input")
	if len(qs) > 0 && qs[0].Question != "" {
		summary = qs[0].Question
	}
	ireq := InteractionRequest{
		Kind:             InteractionInput,
		ToolName:         "ask_question",
		Summary:          truncateSummary(summary, 160),
		ExplicitRequired: len(ep.RequestedSchema.Properties) > 0,
		Questions:        qs,
	}
	if turnCtx == nil {
		turnCtx = context.Background()
	}

	go func() {
		dec, err := handler(turnCtx, ireq)
		if err != nil {
			dec = InteractionDecision{Decision: DecisionCancelTurn, Message: err.Error()}
		}
		switch dec.Decision {
		case DecisionAnswer:
			content := buildAgyElicitationContent(fields, dec)
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": map[string]any{
					"action":  "accept",
					"content": content,
				},
			})
		case DecisionDeny:
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result":  map[string]any{"action": "decline"},
			})
		default:
			s.mu.Lock()
			if s.active == active {
				if dec.Actor == "policy" {
					s.active.blockedCode = TurnBlockedUserInput
					s.active.blockedMsg = firstNonEmpty(dec.Message, "Blocked interactive question")
				} else {
					s.active.interrupted = true
				}
			}
			s.mu.Unlock()
			_ = s.writeJSONForProc(proc, map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result":  map[string]any{"action": "cancel"},
			})
			if sid != "" {
				_ = s.sendTurnCancelOnce(proc, active, sid)
			}
		}
	}()
}

func parseAgyElicitationFields(ep agyElicitationSchema) ([]agyElicitationField, []InteractionQuestion) {
	props := ep.RequestedSchema.Properties
	otherKeys := map[string]bool{}
	var baseKeys []string
	for k := range props {
		if strings.HasSuffix(k, "_other") {
			base := strings.TrimSuffix(k, "_other")
			if _, ok := props[base]; ok {
				otherKeys[k] = true
				continue
			}
		}
		baseKeys = append(baseKeys, k)
	}
	sort.Slice(baseKeys, func(i, j int) bool {
		ni, oki := parseQIndex(baseKeys[i])
		nj, okj := parseQIndex(baseKeys[j])
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return baseKeys[i] < baseKeys[j]
	})

	reqSet := map[string]bool{}
	for _, rk := range ep.RequestedSchema.Required {
		reqSet[rk] = true
	}
	fields := make([]agyElicitationField, 0, len(baseKeys))
	qs := make([]InteractionQuestion, 0, len(baseKeys))
	for _, k := range baseKeys {
		prop := props[k]
		f := agyElicitationField{
			key:        k,
			multi:      prop.Type == "array",
			optionByID: map[string]string{},
		}
		if otherKeys[k+"_other"] {
			f.otherKey = k + "_other"
		}
		q := InteractionQuestion{
			ID:       k,
			Question: firstNonEmpty(prop.Title, prop.Description, k),
			Multi:    f.multi,
			IsOther:  f.otherKey != "" || (len(prop.OneOf) == 0 && len(prop.Enum) == 0 && prop.Items == nil),
			Required: reqSet[k],
		}
		// anyOf labels may differ only by case or match another choice's hidden ID.
		f.exactLabels = f.multi && prop.Items != nil && len(prop.Items.AnyOf) > 0
		addOpt := func(c, title string) {
			label := firstNonEmpty(title, c)
			if label == "" {
				return
			}
			val := firstNonEmpty(c, label)
			q.Options = append(q.Options, InteractionOption{Label: label})
			f.optionByID[f.optionKey(label)] = val
			if !f.exactLabels {
				f.optionByID[strings.ToLower(val)] = val
			}
		}
		for _, o := range prop.OneOf {
			addOpt(o.Const, o.Title)
		}
		for _, e := range prop.Enum {
			addOpt(e, e)
		}
		if prop.Items != nil {
			for _, o := range prop.Items.AnyOf {
				addOpt(o.Const, o.Title)
			}
			for _, o := range prop.Items.OneOf {
				addOpt(o.Const, o.Title)
			}
			for _, e := range prop.Items.Enum {
				addOpt(e, e)
			}
		}
		f.question = q
		fields = append(fields, f)
		qs = append(qs, q)
	}
	if len(qs) == 0 {
		q := InteractionQuestion{ID: "answer", Question: firstNonEmpty(ep.Message, "Provide input"), IsOther: true}
		fields = append(fields, agyElicitationField{key: "answer", question: q})
		qs = append(qs, q)
	}
	return fields, qs
}

func parseQIndex(k string) (int, bool) {
	if !strings.HasPrefix(k, "q") || len(k) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(k[1:])
	return n, err == nil
}

func buildAgyElicitationContent(fields []agyElicitationField, dec InteractionDecision) map[string]any {
	content := map[string]any{}
	fallbackText := strings.TrimSpace(dec.Text)
	usedFallback := false
	for _, f := range fields {
		rawVals := dec.Answers[f.key]
		if len(rawVals) == 0 && f.question.Question != "" {
			rawVals = dec.Answers[f.question.Question]
		}
		var vals []string
		for _, v := range rawVals {
			if tv := strings.TrimSpace(v); tv != "" {
				vals = append(vals, tv)
			}
		}
		if len(vals) == 0 && !usedFallback && fallbackText != "" {
			vals = []string{fallbackText}
			usedFallback = true
		}
		if len(vals) == 0 {
			continue
		}
		if f.multi {
			var chosen []string
			var custom []string
			for _, v := range vals {
				v = strings.TrimSpace(v)
				if v == "" {
					continue
				}
				if mapped, ok := f.optionByID[f.optionKey(v)]; ok {
					chosen = append(chosen, mapped)
				} else if f.otherKey != "" {
					custom = append(custom, v)
				} else {
					chosen = append(chosen, v)
				}
			}
			if len(chosen) > 0 {
				content[f.key] = chosen
			}
			// Web and desktop send a single question's free text separately from checked options.
			if len(fields) == 1 && f.otherKey != "" && !usedFallback && fallbackText != "" {
				custom = append(custom, fallbackText)
			}
			if len(custom) > 0 && f.otherKey != "" {
				content[f.otherKey] = strings.Join(custom, ", ")
			}
			continue
		}
		v := ""
		for i := len(vals) - 1; i >= 0; i-- {
			if cand := strings.TrimSpace(vals[i]); cand != "" {
				v = cand
				break
			}
		}
		if v == "" {
			continue
		}
		if mapped, ok := f.optionByID[f.optionKey(v)]; ok {
			content[f.key] = mapped
		} else if f.otherKey != "" {
			content[f.otherKey] = v
		} else {
			content[f.key] = v
		}
	}
	if len(content) == 0 && fallbackText != "" {
		content["answer"] = fallbackText
	}
	return content
}
