package store

// Authoritative KV bucket names stored in SQLite records.kind.
// Every production caller across internal/ should reference these constants
// instead of raw string literals so schema ownership and migrations stay
// statically traceable.
const (
	// Automation and operation state.
	BucketAutomationState = "automation-state"

	// Conversation catalog, turns, intents, delegation, replies, and watches.
	BucketChatConversation = "chat-conversation"
	BucketChatDelegation   = "chat-delegation"
	BucketChatIntent       = "chat-intent"
	BucketChatOp           = "chat-op"
	BucketChatPeerDeleted  = "chat-peer-deleted"
	BucketChatPeerOwner    = "chat-peer-owner"
	BucketChatReply        = "chat-reply"
	BucketChatTurn         = "chat-turn"
	BucketChatWatch        = "chat-watch"

	// Node group membership, sequence floor, peers, and cached peer info.
	BucketGroup    = "group"
	BucketGroupSeq = "group-seq"
	BucketPeer     = "peer"
	BucketPeerInfo = "peer-info"

	// Role lifecycle deletion state machine, metadata sync, and UI preferences.
	BucketRoleDelete = "role-delete"
	BucketRoleSync   = "role-sync"
	BucketUIPref     = "ui-pref"
)
