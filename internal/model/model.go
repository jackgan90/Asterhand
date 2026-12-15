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

type Peer struct {
	PairID        string `json:"pair_id,omitempty"`
	Chat          bool   `json:"allow_chat"`
	Execute       bool   `json:"allow_execute"`
	Approve       bool   `json:"allow_approve,omitempty"`
	ExecuteGrant  string `json:"execute_grant,omitempty"`
	Revision      string `json:"revision,omitempty"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	Certificate   string `json:"certificate"`
	OutboundToken string `json:"outbound_token,omitempty"`
	InboundHash   string `json:"inbound_hash,omitempty"`
	Revoked       bool   `json:"revoked"`
}

// ExecutionGrant survives a change to where the owner may approve. Older
// pairings used the entire policy revision as the execution grant.
func (p Peer) ExecutionGrant() string {
	if p.ExecuteGrant != "" {
		return p.ExecuteGrant
	}
	return p.Revision
}
