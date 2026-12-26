package executor

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

const openClawMetadataAdapterVersion = "openclaw-identity-v1"

// SyncStatus enumerates the host <-> runtime metadata reconciliation states (ADR-AST-023).
type SyncStatus string

const (
	SyncInSync         SyncStatus = "in_sync"
	SyncHostAhead      SyncStatus = "host_ahead"
	SyncBackendChanged SyncStatus = "backend_changed"
	SyncConflict       SyncStatus = "conflict"
	SyncUnparseable    SyncStatus = "unparseable"
	SyncUnavailable    SyncStatus = "unavailable"
	SyncUnsupported    SyncStatus = "unsupported"
)

// ReconcileOp identifies the three unified reconciliation modes in ADR-AST-023.
type ReconcileOp string

const (
	ReconcileAuto         ReconcileOp = "auto_reconcile"
	ReconcileAdoptBackend ReconcileOp = "adopt_backend"
	ReconcileKeepHost     ReconcileOp = "keep_host"
)

type SourceVersion struct {
	Adapter string `json:"adapter"`
	Exists  bool   `json:"exists"`
	Hash    string `json:"hash"`
}

type MetadataSnapshot struct {
	Supported  bool          `json:"supported"`
	SourceKind SourceKind    `json:"source_kind"`
	Reason     string        `json:"reason,omitempty"`
	Source     SourceVersion `json:"source"`
	Name       NameBaseline  `json:"name"`
}

type RoleMetadata struct {
	Name NameTarget
}

// RoleMetadataAdapter decouples host metadata reconciliation from any specific
// agent runtime backend (OpenClaw, Hermes, etc.).
type RoleMetadataAdapter interface {
	AdapterVersion() string
	SupportedMetadataFields() []string
	ExtractRoleMetadata(ctx context.Context, roleID string) (MetadataSnapshot, error)
	PushRoleMetadata(ctx context.Context, roleID string, expected SourceVersion, desired RoleMetadata) (MetadataSnapshot, error)
}

// RoleSyncRecord is persisted in SQLite under kind="role-sync", keyed by role_id,
// keeping sync state and SyncRevision cleanly decoupled from config.json.
type RoleSyncRecord struct {
	RoleID             string       `json:"role_id"`
	SyncRevision       string       `json:"sync_revision"`
	AdapterVersion     string       `json:"adapter_version"`
	Status             SyncStatus   `json:"status"`
	Reason             string       `json:"reason,omitempty"`
	SyncedBase         NameBaseline `json:"synced_base"`
	SyncedSourceHash   string       `json:"synced_source_hash,omitempty"`
	ObservedBackend    NameBaseline `json:"observed_backend"`
	ObservedSourceHash string       `json:"observed_source_hash,omitempty"`
	ObservedKind       SourceKind   `json:"observed_kind,omitempty"`
	HostRoleRevision   string       `json:"host_role_revision,omitempty"`
	PendingWrite       bool         `json:"pending_write,omitempty"`
	UpdatedAt          time.Time    `json:"updated_at"`
}

type ReconcileRequest struct {
	RoleID               string
	Op                   ReconcileOp
	InitNewRole          bool   // true only for provable brand-new non-default role creation
	ReadOnly             bool   // true when opening details/view without forcing writes
	ExpectedRoleRevision string // required for adopt_backend and keep_host
	ExpectedSourceHash   string // required for adopt_backend and keep_host
	ExpectedSyncRevision string // required for adopt_backend and keep_host
}

// OpenClawMetadataAdapter implements RoleMetadataAdapter against each role's
// isolated workspace IDENTITY.md via narrow host-only workspace methods.
type OpenClawMetadataAdapter struct {
	runtime *ConversationRuntime
}

func NewOpenClawMetadataAdapter(rt *ConversationRuntime) *OpenClawMetadataAdapter {
	return &OpenClawMetadataAdapter{runtime: rt}
}

func (a *OpenClawMetadataAdapter) AdapterVersion() string { return openClawMetadataAdapterVersion }

func (a *OpenClawMetadataAdapter) SupportedMetadataFields() []string { return []string{"name"} }

