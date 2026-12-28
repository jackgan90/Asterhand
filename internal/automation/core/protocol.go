package core

import "time"

const (
	APIVersion  = "1"
	MaxRequest  = 1 << 20
	MaxResponse = 64 << 10
	MaxWait     = 30 * time.Second
)

const (
	ToolsetCore    = "core"
	ToolsetGeneral = "general"
	ToolsetCollab  = "collab"
)

// SchemaProvider allows custom value types (such as Optional[T] or domain
// wrappers with custom JSON encodings) to declare their JSON Schema without
// requiring schema reflection to import domain packages.
type SchemaProvider interface {
	AutomationSchema() map[string]any
}

type Principal struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	CallerID       string   `json:"caller_id,omitempty"`
	PolicyRevision string   `json:"policy_revision,omitempty"`
	Roles          []string `json:"roles"`
	// Missing scopes mean no access; ["*"] explicitly grants all objects of a
	// family, including creation. IDs do not grant access to another family.
	Scopes map[string][]string `json:"scopes"`
	// Nil Toolsets preserves legacy unrestricted local/human access. A non-nil
	// map explicitly constrains allowed toolsets (core, general, collab).
	Toolsets map[string]bool `json:"toolsets,omitempty"`
	// CollabCallerEpoch is stamped exclusively on the server under the harnesses
	// policy read lock during AuthenticateCaller and is never deserialized from
	// client wire payloads.
	CollabCallerEpoch uint64 `json:"-"`
	// DesktopPanelEnabled is the effective panel permission at authentication,
	// never a claim supplied by an automation client.
	DesktopPanelEnabled bool `json:"-"`
}

func (p Principal) AllowsToolset(toolset string) bool {
	if p.Toolsets == nil {
		return true
	}
	if toolset == "" {
		toolset = ToolsetGeneral
	}
	if toolset == ToolsetCore {
		return p.Toolsets[ToolsetCore] || p.Toolsets[ToolsetGeneral] || p.Toolsets[ToolsetCollab]
	}
	return p.Toolsets[toolset]
}

func (p Principal) Role(role string) bool {
	if role == "" {
		return len(p.Roles) > 0
	}
	for _, have := range p.Roles {
		if have == role {
			return true
		}
	}
	return false
}

func (p Principal) Allows(family, id string) bool {
	for _, scope := range p.Scopes[family] {
		if scope == "*" || id != "" && scope == id {
			return true
		}
	}
	return false
}

func (p Principal) Require(family, id string) error {
	if !p.Allows(family, id) {
		return Fail(CodeForbidden, "Object is outside the granted scope")
	}
	return nil
}
