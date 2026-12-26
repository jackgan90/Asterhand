package store

import (
	"database/sql"
	"errors"

	"github.com/jackgan90/Asterhand/internal/model"
)

func deleteRecord(tx *sql.Tx, kind, id string) error {
	_, err := tx.Exec("DELETE FROM records WHERE kind=? AND id=?", kind, id)
	return err
}

// SaveGroupAndPeers publishes the new group and its local authorization view
// together. Even on leave, final contains the original members for revocation.
// project is pure. Calling Store methods here would wait on our own connection.
func (s *Store) SaveGroupAndPeers(final model.GroupState, self string, project func(model.Peer, model.GroupMember) model.Peer) ([]model.Peer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	me := final.Members[self]
	if me.Status == model.Active {
		if err = put(tx, BucketGroup, "current", final); err != nil {
			return nil, err
		}
		var seq model.GroupSequence
		if err = get(tx, BucketGroupSeq, "self", &seq); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if me.Generation > seq.LastGeneration {
			seq.LastGeneration = me.Generation
			if err = put(tx, BucketGroupSeq, "self", seq); err != nil {
				return nil, err
			}
		}
	} else if err = deleteRecord(tx, BucketGroup, "current"); err != nil {
		return nil, err
	}
	var invalid []model.Peer
	for id, member := range final.Members {
		if id == self {
			continue
		}
		var old model.Peer
		if err = get(tx, BucketPeer, id, &old); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		next := project(old, member)
		if next == old {
			continue
		}
		if old.ID != "" && !old.Revoked && (next.Revoked || old.PairID != next.PairID) {
			invalid = append(invalid, old)
			if err = deleteRecord(tx, BucketPeerInfo, id); err != nil {
				return nil, err
			}
		}
		if err = put(tx, BucketPeer, id, next); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return invalid, nil
}