func (a *OpenClawMetadataAdapter) ExtractRoleMetadata(ctx context.Context, roleID string) (MetadataSnapshot, error) {
	if a.runtime != nil && a.runtime.config != nil {
		dir := RoleWorkspaceDir(RuntimeRootDir(a.runtime.config.Home), roleID)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			return MetadataSnapshot{
				Supported:  true,
				SourceKind: SourceAbsent,
				Source:     SourceVersion{Adapter: a.AdapterVersion(), Exists: false, Hash: workspace.MissingRevision},
				Name:       NameBaseline{Kind: NameAbsent},
			}, nil
		}
	}
	ws, err := a.runtime.WorkspaceForRole(roleID)
	if err != nil {
		return MetadataSnapshot{}, err
	}
	doc, err := ws.ReadIdentityDocument(ctx)
	if err != nil {
		if workspace.Code(err) == "file_too_large" {
			return MetadataSnapshot{
				Supported:  true,
				SourceKind: SourceUnparseable,
				Reason:     "file_too_large",
				Source:     SourceVersion{Adapter: a.AdapterVersion(), Exists: true, Hash: ""},
			}, nil
		}
		return MetadataSnapshot{}, err
	}
	parsed := ParseIdentityMarkdown(doc.Exists, doc.Data)
	return MetadataSnapshot{
		Supported:  true,
		SourceKind: parsed.Kind,
		Reason:     parsed.Reason,
		Source:     SourceVersion{Adapter: a.AdapterVersion(), Exists: doc.Exists, Hash: doc.Revision},
		Name:       parsed.Name,
	}, nil
}

func (a *OpenClawMetadataAdapter) PushRoleMetadata(ctx context.Context, roleID string, expected SourceVersion, desired RoleMetadata) (MetadataSnapshot, error) {
	ws, err := a.runtime.WorkspaceForRole(roleID)
	if err != nil {
		return MetadataSnapshot{}, err
	}
	expectedRev := expected.Hash
	if expectedRev == "" && !expected.Exists {
		expectedRev = workspace.MissingRevision
	}
	doc, err := ws.ReplaceIdentityName(ctx, expectedRev, func(exists bool, current []byte) ([]byte, error) {
		return RewriteIdentityName(exists, current, desired.Name)
	})
	if err != nil {
		return MetadataSnapshot{}, err
	}
	parsed := ParseIdentityMarkdown(doc.Exists, doc.Data)
	return MetadataSnapshot{
		Supported:  true,
		SourceKind: parsed.Kind,
		Reason:     parsed.Reason,
		Source:     SourceVersion{Adapter: a.AdapterVersion(), Exists: doc.Exists, Hash: doc.Revision},
		Name:       parsed.Name,
	}, nil
}

// RoleMetadataCoordinator serializes host <-> runtime metadata reconciliation
// per role and maintains durable SQLite role-sync records.
type RoleMetadataCoordinator struct {
	config        *config.Manager
	store         *store.Store
	adapter       RoleMetadataAdapter
	isRoleBusy    func(roleID string) bool
	onHostUpdated func(roleID string)
	mu            sync.Mutex
	roleLocks     map[string]*sync.Mutex
}

func NewRoleMetadataCoordinator(
	cfg *config.Manager,
	db *store.Store,
	adapter RoleMetadataAdapter,
	isRoleBusy func(roleID string) bool,
	onHostUpdated func(roleID string),
) *RoleMetadataCoordinator {
	return &RoleMetadataCoordinator{
		config:        cfg,
		store:         db,
		adapter:       adapter,
		isRoleBusy:    isRoleBusy,
		onHostUpdated: onHostUpdated,
		roleLocks:     map[string]*sync.Mutex{},
	}
}

func (c *RoleMetadataCoordinator) lockRole(roleID string) func() {
	c.mu.Lock()
	rm, ok := c.roleLocks[roleID]
	if !ok {
		rm = &sync.Mutex{}
		c.roleLocks[roleID] = rm
	}
	c.mu.Unlock()
	rm.Lock()
	return rm.Unlock
}

func hostNameBaseline(role config.RoleConfig) NameBaseline {
	if role.NameDefault {
		return NameBaseline{Kind: NameNativePlaceholder}
	}
	return NameBaseline{Kind: NameLiteral, Value: role.Name}
}

