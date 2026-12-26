package roles

import (
	"context"
	"log"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

const (
	DeleteStateDeleting          = "deleting"
	DeleteStateNativeDataRemoved = "native_data_removed"
	DeleteStateHostDataRemoved   = "host_data_removed"
	DeleteStateDeleted           = "deleted"
)

// DeleteRecord persists the recoverable hard-delete state machine in SQLite
// records(kind="role-delete", id=role_id). The final "deleted" state stays
// permanently as a lightweight tombstone so IDs are never reused and old
// operation lookups surface role_deleted cleanly.
type DeleteRecord struct {
	RoleID    string `json:"role_id"`
	State     string `json:"state"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
	DeletedAt string `json:"deleted_at,omitempty"`
}

// Delete executes the human-only persistent recoverable hard-delete state
// machine for an already-archived non-default role:
//
//	archived -> deleting -> native_data_removed -> host_data_removed -> deleted
func (s *Service) Delete(ctx context.Context, roleID, expectedRevision string) error {
	if roleID == "" || roleID == config.DefaultRoleID {
		return conversation.FailKey("invalid_request", "err.role.default_protected")
	}
	if !config.ValidRoleID(roleID) {
		return conversation.FailKey("invalid_target", "err.conv.wire.invalid_target")
	}

	if existing, ok := s.GetDeleteRecord(roleID); ok {
		if existing.State == DeleteStateDeleted {
			return nil
		}
		return s.advanceDelete(ctx, existing)
	}

	// Acquire the full L1 barrier BEFORE persisting the irreversible "deleting"
	// state or draining internal references so a busy sibling role rejects
	// cleanly without stranding the archived role in an irreversible deletion.
	release, _, err := s.AcquireFullL1Barrier(ctx)
	if err != nil {
		return err
	}

	role, ok := s.cfg.Get().Role(roleID)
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
	rec := DeleteRecord{
		RoleID:    roleID,
		State:     DeleteStateDeleting,
		StartedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.Put(store.BucketRoleDelete, roleID, rec); err != nil {
		release()
		return err
	}
	return s.advanceDeleteWithBarrier(ctx, rec, release)
}

func (s *Service) advanceDelete(ctx context.Context, rec DeleteRecord) error {
	return s.advanceDeleteWithBarrier(ctx, rec, nil)
}

func (s *Service) advanceDeleteWithBarrier(ctx context.Context, rec DeleteRecord, heldRelease func()) error {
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
	if rec.State != DeleteStateDeleted && heldRelease == nil {
		release, _, err := s.AcquireFullL1Barrier(ctx)
		if err != nil {
			return err
		}
		heldRelease = release
	}

	// Step 1 + 2 + 3: Drain internal refs -> L1 stop Gateway -> purge drafts & native/workspace files.
	if rec.State == DeleteStateDeleting {
		s.chat.RevokeRole(roleID)
		s.chat.PurgeRoleDrafts(roleID)
		if s.hooks.DrainInternalRefs != nil {
			s.hooks.DrainInternalRefs(roleID)
		}
		if s.runtime != nil {
			s.runtime.ForgetRoleWorkspace(roleID)
			if err := s.runtime.PurgeNativeData(roleID); err != nil {
				return err
			}
		}

		rec.State = DeleteStateNativeDataRemoved
		rec.UpdatedAt = model.Now()
		if err := s.store.Put(store.BucketRoleDelete, roleID, rec); err != nil {
			return err
		}
	}

	// Step 4: Single SQLite transaction removing all host records + media refs + enqueuing chat_media_gc.
	if rec.State == DeleteStateNativeDataRemoved {
		rec.State = DeleteStateHostDataRemoved
		rec.UpdatedAt = model.Now()
		if err := s.store.PurgeRoleDataTx(roleID, rec); err != nil {
			return err
		}
	}

	// Step 5: Remove from config.json + persist permanent tombstone while L1 barrier
	// is still held, then release the barrier before running physical media GC.
	if rec.State == DeleteStateHostDataRemoved {
		if _, err := s.cfg.Update(func(c config.Config) (config.Config, error) {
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
		s.ClearLastLocalRoleIf(roleID)
		if s.runtime != nil {
			_ = s.runtime.SyncRolePrompts()
		}

		now := model.Now()
		rec.State = DeleteStateDeleted
		rec.UpdatedAt = now
		rec.DeletedAt = now
		if err := s.store.Put(store.BucketRoleDelete, roleID, rec); err != nil {
			return err
		}
		releaseBarrier()

		if err := s.DrainMediaGC(); err != nil {
			return err
		}
		s.notifyPeerSync()
		s.notifyChatChanged()
	}

	return nil
}

// DrainMediaGC idempotently executes all pending durable physical media
// cleanup tasks from SQLite chat_media_gc. For underlying objects/<hash> files,
// DeleteMediaGCItem acquires chatmedia's objectMu and re-verifies refcount == 0
// and not retained before unlinking.
func (s *Service) DrainMediaGC() error {
	for {
		items, err := s.store.ListMediaGC(128)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			err := s.chat.DeleteMediaGCItem(item.Kind, item.PathKey, item.ObjectHash, func(hash string) (bool, error) {
				count, retained, err := s.store.MediaRefCount(hash)
				if err != nil {
					return false, err
				}
				return count == 0 && !retained, nil
			})
			if err != nil {
				return err
			}
			if err := s.store.CompleteMediaGC(item.ID); err != nil {
				return err
			}
		}
	}
}

// ResumePendingDeletes finishes any interrupted role deletion state machine
// and drains pending chat_media_gc items on node startup.
func (s *Service) ResumePendingDeletes(ctx context.Context) {
	var dels []DeleteRecord
	if err := s.store.List(store.BucketRoleDelete, &dels); err == nil {
		for _, rec := range dels {
			if rec.RoleID == "" || rec.State == DeleteStateDeleted {
				continue
			}
			if err := s.advanceDelete(ctx, rec); err != nil {
				log.Printf("resume role delete %s (%s): %v", rec.RoleID, rec.State, err)
			}
		}
	}
	if err := s.DrainMediaGC(); err != nil {
		log.Printf("drain pending chat media gc: %v", err)
	}
}
