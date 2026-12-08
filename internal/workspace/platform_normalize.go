package workspace

import (
	"encoding/json"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/executor/workspaceplugin"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

type platformField struct {
	Type                               string
	Enum                               []string
	Minimum, Maximum                   float64
	MaxLength, MaxItems, MaxProperties int
	Items, AdditionalProperties        *platformField
}

type platformActionSpec struct {
	Fields, Required string
	Defaults         PlatformArgs
	ReadOnly         bool
}

type platformToolSpec struct {
	platformActionSpec
	Subsystem      string
	Actions        map[string]platformActionSpec
	FieldOverrides map[string]platformField
}

var platformSchema = func() struct {
	Tools  map[string]platformToolSpec
	Fields map[string]platformField
} {
	var schema struct {
		Tools  map[string]platformToolSpec
		Fields map[string]platformField
	}
	if err := json.Unmarshal([]byte(workspaceplugin.PlatformSchema), &schema); err != nil {
		panic(err)
	}
	return schema
}()

// PlatformCommandLogCursorLimit is shared with the plugin via the schema.
func PlatformCommandLogCursorLimit() int {
	return platformSchema.Tools["local_command_run_status"].FieldOverrides["cursor"].MaxLength
}

func isPlatformTool(tool string) bool {
	_, ok := platformSchema.Tools[tool]
	return ok
}

func isRestartSafePlatformTool(tool string) bool {
	return platformSchema.Tools[tool].ReadOnly
}

func requiresWorkspaceReconciliation(tool string) bool {
	return !isRestartSafeReadTool(tool) && !isPlatformTool(tool)
}

func platformFieldValid(field platformField, value any) bool {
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
		return ok && len(v) <= field.MaxItems && slices.IndexFunc(v, func(x any) bool { return !platformFieldValid(*field.Items, x) }) == -1
	case "object":
		v, ok := value.(map[string]any)
		if !ok || len(v) == 0 || len(v) > field.MaxProperties {
			return false
		}
		for key, entry := range v {
			if key == "" || len(key) > 512 || !platformFieldValid(*field.AdditionalProperties, entry) {
				return false
			}
		}
		return true
	}
	return false
}

var platformDrivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
var platformRFC3339 = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:Z|[+-](\d\d):(\d\d))$`)

func defaultPlatformAction(tool string, a PlatformArgs) string {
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
	case "node_task_status":
		if a.String("task_id") != "" {
			return "get"
		}
		return "list"
	}
	return ""
}

func normalizePlatformArgs(tool string, raw json.RawMessage) (PlatformArgs, string, string, error) {
	spec, ok := platformSchema.Tools[tool]
	var a PlatformArgs
	invalid := fail("invalid_request")
	if !ok || !utf8.Valid(raw) || json.Unmarshal(raw, &a) != nil || a == nil {
		return nil, "", "", invalid
	}
	action := defaultPlatformAction(tool, a)
	actionSpec := platformActionSpec{}
	if spec.Actions != nil {
		if a.Has("action") {
			action = a.String("action")
		}
		actionSpec, ok = spec.Actions[action]
		if !ok {
			return nil, "", "", invalid
		}
	}
	allowed := strings.Fields(spec.Fields + " " + actionSpec.Fields)
	for key, value := range a {
		field := platformSchema.Fields[key]
		if override, ok := spec.FieldOverrides[key]; ok {
			field = override
		}
		switch key {
		case "action":
			field = platformField{Type: "string", Enum: []string{action}}
		case "cursor":
			if tool == "coding_worker_wait" {
				field = platformField{Type: "integer", Maximum: 9007199254740991}
			}
		case "part":
			field = platformField{Type: "string", Enum: []string{"answer", "prompt"}}
			if tool == "node_task_status" {
				field.Enum = []string{"summary", "result", "goal", "error", "question", "artifacts"}
			}
		}
		if !slices.Contains(allowed, key) || !platformFieldValid(field, value) {
			return nil, "", "", invalid
		}
		if number, ok := value.(float64); ok && number == 0 {
			a[key] = float64(0)
		}
	}
	for _, key := range strings.Fields(spec.Required + " " + actionSpec.Required) {
		if !a.Has(key) || (platformSchema.Fields[key].Type == "string" && trimPlatformSpace(a.String(key)) == "") {
			return nil, "", "", invalid
		}
	}
	if !normalizePlatformOptions(tool, action, a) {
		return nil, "", "", invalid
	}
	for _, defaults := range []PlatformArgs{spec.Defaults, actionSpec.Defaults} {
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
		return nil, "", "", invalid
	}
	return a, action, revision(encoded), nil
}

func trimPlatformSpace(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x09 && r <= 0x0d || r >= 0x2000 && r <= 0x200a
	})
}

func normalizePlatformOptions(tool, action string, a PlatformArgs) bool {
	switch tool {
	case "local_commands_list":
		a["query"] = strings.TrimLeft(trimPlatformSpace(a.String("query")), "/")
	case "local_command_run_status":
		if a.Has("encoding") {
			input := strings.ToLower(trimPlatformSpace(a.String("encoding")))
			if input == "auto" {
				a["encoding"] = "auto"
			} else {
				encoding, err := textcodec.NormalizeEncoding(input)
				if err != nil {
					return false
				}
				a["encoding"] = encoding
			}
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
				a["models_limit"] = float64(30)
			}
			if !a.Has("refresh_models") {
				a["refresh_models"] = false
			}
		} else if a.Has("models_cursor") || a.Has("models_limit") || a.Has("refresh_models") {
			return false
		}
	case "coding_workers_list":
		if a.Has("worker_id") {
			return trimPlatformSpace(a.String("worker_id")) != "" && !a.Has("workspace_root") && !a.Has("include_closed") && !a.Has("limit") && !a.Has("cursor")
		}
		if !a.Has("limit") {
			a["limit"] = float64(20)
		}
		if !a.Has("include_closed") {
			a["include_closed"] = false
		}
	case "coding_worker_create":
		if !platformAbsoluteLocalPath(a.String("workspace_root")) {
			return false
		}
		if a.String("access_mode") != "workspace_write" {
			if a.String("approval_mode") == "ask_human" {
				return false
			}
			a["approval_mode"] = "deny_escalation"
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
			for _, k := range []string{"text", "answers", "defer_seconds", "escalate_to_human"} {
				if a.Has(k) {
					count++
				}
			}
			return count == 1 && (!a.Has("text") || trimPlatformSpace(a.String("text")) != "") && (!a.Has("escalate_to_human") || a.Bool("escalate_to_human"))
		}
	case "coding_worker_wait":
		return !(action == "wait" && a.Has("wait_seconds") && a.Int("wait_seconds") == 0 || a.Has("after_seq") && a.Has("before_seq"))
	case "node_task_status":
		return !(action == "get" && a.Has("cursor") && (a.String("part") == "" || a.String("part") == "summary"))
	case "node_task_submit":
		if a.Has("start_before") {
			value := a.String("start_before")
			_, err := time.Parse(time.RFC3339Nano, value)
			match := platformRFC3339.FindStringSubmatch(value)
			if err != nil || match == nil {
				return false
			}
			hour, _ := strconv.Atoi(match[1])
			minute, _ := strconv.Atoi(match[2])
			return hour < 24 && minute < 60
		}
	}
	return true
}

func platformAbsoluteLocalPath(path string) bool {
	posix := strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "/\\")
	return !strings.ContainsRune(path, 0) && (posix || platformDrivePath.MatchString(path))
}

// PlatformLocalPath checks syntax for the host OS without resolving the path.
func PlatformLocalPath(path string) bool {
	return platformAbsoluteLocalPath(path) && filepath.IsAbs(path)
}