func hostNameTarget(role config.RoleConfig) NameTarget {
	if role.NameDefault {
		return NameTarget{Kind: NameNativePlaceholder}
	}
	return NameTarget{Kind: NameLiteral, Value: role.Name}
}

func (c *RoleMetadataCoordinator) loadRecord(roleID string) (RoleSyncRecord, bool, error) {
	var rec RoleSyncRecord
	err := c.store.Get(store.BucketRoleSync, roleID, &rec)
	if errors.Is(err, store.ErrNotFound) {
		return RoleSyncRecord{
			RoleID:     roleID,
			SyncedBase: NameBaseline{Kind: NameUninitialized},
		}, false, nil
	}
	if err != nil {
		return RoleSyncRecord{}, false, err
	}
	return rec, true, nil
}

func syncRecordEqual(a, b RoleSyncRecord) bool {
	return a.RoleID == b.RoleID &&
		a.AdapterVersion == b.AdapterVersion &&
		a.Status == b.Status &&
		a.Reason == b.Reason &&
		a.SyncedBase == b.SyncedBase &&
		a.SyncedSourceHash == b.SyncedSourceHash &&
		a.ObservedBackend == b.ObservedBackend &&
		a.ObservedSourceHash == b.ObservedSourceHash &&
		a.ObservedKind == b.ObservedKind &&
		a.HostRoleRevision == b.HostRoleRevision &&
		a.PendingWrite == b.PendingWrite
}

func (c *RoleMetadataCoordinator) saveRecord(rec RoleSyncRecord) (RoleSyncRecord, error) {
	if prev, ok, err := c.loadRecord(rec.RoleID); err == nil && ok && prev.SyncRevision != "" && syncRecordEqual(prev, rec) {
		return prev, nil
	}
	rec.SyncRevision = model.ID()
	rec.UpdatedAt = time.Now().UTC()
	if err := c.store.Put(store.BucketRoleSync, rec.RoleID, rec); err != nil {
		return RoleSyncRecord{}, err
	}
	return rec, nil
}

// GetSyncRecord returns the last persisted sync record for roleID without I/O.
func (c *RoleMetadataCoordinator) GetSyncRecord(roleID string) (RoleSyncRecord, bool) {
	rec, ok, err := c.loadRecord(roleID)
	if err != nil {
		return RoleSyncRecord{}, false
	}
	return rec, ok
}

// IsNameDriftUnresolved returns true when a role has an unresolved backend_changed
// or conflict state requiring explicit human resolution before CLI/MCP rename.
func (c *RoleMetadataCoordinator) IsNameDriftUnresolved(roleID string) bool {
	rec, ok := c.GetSyncRecord(roleID)
	if !ok {
		return false
	}
	return rec.Status == SyncBackendChanged || rec.Status == SyncConflict
}

// ReconcileRoleMetadata runs the unified ADR-AST-023 3-way reconciliation
// (auto_reconcile, adopt_backend, keep_host) serialized per role.
func (c *RoleMetadataCoordinator) ReconcileRoleMetadata(ctx context.Context, req ReconcileRequest) (RoleSyncRecord, error) {
	if req.RoleID == "" {
		req.RoleID = config.DefaultRoleID
	}
	if req.Op == "" {
		req.Op = ReconcileAuto
	}
	unlock := c.lockRole(req.RoleID)
	defer unlock()
	return c.reconcileLocked(ctx, req)
}

// RunSerializedRename executes a role update under the same per-role metadata
// sync lock used by ReconcileRoleMetadata and human conflict resolution. When
// checkAutomationDrift is true, it performs a live read-only extraction of
// IDENTITY.md before calling apply and blocks with human_required if any
// unresolved drift or parse error exists.
func (c *RoleMetadataCoordinator) RunSerializedRename(
	ctx context.Context,
	roleID string,
	checkAutomationDrift bool,
	apply func() (config.Config, config.RoleConfig, bool, error),
) (config.Config, config.RoleConfig, error) {
	if roleID == "" {
		roleID = config.DefaultRoleID
	}
	unlock := c.lockRole(roleID)
	defer unlock()

	if checkAutomationDrift {
		live, err := c.reconcileLocked(ctx, ReconcileRequest{
			RoleID:   roleID,
			Op:       ReconcileAuto,
			ReadOnly: true,
		})
		if err != nil {
			return config.Config{}, config.RoleConfig{}, err
		}
		if live.Status == SyncBackendChanged || live.Status == SyncConflict || live.Status == SyncUnparseable {
			return config.Config{}, config.RoleConfig{}, conversation.FailKey("human_required", "err.role.sync_human_required")
		}
		if live.Status == SyncUnavailable {
			return config.Config{}, config.RoleConfig{}, conversation.FailKey("unavailable", "err.role.sync_unavailable")
		}
	}

	savedCfg, updated, nameChanged, err := apply()
	if err != nil {
		return config.Config{}, config.RoleConfig{}, err
	}
	if nameChanged {
		_, _ = c.reconcileLocked(ctx, ReconcileRequest{
			RoleID: updated.ID,
			Op:     ReconcileAuto,
		})
	}
	return savedCfg, updated, nil
}

