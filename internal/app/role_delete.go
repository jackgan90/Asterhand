package app

import (
	"context"
	"encoding/json"
	"log"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

const (
	RoleDeleteDeleting          = "deleting"
	RoleDeleteNativeDataRemoved = "native_data_removed"
	RoleDeleteHostDataRemoved   = "host_data_removed"
	RoleDeleteDeleted           = "deleted"
)

// RoleDeleteRecord persists the recoverable hard-delete state machine in
// SQLite records(kind="role-delete", id=role_id). The final "deleted" state
// stays permanently as a lightweight tombstone so IDs are never reused and
// old operation lookups surface role_deleted cleanly.
type RoleDeleteRecord struct {
	RoleID    string `json:"role_id"`
	State     string `json:"state"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
	DeletedAt string `json:"deleted_at,omitempty"`
}

// DeleteRole executes the human-only persistent recoverable hard-delete state
// machine for an already-archived non-default role:
//
//	archived -> deleting -> native_data_removed -> host_data_removed -> deleted
func (a *App) DeleteRole(ctx context.Context, roleID, expectedRevision string) error {
	if roleID == "" || roleID == config.DefaultRoleID {
		return conversation.FailKey("invalid_request", "err.role.default_protected")
	}
	if !config.ValidRoleID(roleID) {
		return conversation.FailKey("invalid_target", "err.conv.wire.invalid_target")
	}

	if existing, ok := a.getRoleDeleteRecord(roleID); ok {
		if existing.State == RoleDeleteDeleted {
			return nil
		}
		return a.advanceRoleDelete(ctx, existing)
	}

	// Acquire the full L1 barrier BEFORE persisting the irreversible "deleting"
	// state or draining internal references so a busy sibling role rejects
	// cleanly without stranding the archived role in an irreversible deletion.
	release, _, err := a.acquireFullL1Barrier(ctx)
	if err != nil {
		return err
	}

	c := a.Config.Get()
	role, ok := c.Role(roleID)
	if !ok {
		release()
		return conversation.FailKey("not_found", "err.conv.wrong_node_target")
	}
	if !role.Archived {
		release()
		return conversation.FailKey("invalid_request", "err.role.delete_requires_archived")
	}
	if expectedRevision != "" && role.Revision != expectedRevision {
		release()
		return conversation.FailKey("revision_conflict", "err.role.revision_conflict")
	}

	now := model.Now()
	rec := RoleDeleteRecord{
		RoleID:    roleID,
		State:     RoleDeleteDeleting,
		StartedAt: now,
		UpdatedAt: now,
	}
	if err := a.Store.Put("role-delete", roleID, rec); err != nil {
		release()
		return err
	}
	return a.advanceRoleDeleteWithBarrier(ctx, rec, release)
}

func (a *App) advanceRoleDelete(ctx context.Context, rec RoleDeleteRecord) error {
	return a.advanceRoleDeleteWithBarrier(ctx, rec, nil)
}

func (a *App) advanceRoleDeleteWithBarrier(ctx context.Context, rec RoleDeleteRecord, heldRelease func()) error {
	roleID := rec.RoleID
	releaseBarrier := func() {
		if heldRelease != nil {
			heldRelease()
			heldRelease = nil
		}
	}
	defer releaseBarrier()

	// Acquire full L1 barrier up front for any non-terminal state and hold it
	// across native purge, host SQLite purge, config removal, and tombstone write
	// so sibling roles can never restart Gateway with a stale config containing
	// the deleted role. Slow physical media GC runs after releasing the barrier.
	if rec.State != RoleDeleteDeleted && heldRelease == nil {
		release, _, err := a.acquireFullL1Barrier(ctx)
		if err != nil {
			return err
		}
		heldRelease = release
	}

	// Step 1 + 2 + 3: Drain internal refs -> L1 stop Gateway -> purge drafts & OpenClaw native/workspace files.
	if rec.State == RoleDeleteDeleting {
		a.Chat.RevokeRole(roleID)
		a.Chat.PurgeRoleDrafts(roleID)
		a.drainRoleInternalRefs(roleID)
		if a.chatRuntime != nil {
			a.chatRuntime.ForgetRoleWorkspace(roleID)
		}
		if err := executor.PurgeRoleNativeData(executor.RuntimeRootDir(a.Config.Home), roleID); err != nil {
			return err
		}

		rec.State = RoleDeleteNativeDataRemoved
		rec.UpdatedAt = model.Now()
		if err := a.Store.Put("role-delete", roleID, rec); err != nil {
			return err
		}
	}

	// Step 4: Single SQLite transaction removing all host records + media refs + enqueuing chat_media_gc.
	if rec.State == RoleDeleteNativeDataRemoved {
		rec.State = RoleDeleteHostDataRemoved
		rec.UpdatedAt = model.Now()
		if err := a.Store.PurgeRoleDataTx(roleID, rec); err != nil {
			return err
		}
	}

	// Step 5: Remove from config.json + persist permanent tombstone while L1 barrier
	// is still held, then release the barrier before running physical media GC.
	if rec.State == RoleDeleteHostDataRemoved {
		if _, err := a.Config.Update(func(c config.Config) (config.Config, error) {
			filtered := make([]config.RoleConfig, 0, len(c.Roles))
			for _, r := range c.Roles {
				if r.ID != roleID {
					filtered = append(filtered, r)
				}
			}
			c.Roles = filtered
			return c, nil
		}); err != nil {
			return err
		}
		a.clearLastLocalRoleIf(roleID)
		if a.chatRuntime != nil {
			_ = a.chatRuntime.SyncRolePrompts()
		}

		now := model.Now()
		rec.State = RoleDeleteDeleted
		rec.UpdatedAt = now
		rec.DeletedAt = now
		if err := a.Store.Put("role-delete", roleID, rec); err != nil {
			return err
		}
		releaseBarrier()

		if err := a.DrainMediaGC(); err != nil {
			return err
		}
		a.requestPeerSync()
		if a.Input != nil {
			a.Input.ChatChanged("")
		}
	}

	return nil
}

// drainRoleInternalRefs cleans up background chat-watch and outbound/inbound
// chat-reply bookmarks referencing roleID before purging host rows so no
// background loop deadlocks or orphans pointers.
func (a *App) drainRoleInternalRefs(roleID string) {
	var watches []json.RawMessage
	if err := a.Store.List("chat-watch", &watches); err == nil {
		for _, raw := range watches {
			var w struct {
				ID     string `json:"ID"`
				RoleID string `json:"role_id"`
			}
			if json.Unmarshal(raw, &w) == nil && w.RoleID == roleID && w.ID != "" {
				_ = a.Store.Delete("chat-watch", w.ID)
			}
		}
	}
	var replies []replyBookmark
	if err := a.Store.List("chat-reply", &replies); err == nil {
		for _, rep := range replies {
			if rep.ID == "" {
				continue
			}
			if rep.SourceRoleID == roleID {
				_ = a.Store.Delete("chat-reply", rep.ID)
				continue
			}
			// If a same-node delegation targets the role being permanently deleted,
			// terminate the caller's reply bookmark with a clear notice so it never
			// stalls polling a deleted role.
			if rep.TransportKind == "local" && rep.destRole() == roleID {
				nodeName := a.Config.Get().Name
				if nodeName == "" {
					nodeName = rep.destNodeName()
				}
				roleName := a.localRoleDisplayName(roleID)
				if roleName == "" {
					roleName = rep.DestinationRoleName
				}
				header := formatRoleNodeHeader(roleName, roleID, nodeName)
				msg := header + "\n" + i18n.T(i18n.Effective(), "chat.peer.cancelled")
				item := conversation.ResultMessage{
					ID:           model.Hash([]string{rep.ID, "role-deleted"})[:32],
					Conversation: rep.Conversation,
					Turn:         rep.Turn,
					Kind:         "peer",
					Text:         msg,
				}
				if a.Chat.CommitPeerReply(rep.Conversation, rep.ID, nil, []conversation.ResultMessage{item}) != nil {
					_ = a.Store.Delete("chat-reply", rep.ID)
				}
			}
		}
	}
}

// DrainMediaGC idempotently executes all pending durable physical media
// cleanup tasks from SQLite chat_media_gc. For underlying objects/<hash> files,
// DeleteMediaGCItem acquires chatmedia's objectMu and re-verifies refcount == 0
// and not retained before unlinking.
func (a *App) DrainMediaGC() error {
	for {
		items, err := a.Store.ListMediaGC(128)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			err := a.Chat.DeleteMediaGCItem(item.Kind, item.PathKey, item.ObjectHash, func(hash string) (bool, error) {
				count, retained, err := a.Store.MediaRefCount(hash)
				if err != nil {
					return false, err
				}
				return count == 0 && !retained, nil
			})
			if err != nil {
				return err
			}
			if err := a.Store.CompleteMediaGC(item.ID); err != nil {
				return err
			}
		}
	}
}

// ResumePendingRoleDeletes finishes any interrupted role deletion state
// machine and drains pending chat_media_gc items on node startup.
func (a *App) ResumePendingRoleDeletes(ctx context.Context) {
	var dels []RoleDeleteRecord
	if err := a.Store.List("role-delete", &dels); err == nil {
		for _, rec := range dels {
			if rec.RoleID == "" || rec.State == RoleDeleteDeleted {
				continue
			}
			if err := a.advanceRoleDelete(ctx, rec); err != nil {
				log.Printf("resume role delete %s (%s): %v", rec.RoleID, rec.State, err)
			}
		}
	}
	if err := a.DrainMediaGC(); err != nil {
		log.Printf("drain pending chat media gc: %v", err)
	}
}
