package app

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// A watch contains no command arguments, worker prompt, or executable request.
// Before admission the operation receipt is the only way to recover its run.
type chatWork struct {
	ResultAttempts         int    `json:",omitempty"`
	RetryAfter             int64  `json:",omitempty"`
	RoleID                 string `json:"role_id,omitempty"`
	ID, Conversation, Turn string
	Kind, Target, Label    string
	Operation, Execution   string
	Receipt                *operations.Receipt `json:",omitempty"`
	Text                   string              `json:",omitempty"`
}

func (w *chatWork) commandIdentity() *operations.Identity {
	if w == nil || w.Receipt == nil {
		return nil
	}
	return &w.Receipt.Identity
}

func (a *App) reserveChatWork(req workspace.PlatformRequest, kind, target, label string) (*chatWork, error) {
	// Calls outside the conversation transport have no conversation to notify.
	if req.Conversation == "" && req.Turn == "" {
		return nil, nil
	}
	if !conversation.ValidID(req.Conversation) || !conversation.ValidID(req.Turn) || req.OperationID == "" {
		return nil, platformError("invalid_request")
	}
	if _, err := a.Chat.Results(req.Conversation, 0, 1); err != nil {
		return nil, err
	}
	id := model.Hash([]string{req.Conversation, req.Turn, kind, req.OperationID})[:32]
	if _, loaded := a.chatLaunching.LoadOrStore(id, true); loaded {
		return nil, platformError("conflict")
	}
	roleID := req.RoleID
	if storedRole, ok := a.conversationRoleID(req.Conversation); ok {
		if roleID != "" && roleID != storedRole {
			a.chatLaunching.Delete(id)
			return nil, platformError("invalid_request")
		}
		roleID = storedRole
	}
	if roleID == "" {
		roleID = conversation.DefaultRole
	}
	w := &chatWork{RoleID: roleID, ID: id, Conversation: req.Conversation, Turn: req.Turn, Kind: kind, Target: target, Label: platformPreview(label, 96), Operation: req.OperationID}
	if kind == "command" {
		w.Operation = operations.NewID(time.Now())
	}
	if err := a.Store.AddChatWatch(req.Conversation, id, w); err != nil {
		a.chatLaunching.Delete(id)
		if errors.Is(err, store.ErrConflict) {
			return nil, platformError("conflict")
		}
		return nil, err
	}
	if kind == "command" {
		identity := operations.Identity{Node: a.Chat.Target().Node, Actor: chatPlatformActor, Name: "commands_run", Target: target, ID: w.Operation, Digest: model.Hash([]string{target, id})}
		receipt, fresh, err := a.Store.Begin(identity, time.Now())
		if err != nil || !fresh {
			a.rejectChatWork(w)
			if err != nil {
				return nil, err
			}
			return nil, platformError("conflict")
		}
		w.Receipt = &receipt
	}
	return w, nil
}

// If linking fails after admission, recovery will inspect the original
// command receipt or worker operation. Never report the launch as rejected.
func (a *App) linkChatWork(w *chatWork, execution string) {
	if w == nil {
		return
	}
	defer a.chatLaunching.Delete(w.ID)
	w.Execution, w.Receipt = execution, nil
	_, _ = a.Store.UpdateIfPresent(store.BucketChatWatch, w.ID, w)
}

func (a *App) rejectChatWork(w *chatWork) {
	if w == nil {
		return
	}
	defer a.chatLaunching.Delete(w.ID)
	if w.Receipt != nil {
		w.Receipt.State = "rejected"
		_ = a.Store.Finish(*w.Receipt, time.Now())
	}
	_ = a.Store.RemoveChatWatch(w.ID)
}

// A failed Send may already own a persisted worker turn.
func (a *App) finishWorkerAdmission(w *chatWork) {
	ok, err := a.recoverChatExecution(w)
	if err != nil {
		a.chatLaunching.Delete(w.ID)
		return
	}
	if ok {
		a.linkChatWork(w, w.Execution)
	} else {
		a.rejectChatWork(w)
	}
}

func (a *App) recoverChatExecution(w *chatWork) (bool, error) {
	if w.Kind == "worker" {
		value, found, err := a.Workers.OperationLookup("workers_send", w.Operation)
		if err != nil || !found {
			return false, err
		}
		fields, ok := value.(map[string]any)
		if !ok || fields["worker_id"] != w.Target {
			return false, nil
		}
		w.Execution, _ = fields["turn_id"].(string)
		return w.Execution != "", nil
	}
	rec, err := a.Store.Lookup(chatPlatformActor, a.Chat.Target().Node, w.Operation)
	if errors.Is(err, operations.ErrMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ref localcommands.RunReference
	if rec.State != "completed" || !rec.Accepted || json.Unmarshal(rec.Result, &ref) != nil || ref.CommandID != w.Target {
		return false, nil
	}
	w.Execution = ref.RunID
	return w.Execution != "", nil
}
