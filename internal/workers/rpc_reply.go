package workers

import "encoding/json"

// Codex and ACP readers route replies to their own pending requests.
// A local close is distinct from an error returned by the remote endpoint.
type rpcReply struct {
	id         int64
	result     json.RawMessage
	err        error
	localClose bool
}