func baselineEquivalent(base, observed NameBaseline) bool {
	if base == observed {
		return true
	}
	return base.Kind == NameNativePlaceholder && observed.Kind == NameAbsent
}

func isInSyncCacheHit(req ReconcileRequest, hasPrev bool, prev RoleSyncRecord, snap MetadataSnapshot, role config.RoleConfig, hostBase NameBaseline, adapterVer string) bool {
	return req.Op == ReconcileAuto && hasPrev && prev.Status == SyncInSync && !prev.PendingWrite &&
		prev.ObservedSourceHash == snap.Source.Hash &&
		prev.HostRoleRevision == role.Revision &&
		prev.SyncedBase == hostBase &&
		prev.AdapterVersion == adapterVer
}

func observedRecord(prev RoleSyncRecord, role config.RoleConfig, adapterVer string, status SyncStatus, reason string, snap MetadataSnapshot, pendingWrite bool) RoleSyncRecord {
	rec := prev
	rec.RoleID = role.ID
	rec.AdapterVersion = adapterVer
	rec.Status = status
	rec.Reason = reason
	rec.ObservedBackend = snap.Name
	rec.ObservedSourceHash = snap.Source.Hash
	rec.ObservedKind = snap.SourceKind
	rec.HostRoleRevision = role.Revision
	rec.PendingWrite = pendingWrite
	return rec
}

func inSyncRecord(prev RoleSyncRecord, role config.RoleConfig, adapterVer string, syncedBase NameBaseline, snap MetadataSnapshot) RoleSyncRecord {
	rec := observedRecord(prev, role, adapterVer, SyncInSync, "", snap, false)
	rec.SyncedBase = syncedBase
	rec.SyncedSourceHash = snap.Source.Hash
	return rec
}

func (c *RoleMetadataCoordinator) saveUnsupportedRecord(prev RoleSyncRecord, role config.RoleConfig, adapterVer string) (RoleSyncRecord, error) {
	rec := prev
	rec.RoleID = role.ID
	if adapterVer != "" {
		rec.AdapterVersion = adapterVer
	}
	rec.Status = SyncUnsupported
	rec.PendingWrite = false
	rec.HostRoleRevision = role.Revision
	return c.saveRecord(rec)
}

func (c *RoleMetadataCoordinator) handleExtractError(
	role config.RoleConfig,
	prev RoleSyncRecord,
	hasPrev bool,
	adapterVer string,
	req ReconcileRequest,
	extractErr error,
) (RoleSyncRecord, error) {
	// Never clobber an already-detected unresolved drift or parse error on a
	// transient file read/lock failure so automation cannot bypass human confirmation.
	if hasPrev && (prev.Status == SyncBackendChanged || prev.Status == SyncConflict || prev.Status == SyncUnparseable) {
		if req.Op == ReconcileAdoptBackend || req.Op == ReconcileKeepHost {
			return prev, conversation.FailKey("unavailable", "err.role.sync_unavailable")
		}
		return prev, nil
	}
	// Preserve existing SyncedBase on transient unavailable errors.
	rec := prev
	rec.RoleID = role.ID
	rec.AdapterVersion = adapterVer
	rec.Status = SyncUnavailable
	rec.Reason = workspace.Code(extractErr)
	rec.HostRoleRevision = role.Revision
	saved, saveErr := c.saveRecord(rec)
	if saveErr != nil {
		return RoleSyncRecord{}, saveErr
	}
	if req.Op == ReconcileAdoptBackend || req.Op == ReconcileKeepHost {
		return saved, conversation.FailKey("unavailable", "err.role.sync_unavailable")
	}
	return saved, nil
}

