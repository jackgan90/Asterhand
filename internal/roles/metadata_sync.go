package roles

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/store"
)

// LastLocalRoleID returns the persisted quick-input last selected local active
// role ID, falling back to "default" if unset, archived, or deleted.
func (s *Service) LastLocalRoleID() string {
	var pref struct {
		RoleID string `json:"role_id"`
	}
	if err := s.store.Get(store.BucketUIPref, "last_local_role_id", &pref); err == nil && pref.RoleID != "" {
		if role, ok := s.cfg.Get().Role(pref.RoleID); ok && !role.Archived {
			if _, del := s.GetDeleteRecord(pref.RoleID); !del {
				return pref.RoleID
			}
		}
	}
	return config.DefaultRoleID
}

// SetLastLocalRoleID persists the user's last selected local active role.
func (s *Service) SetLastLocalRoleID(roleID string) error {
	roleID = strings.TrimSpace(roleID)
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	role, ok := s.cfg.Get().Role(roleID)
	if !ok || role.Archived {
		return conversation.FailKey("invalid_target", "err.conv.wire.invalid_target")
	}
	return s.store.Put(store.BucketUIPref, "last_local_role_id", map[string]string{"role_id": roleID})
}

func (s *Service) ClearLastLocalRoleIf(roleID string) {
	var pref struct {
		RoleID string `json:"role_id"`
	}
	if err := s.store.Get(store.BucketUIPref, "last_local_role_id", &pref); err == nil && pref.RoleID == roleID {
		_ = s.store.Put(store.BucketUIPref, "last_local_role_id", map[string]string{"role_id": config.DefaultRoleID})
	}
}

func (s *Service) collectAllUsedRoleIDs() map[string]bool {
	used := map[string]bool{config.DefaultRoleID: true}
	for _, r := range s.cfg.Get().Roles {
		used[r.ID] = true
	}
	var dels []DeleteRecord
	if err := s.store.List(store.BucketRoleDelete, &dels); err == nil {
		for _, d := range dels {
			if d.RoleID != "" {
				used[d.RoleID] = true
			}
		}
	}
	return used
}

func (s *Service) GetDeleteRecord(roleID string) (DeleteRecord, bool) {
	if s == nil || s.store == nil || roleID == "" {
		return DeleteRecord{}, false
	}
	var rec DeleteRecord
	if err := s.store.Get(store.BucketRoleDelete, roleID, &rec); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return DeleteRecord{}, false
		}
		return DeleteRecord{}, false
	}
	return rec, rec.State != ""
}

func (s *Service) GetSyncRecord(roleID string) (executor.RoleSyncRecord, bool) {
	if s == nil || s.sync == nil {
		return executor.RoleSyncRecord{}, false
	}
	return s.sync.GetSyncRecord(roleID)
}

func (s *Service) ResolveMetadataDrift(ctx context.Context, req executor.ReconcileRequest) (executor.RoleSyncRecord, View, error) {
	if s == nil || s.sync == nil {
		return executor.RoleSyncRecord{}, View{}, conversation.FailKey("unsupported", "err.conv.capability_unsupported")
	}
	rec, err := s.sync.ReconcileRoleMetadata(ctx, req)
	if err != nil {
		return rec, View{}, err
	}
	if s.runtime != nil {
		_ = s.runtime.SyncRolePrompts()
	}
	if req.Op == executor.ReconcileAdoptBackend {
		s.notifyPeerSync()
	}
	s.notifyChatChanged()
	view, vErr := s.Get(ctx, req.RoleID, false)
	if vErr != nil {
		return rec, View{}, vErr
	}
	return rec, view, nil
}

// ScheduleMetadataSync runs asynchronous ADR-AST-023 reconciliation for one
// role (used after turn settlement, workspace mutation/restore, and idle flush).
func (s *Service) ScheduleMetadataSync(roleID string, readOnly bool) {
	if s == nil || s.sync == nil || s.hooks.StartBackground == nil {
		return
	}
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	s.hooks.StartBackground(func(baseCtx context.Context) {
		ctx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		defer cancel()
		role, ok := s.cfg.Get().Role(roleID)
		if !ok {
			return
		}
		prevRec, hadPrev := s.sync.GetSyncRecord(roleID)
		rec, err := s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   roleID,
			Op:       executor.ReconcileAuto,
			ReadOnly: readOnly || role.Archived,
		})
		if err == nil && (!hadPrev || prevRec.Status != rec.Status || prevRec.SyncRevision != rec.SyncRevision) {
			s.notifyChatChanged()
		}
	})
}

// ReconcileAllOnStartup recovers deferred PendingWrite updates and detects
// offline IDENTITY.md edits across all roles before the node starts serving.
func (s *Service) ReconcileAllOnStartup(ctx context.Context) {
	if s == nil || s.sync == nil {
		return
	}
	for _, role := range s.cfg.Get().Roles {
		if ctx.Err() != nil {
			return
		}
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = s.sync.ReconcileRoleMetadata(rCtx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: role.Archived,
		})
		cancel()
	}
}

// RefreshSingleLocalSyncReadOnly performs a lightweight read-only check on one
// active local role (used by local peer_hello when switching roles without
// scanning every role workspace on disk).
func (s *Service) RefreshSingleLocalSyncReadOnly(ctx context.Context, roleID string) {
	if s == nil || s.sync == nil {
		return
	}
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	role, ok := s.cfg.Get().Role(roleID)
	if !ok || role.Archived {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, _ = s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
		RoleID:   role.ID,
		Op:       executor.ReconcileAuto,
		ReadOnly: true,
	})
}

// RefreshLocalSyncReadOnly performs a lightweight read-only check on active
// local roles when Quick-Input opens or refreshes local chat so external or
// runtime IDENTITY.md edits surface immediately.
func (s *Service) RefreshLocalSyncReadOnly(ctx context.Context) {
	if s == nil || s.sync == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, role := range s.cfg.Get().Roles {
		if role.Archived || ctx.Err() != nil {
			continue
		}
		_, _ = s.sync.ReconcileRoleMetadata(ctx, executor.ReconcileRequest{
			RoleID:   role.ID,
			Op:       executor.ReconcileAuto,
			ReadOnly: true,
		})
	}
}
