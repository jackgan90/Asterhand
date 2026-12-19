package model

import "time"

const (
	Active  = "active"
	Removed = "removed"
)

type GroupState struct {
	ID            string                 `json:"group_id"`
	Name          string                 `json:"name"`
	NameSeq       uint64                 `json:"name_seq"`
	NameUpdatedBy string                 `json:"name_updated_by"`
	Members       map[string]GroupMember `json:"members"`
}

type GroupMember struct {
	NodeID      string `json:"node_id"`
	Name        string `json:"name"`
	Endpoint    string `json:"endpoint"`
	Certificate string `json:"cert_pem"`
	Generation  uint64 `json:"generation"`
	JoinID      string `json:"join_id"`
	Status      string `json:"status"`
	MetaSeq     uint64 `json:"meta_seq"`
}

type GroupSequence struct {
	LastGeneration uint64 `json:"last_generation"`
}

type JoinRequestView struct {
	RequestID string    `json:"request_id"`
	NodeID    string    `json:"node_id"`
	Name      string    `json:"name"`
	Endpoint  string    `json:"endpoint"`
	ExpiresAt time.Time `json:"expires_at"`
}