func classifyAutoReconcile(
	role config.RoleConfig,
	prev RoleSyncRecord,
	hostBase NameBaseline,
	backendBase NameBaseline,
	req ReconcileRequest,
) (status SyncStatus, canAutoPush bool, convergeDefaultPlaceholder bool) {
	syncedBase := prev.SyncedBase
	if syncedBase.Kind == "" {
		syncedBase.Kind = NameUninitialized
	}
	if syncedBase.Kind == NameUninitialized {
		switch {
		case (req.InitNewRole || prev.PendingWrite) && role.ID != config.DefaultRoleID && (backendBase.Kind == NameAbsent || backendBase.Kind == NameNativePlaceholder):
			// Provable brand-new non-default role initialization (or retry of deferred init write).
			return SyncHostAhead, true, false
		case role.NameDefault && (backendBase.Kind == NameAbsent || backendBase.Kind == NameNativePlaceholder):
			// Fresh install or v1 upgrade where default role has absent/placeholder file:
			// record native_placeholder baseline without writing IDENTITY.md.
			return SyncInSync, false, true
		case backendBase.Kind == NameLiteral:
			// v1 upgrade first boot where backend already has a literal Name (even "助手"/"Assistant"):
			// surface backend_changed for explicit 1-click human confirmation.
			return SyncBackendChanged, false, false
		default:
			// Non-default role with uninitialized baseline and absent field (not init flow):
			return SyncHostAhead, false, false
		}
	}

	hostChanged := hostBase != syncedBase
	backendChanged := !baselineEquivalent(syncedBase, backendBase)
	switch {
	case hostChanged && !backendChanged:
		return SyncHostAhead, true, false
	case !hostChanged && backendChanged:
		// Includes deleting Name when SyncedBase was literal -> backend_changed, never auto-recreate.
		return SyncBackendChanged, false, false
	case hostChanged && backendChanged:
		// Includes deleting Name while host renamed -> conflict.
		return SyncConflict, false, false
	default:
		return SyncConflict, false, false
	}
}

func (c *RoleMetadataCoordinator) tryAutoPushHostName(
	ctx context.Context,
	role config.RoleConfig,
	prev RoleSyncRecord,
	snap MetadataSnapshot,
	adapterVer string,
	hostBase NameBaseline,
) (saved RoleSyncRecord, handled bool, conflict bool, err error) {
	if c.isRoleBusy != nil && c.isRoleBusy(role.ID) {
		saved, err = c.saveRecord(observedRecord(prev, role, adapterVer, SyncHostAhead, "role_busy", snap, true))
		return saved, true, false, err
	}
	pushed, pushErr := c.adapter.PushRoleMetadata(ctx, role.ID, snap.Source, RoleMetadata{Name: hostNameTarget(role)})
	if pushErr == nil {
		saved, err = c.saveRecord(inSyncRecord(prev, role, adapterVer, hostBase, pushed))
		return saved, true, false, err
	}
	code := workspace.Code(pushErr)
	if code == "busy" {
		saved, err = c.saveRecord(observedRecord(prev, role, adapterVer, SyncHostAhead, "role_busy", snap, true))
		return saved, true, false, err
	}
	if code == "revision_conflict" {
		// File changed concurrently while pushing -> mark conflict for human review.
		return RoleSyncRecord{}, false, true, nil
	}
	saved, err = c.saveRecord(observedRecord(prev, role, adapterVer, SyncUnavailable, code, snap, true))
	return saved, true, false, err
}

