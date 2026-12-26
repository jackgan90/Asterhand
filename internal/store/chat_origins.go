package store

import (
	"encoding/json"
	"strings"
)

// ChatOwners returns private pairing bindings for the service's current page.
// A nil slice is the desktop catalog, which already loads the whole list.
func (s *Store) ChatOwners(ids []string) (map[string]string, error) {
	owners := make(map[string]string)
	query := "SELECT id,body FROM records WHERE kind=?"
	args := []any{BucketChatPeerOwner}
	if ids != nil {
		if len(ids) == 0 {
			return owners, nil
		}
		query += " AND id IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, source string
		var body []byte
		if err = rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &source); err != nil {
			return nil, err
		}
		owners[id] = source
	}
	return owners, rows.Err()
}
