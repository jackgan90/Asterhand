package app

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/store"
)

func sanitizeDisplaySegment(s string, maxBytes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C {
			continue
		}
		if maxBytes > 0 && b.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// formatRoleNodeHeader formats a reply attribution header in the unified
// "@角色名(节点名)" style shared across local and remote delegation mirrors.
func formatRoleNodeHeader(roleName, roleID, nodeName string) string {
	rn := sanitizeDisplaySegment(roleName, 120)
	if rn == "" {
		if roleID == "" || roleID == config.DefaultRoleID {
			rn = i18n.T(i18n.Effective(), "chat.role.default_name")
		} else {
			rn = roleID
		}
	}
	nn := sanitizeDisplaySegment(nodeName, 80)
	if nn == "" {
		return "@" + rn
	}
	return "@" + rn + "(" + nn + ")"
}

// activeWireRoles projects all local active roles into the closed wire catalog
// bounded by peer.MaxInfoRolesBytes (16 KiB).
func (a *App) activeWireRoles() (wire.Roles, string) {
	c := a.Config.Get()
	active := c.ActiveRoles()
	roles := make(wire.Roles, 0, len(active))
	for _, r := range active {
		if len(roles) >= peer.MaxInfoRoles {
			break
		}
		name := sanitizeDisplaySegment(r.Name, 120)
		if r.ID == config.DefaultRoleID && r.NameDefault {
			name = ""
		}
		roles = append(roles, wire.RoleChoice{
			Role:        r.ID,
			Name:        name,
			Description: sanitizeDisplaySegment(r.Description, 240),
			Default:     r.ID == config.DefaultRoleID,
		})
	}
	if len(roles) == 0 {
		roles = wire.PublishedRoles()
	}
	if raw, err := json.Marshal(roles); err != nil || len(raw) > peer.MaxInfoRolesBytes {
		for i := range roles {
			roles[i].Description = ""
		}
	}
	return roles, model.Hash(roles)[:16]
}

// archivedLocalWireRoles returns archived local roles for read-only history
// discovery (never entering active @ / new-chat pickers).
func (a *App) archivedLocalWireRoles() wire.Roles {
	c := a.Config.Get()
	var archived wire.Roles
	for _, r := range c.Roles {
		if !r.Archived || r.ID == config.DefaultRoleID {
			continue
		}
		archived = append(archived, wire.RoleChoice{
			Role: r.ID,
			Name: sanitizeDisplaySegment(r.Name, 120),
		})
	}
	return archived
}

// localRoleSyncAlerts returns lightweight plain-text metadata drift alerts for
// local roles so Quick-Input can display a non-intrusive drift banner.
func (a *App) localRoleSyncAlerts() []wire.RoleSyncAlert {
	if a.Roles == nil {
		return nil
	}
	c := a.Config.Get()
	locale := i18n.Effective()
	var alerts []wire.RoleSyncAlert
	for _, r := range c.Roles {
		if r.Archived {
			continue
		}
		rec, ok := a.Roles.GetSyncRecord(r.ID)
		if !ok {
			continue
		}
		switch string(rec.Status) {
		case "backend_changed", "conflict", "unparseable":
			backendName := ""
			if rec.ObservedBackend.Kind == "literal" {
				backendName = sanitizeDisplaySegment(rec.ObservedBackend.Value, 120)
			}
			alerts = append(alerts, wire.RoleSyncAlert{
				RoleID:      r.ID,
				RoleName:    sanitizeDisplaySegment(config.EffectiveRoleDisplayName(r, locale), 120),
				Status:      string(rec.Status),
				BackendName: backendName,
			})
		}
	}
	return alerts
}

func (a *App) cachedPeerRoles(p model.Peer) wire.Roles {
	if observed, ok := a.Peers.CachedInfo(p); ok && len(observed.Info.Roles) > 0 {
		return append(wire.Roles(nil), observed.Info.Roles...)
	}
	return wire.PublishedRoles()
}

func (a *App) cachedPeerHistoryRoles(p model.Peer) wire.Roles {
	if observed, ok := a.Peers.CachedInfo(p); ok && len(observed.Info.HistoryRoles) > 0 {
		return append(wire.Roles(nil), observed.Info.HistoryRoles...)
	}
	return nil
}

// peerArchivedHistoryRoles returns archived non-default roles on this node for
// which the authenticated peer p actually owns at least one historical
// conversation, allowing p to rediscover read-only history after archiving
// without disclosing unrelated archived roles.
func (a *App) peerArchivedHistoryRoles(p model.Peer) wire.Roles {
	if a.Store == nil || p.Revoked || p.PairID == "" || !p.Chat {
		return nil
	}
	source := p.ID + "." + p.PairID
	owners, err := a.Store.ChatOwners(nil)
	if err != nil || len(owners) == 0 {
		return nil
	}
	c := a.Config.Get()
	archivedByID := make(map[string]config.RoleConfig)
	for _, r := range c.Roles {
		if r.Archived && r.ID != config.DefaultRoleID {
			archivedByID[r.ID] = r
		}
	}
	if len(archivedByID) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	for convID, owner := range owners {
		if owner != source || convID == "" {
			continue
		}
		if roleID, ok := a.conversationRoleID(convID); ok {
			if _, archived := archivedByID[roleID]; archived {
				seen[roleID] = true
			}
		}
	}
	var out wire.Roles
	for _, r := range c.Roles {
		if !seen[r.ID] {
			continue
		}
		name := sanitizeDisplaySegment(r.Name, 120)
		if name == "" {
			name = r.ID
		}
		candidate := append(out, wire.RoleChoice{Role: r.ID, Name: name})
		if raw, err := json.Marshal(candidate); err != nil || len(raw) > peer.MaxInfoHistoryRolesBytes {
			break
		}
		out = candidate
		if len(out) >= peer.MaxInfoHistoryRoles {
			break
		}
	}
	return out
}

func (a *App) conversationRoleID(conversationID string) (string, bool) {
	if conversationID == "" || a.Store == nil {
		return "", false
	}
	var meta struct {
		Conversation struct {
			Target struct {
				Role string `json:"role_id"`
			} `json:"target"`
		} `json:"conversation"`
		Target struct {
			Role string `json:"role_id"`
		} `json:"target"`
	}
	if err := a.Store.Get(store.BucketChatConversation, conversationID, &meta); err != nil {
		return "", false
	}
	roleID := meta.Conversation.Target.Role
	if roleID == "" {
		roleID = meta.Target.Role
	}
	if roleID == "" {
		roleID = conversation.DefaultRole
	}
	return roleID, true
}

func (a *App) localRoleDisplayName(roleID string) string {
	c := a.Config.Get()
	if role, ok := c.Role(roleID); ok {
		if role.ID == config.DefaultRoleID && role.NameDefault {
			return ""
		}
		return role.Name
	}
	return ""
}

func (a *App) peerRoleDisplayName(p model.Peer, roleID string) string {
	for _, r := range a.cachedPeerRoles(p) {
		if r.Role == roleID {
			return r.Name
		}
	}
	return ""
}