func (c *RoleMetadataCoordinator) reconcileAutoLocked(
	ctx context.Context,
	role config.RoleConfig,
	prev RoleSyncRecord,
	snap MetadataSnapshot,
	adapterVer string,
	hostBase NameBaseline,
	req ReconcileRequest,
) (RoleSyncRecord, error) {
	if snap.SourceKind == SourceUnparseable {
		return c.saveRecord(observedRecord(prev, role, adapterVer, SyncUnparseable, snap.Reason, snap, false))
	}

	backendBase := snap.Name

	// Crash-recovery & convergence rule: if Host == Backend (including default
	// role native_placeholder with absent IDENTITY.md), advance baseline to
	// in_sync without writing disk.
	if baselineEquivalent(hostBase, backendBase) {
		return c.saveRecord(inSyncRecord(prev, role, adapterVer, hostBase, snap))
	}

	status, canAutoPush, convergeDefaultPlaceholder := classifyAutoReconcile(role, prev, hostBase, backendBase, req)
	if convergeDefaultPlaceholder {
		return c.saveRecord(inSyncRecord(prev, role, adapterVer, NameBaseline{Kind: NameNativePlaceholder}, snap))
	}

	// Archived roles or read-only views NEVER auto-write IDENTITY.md.
	if canAutoPush && !role.Archived && !req.ReadOnly {
		saved, handled, conflict, err := c.tryAutoPushHostName(ctx, role, prev, snap, adapterVer, hostBase)
		if handled {
			return saved, err
		}
		if conflict {
			status = SyncConflict
		}
	}

	return c.saveRecord(observedRecord(prev, role, adapterVer, status, "", snap, status == SyncHostAhead && !role.Archived))
}

