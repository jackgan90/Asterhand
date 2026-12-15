package drafts

type Target struct {
	Kind         string `json:"kind"`
	Node         string `json:"node_id"`
	Command      string `json:"command_id,omitempty"`
	Conversation string `json:"conversation_id,omitempty"`
	Role         string `json:"role_id,omitempty"`
	Settings     string `json:"settings,omitempty"`
	Baseline     string `json:"baseline_revision,omitempty"`
}
