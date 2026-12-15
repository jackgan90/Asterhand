package wire

import "time"

// A completed action is a message, never another user submission.
type ResultMessage struct {
	ID           string    `json:"id"`
	Conversation string    `json:"conversation_id"`
	Turn         string    `json:"turn_id,omitempty"`
	Kind         string    `json:"kind"`
	Text         string    `json:"text"`
	Sequence     int64     `json:"sequence"`
	CreatedAt    time.Time `json:"created_at"`
}

type ResultPage struct {
	ConversationVersion string          `json:"conversation_version,omitempty"`
	Items               []ResultMessage `json:"items"`
	Next                int64           `json:"next"`
	HasMore             bool            `json:"has_more"`
}
