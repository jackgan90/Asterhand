package wire

// Role IDs belong to a node. A display name is never a routing key.
type RoleChoice struct {
	Role    string `json:"role_id"`
	Name    string `json:"name"`
	Default bool   `json:"default,omitempty"`
}

type Roles []RoleChoice

func PublishedRoles() Roles { return Roles{{Role: DefaultRole, Default: true}} }

func (roles Roles) Contains(id string) bool {
	for _, role := range roles {
		if role.Role == id && id != "" {
			return true
		}
	}
	return false
}

// Resolve binds an omitted role only when creating a new target. Existing
// conversations use their stored Target, including when the default changes.
func (roles Roles) Resolve(node, id string) Target {
	if id == "" {
		for _, role := range roles {
			if role.Default {
				id = role.Role
				break
			}
		}
	}
	return Target{Node: node, Role: id}
}

// Author is display metadata, separate from the model's user/assistant role.
// It contains no pairing identifier and cannot grant permissions.
type Author struct {
	AuthorKind string `json:"author_kind,omitempty"`
	AuthorNode string `json:"author_node_id,omitempty"`
	AuthorRole string `json:"author_role_id,omitempty"`
}
