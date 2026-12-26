// Package platformbridge validates, normalizes, and frames platform tool calls
// against the shared declarative contract embedded in workspaceplugin.
package platformbridge

import (
	"encoding/json"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/executor/workspaceplugin"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

type FieldSpec struct {
	Type                               string
	Enum                               []string
	Minimum, Maximum                   float64
	MaxLength, MaxItems, MaxProperties int
	Items, AdditionalProperties        *FieldSpec
}

type ActionSpec struct {
	Fields, Required string
	Defaults         contract.PlatformArgs
	ReadOnly         bool
}

type ToolSpec struct {
	ActionSpec
	Subsystem      string
	Actions        map[string]ActionSpec
	FieldOverrides map[string]FieldSpec
}

type platformNormalizeRules struct {
	EncodingAliases     map[string]string `json:"encodingAliases"`
	RoleIDDefault       string            `json:"roleIdDefault"`
	RoleIDPattern       string            `json:"roleIdPattern"`
	MaxObjectKeyBytes   int               `json:"maxObjectKeyBytes"`
	ReplyChoices        []string          `json:"replyChoices"`
	ConditionalDefaults struct {
		CodingHarnessesList struct {
			ModelsLimit   float64 `json:"models_limit"`
			RefreshModels bool    `json:"refresh_models"`
		} `json:"coding_harnesses_list"`
		CodingWorkersList struct {
			Limit         float64 `json:"limit"`
			IncludeClosed bool    `json:"include_closed"`
		} `json:"coding_workers_list"`
		CodingWorkerCreate struct {
			NonWorkspaceWriteApprovalMode string `json:"nonWorkspaceWriteApprovalMode"`
		} `json:"coding_worker_create"`
	} `json:"conditionalDefaults"`
}

var (
	schema = func() struct {
		Tools  map[string]ToolSpec
		Fields map[string]FieldSpec
	} {
		var s struct {
			Tools  map[string]ToolSpec
			Fields map[string]FieldSpec
		}
		if err := json.Unmarshal([]byte(workspaceplugin.PlatformSchema), &s); err != nil {
			panic(err)
		}
		return s
	}()

	rules = func() platformNormalizeRules {
		var envelope struct {
			Platform platformNormalizeRules `json:"platform"`
		}
		if err := json.Unmarshal([]byte(workspaceplugin.NormalizeRules), &envelope); err != nil {
			panic(err)
		}
		return envelope.Platform
	}()

	drivePathRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	roleIDRe    = regexp.MustCompile(rules.RoleIDPattern)
)

// Tools returns a shallow copy of the declared platform tool specifications.
func Tools() map[string]ToolSpec {
	out := make(map[string]ToolSpec, len(schema.Tools))
	for k, v := range schema.Tools {
		out[k] = v
	}
	return out
}

// CommandLogCursorLimit is shared with the plugin via the embedded schema.
func CommandLogCursorLimit() int {
	return schema.Tools["local_command_run_status"].FieldOverrides["cursor"].MaxLength
}

func IsTool(tool string) bool {
	_, ok := schema.Tools[tool]
	return ok
}

func IsRestartSafeTool(tool string) bool {
	return schema.Tools[tool].ReadOnly
}

func fieldValid(field FieldSpec, value any) bool {
	switch field.Type {
	case "string":
		v, ok := value.(string)
		return ok && (field.MaxLength == 0 || len(v) <= field.MaxLength) && (len(field.Enum) == 0 || slices.Contains(field.Enum, v))
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		v, ok := value.(float64)
		return ok && math.Trunc(v) == v && v >= field.Minimum && v <= field.Maximum
	case "array":
		v, ok := value.([]any)
		return ok && len(v) <= field.MaxItems && slices.IndexFunc(v, func(x any) bool { return !fieldValid(*field.Items, x) }) == -1
	case "object":
		v, ok := value.(map[string]any)
		if !ok || len(v) == 0 || len(v) > field.MaxProperties {
			return false
		}
		for key, entry := range v {
			if key == "" || len(key) > rules.MaxObjectKeyBytes || !fieldValid(*field.AdditionalProperties, entry) {
				return false
			}
		}
		return true
	}
	return false
}

func DefaultAction(tool string, a contract.PlatformArgs) string {
	switch tool {
	case "local_command_run_status":
		if a.String("run_id") == "" {
			return "list"
		}
		if a.Int("wait_seconds") > 0 {
			return "wait"
		}
		return "status"
	case "coding_worker_send":
		return "send"
	case "coding_worker_wait":
		return "wait"
	}
	return ""
}

func fieldSpecFor(spec ToolSpec, key, action string) FieldSpec {
	if key == "action" {
		return FieldSpec{Type: "string", Enum: []string{action}}
	}
	if override, ok := spec.FieldOverrides[key]; ok {
		return override
	}
	return schema.Fields[key]
}

func NormalizeArgs(tool string, raw json.RawMessage) (contract.PlatformArgs, string, string, bool, error) {
	spec, ok := schema.Tools[tool]
	var a contract.PlatformArgs
	invalid := contract.Fail("invalid_request")
	if !ok || !utf8.Valid(raw) || json.Unmarshal(raw, &a) != nil || a == nil {
		return nil, "", "", false, invalid
	}
	action := DefaultAction(tool, a)
	actionSpec := ActionSpec{}
	if spec.Actions != nil {
		if a.Has("action") {
			action = a.String("action")
		}
		actionSpec, ok = spec.Actions[action]
		if !ok {
			return nil, "", "", false, invalid
		}
	}
	allowed := strings.Fields(spec.Fields + " " + actionSpec.Fields)
	for key, value := range a {
		field := fieldSpecFor(spec, key, action)
		if !slices.Contains(allowed, key) || !fieldValid(field, value) {
			return nil, "", "", false, invalid
		}
		if number, ok := value.(float64); ok && number == 0 {
			a[key] = float64(0)
		}
	}
	for _, key := range strings.Fields(spec.Required + " " + actionSpec.Required) {
		if !a.Has(key) || (fieldSpecFor(spec, key, action).Type == "string" && trimSpace(a.String(key)) == "") {
			return nil, "", "", false, invalid
		}
	}
	if !normalizeOptions(tool, action, a) {
		return nil, "", "", false, invalid
	}
	for _, defaults := range []contract.PlatformArgs{spec.Defaults, actionSpec.Defaults} {
		for key, value := range defaults {
			if !a.Has(key) {
				a[key] = value
			}
		}
	}
	if action != "" {
		a["action"] = action
	}
	encoded, err := json.Marshal([]any{tool, a})
	if err != nil {
		return nil, "", "", false, invalid
	}
	longTimeout := action == "wait" || (tool == "coding_harnesses_list" && a.Bool("include_models"))
	return a, action, contract.Revision(encoded), longTimeout, nil
}

func trimSpace(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x09 && r <= 0x0d || r >= 0x2000 && r <= 0x200a
	})
}

