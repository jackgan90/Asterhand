package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

func ID() string             { return rand.Text() }
func Now() string            { return time.Now().UTC().Format(time.RFC3339Nano) }
func Digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func Hash(v any) string      { b, _ := json.Marshal(v); return Digest(b) }

// ConversationMediaRefKey computes the canonical hashed storage key for a
// conversation-scoped media reference, turn manifest, or remote cache entry.
func ConversationMediaRefKey(convID, id string) string {
	return Hash([2]string{convID, id})
}

type Peer struct {
	GroupID      string `json:"group_id"`
	PairID       string `json:"pair_id,omitempty"`
	Chat         bool   `json:"allow_chat"`
	Execute      bool   `json:"allow_execute"`
	Approve      bool   `json:"allow_approve,omitempty"`
	ExecuteGrant string `json:"execute_grant,omitempty"`
	Revision     string `json:"revision,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Endpoint     string `json:"endpoint"`
	Certificate  string `json:"certificate"`
	Revoked      bool   `json:"revoked"`
}

// ExecutionGrant survives a change to where the owner may approve. Older
// pairings used the entire policy revision as the execution grant.
func (p Peer) ExecutionGrant() string {
	if p.ExecuteGrant != "" {
		return p.ExecuteGrant
	}
	return p.Revision
}
