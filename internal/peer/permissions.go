package peer

import (
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type Access struct{ Chat, Execute, Approve bool }

func (m *Manager) SetPermissions(id, revision string, access Access) error {
	m.groupMu.Lock()
	var previous model.Peer
	err := m.Store.Modify(store.BucketPeer, id, func(raw []byte) (any, error) {
		if err := json.Unmarshal(raw, &previous); err != nil {
			return nil, err
		}
		if previous.Revoked || previous.Revision != revision {
			return nil, i18n.Err("err.peer.identity_changed")
		}
		p := previous
		p.Chat = access.Chat
		p.Execute = p.Chat && access.Execute
		p.Approve = p.Execute && access.Approve
		p.Revision = model.ID()
		if previous.Execute && p.Execute {
			p.ExecuteGrant = previous.ExecutionGrant()
		} else {
			p.ExecuteGrant = model.ID()
		}
		return p, nil
	})
	m.groupMu.Unlock()
	if err == nil {
		if m.OnAccess != nil {
			m.OnAccess(previous, access)
		}
		m.changed()
	}
	return err
}
