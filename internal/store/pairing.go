package store

import "github.com/jackgan90/Asterhand/internal/model"

// FinishPair atomically retires the encrypted recovery record. A nil target
// abandons an expired request without changing an existing pairing.
func (s *Store) FinishPair(target *model.Peer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if target != nil {
		if err = put(tx, "peer", target.ID, target); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM records WHERE kind='pair-finalizing' AND id='outgoing'"); err != nil {
		return err
	}
	return tx.Commit()
}