func normalizeOptions(tool, action string, a contract.PlatformArgs) bool {
	switch tool {
	case "local_commands_list":
		a["query"] = strings.TrimLeft(trimSpace(a.String("query")), "/")
	case "local_command_run_status":
		if a.Has("encoding") {
			input := strings.ToLower(trimSpace(a.String("encoding")))
			normalized, ok := rules.EncodingAliases[input]
			if !ok {
				return false
			}
			a["encoding"] = normalized
		}
		if action == "status" && a.Int("wait_seconds") != 0 || action == "wait" && a.Has("wait_seconds") && a.Int("wait_seconds") == 0 {
			return false
		}
	case "coding_harnesses_list":
		if a.Bool("include_models") {
			if a.String("harness_id") == "" {
				return false
			}
			if !a.Has("models_limit") {
				a["models_limit"] = rules.ConditionalDefaults.CodingHarnessesList.ModelsLimit
			}
			if !a.Has("refresh_models") {
				a["refresh_models"] = rules.ConditionalDefaults.CodingHarnessesList.RefreshModels
			}
		} else if a.Has("models_cursor") || a.Has("models_limit") || a.Has("refresh_models") {
			return false
		}
	case "coding_workers_list":
		if a.Has("worker_id") {
			return trimSpace(a.String("worker_id")) != "" && !a.Has("workspace_root") && !a.Has("include_closed") && !a.Has("limit") && !a.Has("cursor")
		}
		if !a.Has("limit") {
			a["limit"] = rules.ConditionalDefaults.CodingWorkersList.Limit
		}
		if !a.Has("include_closed") {
			a["include_closed"] = rules.ConditionalDefaults.CodingWorkersList.IncludeClosed
		}
	case "coding_worker_create":
		if !absoluteLocalPath(a.String("workspace_root")) {
			return false
		}
		if a.String("access_mode") != "workspace_write" {
			if a.String("approval_mode") == "ask_human" {
				return false
			}
			a["approval_mode"] = rules.ConditionalDefaults.CodingWorkerCreate.NonWorkspaceWriteApprovalMode
		}
	case "coding_worker_send":
		for _, path := range a.Strings("artifact_paths") {
			path = strings.TrimLeftFunc(path, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
			if strings.HasPrefix(strings.ReplaceAll(path, `\`, "/"), "//") {
				return false
			}
		}
		if action == "reply" {
			count := 0
			for _, k := range rules.ReplyChoices {
				if a.Has(k) {
					count++
				}
			}
			return count == 1 && (!a.Has("text") || trimSpace(a.String("text")) != "") && (!a.Has("escalate_to_human") || a.Bool("escalate_to_human"))
		}
	case "coding_worker_wait":
		return !(action == "wait" && a.Has("wait_seconds") && a.Int("wait_seconds") == 0 || a.Has("after_seq") && a.Has("before_seq"))
	case "node_chat_send":
		if a.Has("role_id") {
			roleID := a.String("role_id")
			return roleID == rules.RoleIDDefault || roleIDRe.MatchString(roleID)
		}
	}
	return true
}

func absoluteLocalPath(path string) bool {
	posix := strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "/\\")
	return !strings.ContainsRune(path, 0) && (posix || drivePathRe.MatchString(path))
}

// LocalPath checks syntax for the host OS without resolving the path.
func LocalPath(path string) bool {
	return absoluteLocalPath(path) && filepath.IsAbs(path)
}
