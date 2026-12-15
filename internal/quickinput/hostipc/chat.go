package hostipc

import "github.com/jackgan90/Asterhand/internal/conversation/wire"

type PendingSubmission struct {
	Role         string `json:"role_id,omitempty"`
	Operation    string `json:"operation_id"`
	Conversation string `json:"conversation_id"`
}

type PendingImageSubmission struct {
	PendingSubmission
	ImageIDs []string `json:"image_ids"`
}

type ChatReply struct {
	Response         wire.Response      `json:"response"`
	Pending          *PendingSubmission `json:"pending,omitempty"`
	SelectedNode     string             `json:"selected_node_id,omitempty"`
	SelectedRole     string             `json:"selected_role_id,omitempty"`
	Selected         string             `json:"selected,omitempty"`
	SelectionCleared bool               `json:"selection_cleared,omitempty"`
	// The editor clears only this exact local sequence; subsequent input wins.
	ClearSequence *uint64 `json:"clear_sequence,omitempty"`
	// Receiver IDs can differ. Match confirmed attachments by sender draft ID.
	ClearImageIDs []string `json:"clear_image_ids,omitempty"`
	// Held images cannot be appended to an unrelated subsequent submission
	// until the original operation obtains a receipt.
	PendingImages []PendingImageSubmission `json:"pending_images,omitempty"`
}