func (c *RoleMetadataCoordinator) reconcileLocked(ctx context.Context, req ReconcileRequest) (RoleSyncRecord, error) {
	cfg := c.config.Get()
	role, ok := cfg.Role(req.RoleID)
	if !ok {
		return RoleSyncRecord{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
	}

	prev, hasPrev, err := c.loadRecord(role.ID)
	if err != nil {
		return RoleSyncRecord{}, err
	}

	if c.adapter == nil || !supportsField(c.adapter.SupportedMetadataFields(), "name") {
		return c.saveUnsupportedRecord(prev, role, "")
	}

	adapterVer := c.adapter.AdapterVersion()
	hostBase := hostNameBaseline(role)

	// Extract current backend snapshot (pure read-only, zero model calls).
	snap, extractErr := c.adapter.ExtractRoleMetadata(ctx, role.ID)
	if extractErr != nil {
		return c.handleExtractError(role, prev, hasPrev, adapterVer, req, extractErr)
	}
	if !snap.Supported {
		return c.saveUnsupportedRecord(prev, role, adapterVer)
	}

	// Fast-path cache skip ONLY for stable in_sync with PendingWrite=false and
	// all 4 invariants matching (ADR-AST-023).
	if isInSyncCacheHit(req, hasPrev, prev, snap, role, hostBase, adapterVer) {
		return prev, nil
	}

	switch req.Op {
	case ReconcileAdoptBackend:
		return c.handleAdoptBackend(role, prev, snap, adapterVer, req)
	case ReconcileKeepHost:
		return c.handleKeepHost(ctx, role, prev, snap, adapterVer, hostBase, req)
	default:
		return c.reconcileAutoLocked(ctx, role, prev, snap, adapterVer, hostBase, req)
	}
}

func (c *RoleMetadataCoordinator) verifyExpectedRevisions(role config.RoleConfig, prev RoleSyncRecord, snap MetadataSnapshot, req ReconcileRequest) error {
	if req.ExpectedRoleRevision == "" || req.ExpectedSourceHash == "" || req.ExpectedSyncRevision == "" {
		return conversation.FailKey("invalid_request", "err.role.sync_revision_required")
	}
	if role.Revision != req.ExpectedRoleRevision || prev.SyncRevision != req.ExpectedSyncRevision || snap.Source.Hash != req.ExpectedSourceHash {
		return conversation.FailKey("revision_conflict", "err.role.sync_revision_conflict")
	}
	return nil
}

func (c *RoleMetadataCoordinator) handleAdoptBackend(
	role config.RoleConfig,
	prev RoleSyncRecord,
	snap MetadataSnapshot,
	adapterVer string,
	req ReconcileRequest,
) (RoleSyncRecord, error) {
	if role.Archived {
		return prev, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	if err := c.verifyExpectedRevisions(role, prev, snap, req); err != nil {
		return prev, err
	}
	if snap.SourceKind != SourceStructured || snap.Name.Kind != NameLiteral {
		return prev, conversation.FailKey("invalid_request", "err.role.sync_no_literal_name")
	}
	candidate, err := config.ValidateRoleName(snap.Name.Value)
	if err != nil {
		return prev, conversation.FailKey("invalid_request", "err.role.invalid_name")
	}

	var updatedRole config.RoleConfig
	if _, err := c.config.Update(func(cur config.Config) (config.Config, error) {
		idx := -1
		for i := range cur.Roles {
			if cur.Roles[i].ID == role.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return config.Config{}, conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
		}
		if cur.Roles[idx].Archived {
			return config.Config{}, conversation.FailKey("role_archived", "err.conv.role_archived")
		}
		if cur.Roles[idx].Revision != req.ExpectedRoleRevision {
			return config.Config{}, conversation.FailKey("revision_conflict", "err.role.sync_revision_conflict")
		}
		if err := config.CheckRoleNameUnique(cur.Roles, role.ID, candidate); err != nil {
			return config.Config{}, conversation.FailKey("conflict", "err.role.name_duplicate")
		}
		cur.Roles[idx].Name = candidate
		cur.Roles[idx].NameDefault = false
		cur.Roles[idx].Revision = model.ID()
		cur.Roles[idx].UpdatedAt = model.Now()
		updatedRole = cur.Roles[idx]
		return cur, nil
	}); err != nil {
		return prev, err
	}

	rec := prev
	rec.RoleID = role.ID
	rec.AdapterVersion = adapterVer
	rec.Status = SyncInSync
	rec.Reason = ""
	rec.SyncedBase = NameBaseline{Kind: NameLiteral, Value: candidate}
	rec.SyncedSourceHash = snap.Source.Hash
	rec.ObservedBackend = snap.Name
	rec.ObservedSourceHash = snap.Source.Hash
	rec.ObservedKind = snap.SourceKind
	rec.HostRoleRevision = updatedRole.Revision
	rec.PendingWrite = false
	saved, err := c.saveRecord(rec)
	if err != nil {
		return RoleSyncRecord{}, err
	}
	if c.onHostUpdated != nil {
		c.onHostUpdated(role.ID)
	}
	return saved, nil
}

func (c *RoleMetadataCoordinator) handleKeepHost(
	ctx context.Context,
	role config.RoleConfig,
	prev RoleSyncRecord,
	snap MetadataSnapshot,
	adapterVer string,
	hostBase NameBaseline,
	req ReconcileRequest,
) (RoleSyncRecord, error) {
	if role.Archived {
		return prev, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	if err := c.verifyExpectedRevisions(role, prev, snap, req); err != nil {
		return prev, err
	}
	// General keep_host MUST NOT overwrite unparseable IDENTITY.md (ADR-AST-023).
	if snap.SourceKind == SourceUnparseable {
		return prev, conversation.FailKey("unparseable", "err.role.sync_unparseable")
	}
	if c.isRoleBusy != nil && c.isRoleBusy(role.ID) {
		return prev, conversation.FailKey("busy", "err.conv.active_turn_draft_kept")
	}

	pushed, err := c.adapter.PushRoleMetadata(ctx, role.ID, snap.Source, RoleMetadata{Name: hostNameTarget(role)})
	if err != nil {
		code := workspace.Code(err)
		if code == "revision_conflict" {
			return prev, conversation.FailKey("revision_conflict", "err.role.sync_revision_conflict")
		}
		if code == "busy" {
			return prev, conversation.FailKey("busy", "err.conv.active_turn_draft_kept")
		}
		return prev, conversation.FailKey("unavailable", "err.role.sync_unavailable")
	}

	rec := prev
	rec.RoleID = role.ID
	rec.AdapterVersion = adapterVer
	rec.Status = SyncInSync
	rec.Reason = ""
	rec.SyncedBase = hostBase
	rec.SyncedSourceHash = pushed.Source.Hash
	rec.ObservedBackend = pushed.Name
	rec.ObservedSourceHash = pushed.Source.Hash
	rec.ObservedKind = pushed.SourceKind
	rec.HostRoleRevision = role.Revision
	rec.PendingWrite = false
	return c.saveRecord(rec)
}

func supportsField(fields []string, target string) bool {
	for _, f := range fields {
		if strings.EqualFold(f, target) {
			return true
		}
	}
	return false
}
