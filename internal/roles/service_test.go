package roles

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/store"
)

type fakeChatBackend struct {
	barrierCalls int
	revoked      []string
	purgedDrafts []string
	gcDeleted    []string
}

func (f *fakeChatBackend) BeginConfigurationWithBusyRoles() (func(), []string, error) {
	f.barrierCalls++
	return func() {}, nil, nil
}
func (f *fakeChatBackend) RevokeRole(roleID string) { f.revoked = append(f.revoked, roleID) }
func (f *fakeChatBackend) PurgeRoleDrafts(roleID string) {
	f.purgedDrafts = append(f.purgedDrafts, roleID)
}
func (f *fakeChatBackend) DeleteMediaGCItem(kind, pathKey, _ string, _ func(string) (bool, error)) error {
	f.gcDeleted = append(f.gcDeleted, kind+":"+pathKey)
	return nil
}

type fakeRuntimeBackend struct {
	staticConfigCalls int
	seeded            []string
	promptSyncs       int
	forgotten         []string
	purged            []string
}

func (f *fakeRuntimeBackend) BeginStaticConfig(context.Context) (func(), error) {
	f.staticConfigCalls++
	return func() {}, nil
}
func (f *fakeRuntimeBackend) SeedRoleNativeTemplates(roleID string) error {
	f.seeded = append(f.seeded, roleID)
	return nil
}
func (f *fakeRuntimeBackend) SyncRolePrompts() error {
	f.promptSyncs++
	return nil
}
func (f *fakeRuntimeBackend) ConfigureRoleWorkspace(string, bool, string) {}
func (f *fakeRuntimeBackend) ForgetRoleWorkspace(roleID string) {
	f.forgotten = append(f.forgotten, roleID)
}
func (f *fakeRuntimeBackend) PurgeNativeData(roleID string) error {
	f.purged = append(f.purged, roleID)
	return nil
}

func newTestRoleService(t *testing.T) (*Service, *fakeChatBackend, *fakeRuntimeBackend, *store.Store) {
	t.Helper()
	home := t.TempDir()
	cfg, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(home, "asterhand.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	chat := &fakeChatBackend{}
	rt := &fakeRuntimeBackend{}
	svc := NewService(Dependencies{
		Config:  cfg,
		Store:   db,
		Chat:    chat,
		Runtime: rt,
	})
	return svc, chat, rt, db
}

func TestRoleServiceCreatePatchArchiveAndDelete(t *testing.T) {
	ctx := context.Background()
	svc, chat, rt, _ := newTestRoleService(t)

	// Automation create always forces Tools.Enabled = false even when nil/true requested.
	wantTools := true
	autoRole, err := svc.Create(ctx, CreateInput{
		Name:           "Researcher",
		Description:    "Reads docs",
		ToolsEnabled:   &wantTools,
		FromAutomation: true,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if autoRole.Tools.Enabled || autoRole.EffectiveTools {
		t.Fatalf("automation Create must force tools disabled: %+v", autoRole)
	}
	if chat.barrierCalls != 1 || rt.staticConfigCalls != 1 {
		t.Fatalf("expected Create to acquire L1 barrier once, got chat=%d rt=%d", chat.barrierCalls, rt.staticConfigCalls)
	}

	// Hot patch (name/description/persona) must NOT trigger L1 barrier.
	newDesc := "Updated summary"
	patched, err := svc.Patch(ctx, PatchInput{
		RoleID:           autoRole.ID,
		ExpectedRevision: autoRole.Revision,
		Description:      &newDesc,
	})
	if err != nil || patched.Description != newDesc {
		t.Fatalf("hot Patch failed: %v (%+v)", err, patched)
	}
	if chat.barrierCalls != 1 || rt.staticConfigCalls != 1 {
		t.Fatalf("hot Patch should not acquire L1 barrier: chat=%d rt=%d", chat.barrierCalls, rt.staticConfigCalls)
	}

	// Human role with tools enabled rejects automation persona patch without execute grant.
	humanRole, err := svc.Create(ctx, CreateInput{Name: "Builder", ToolsEnabled: &wantTools})
	if err != nil || !humanRole.Tools.Enabled {
		t.Fatalf("human Create failed: %v (%+v)", err, humanRole)
	}
	newPersona := "Escalate"
	_, err = svc.Patch(ctx, PatchInput{
		RoleID:           humanRole.ID,
		ExpectedRevision: humanRole.Revision,
		Persona:          &newPersona,
		FromAutomation:   true,
		HasExecuteGrant:  false,
	})
	if err == nil || conversation.PublicError(err).Code != "forbidden" {
		t.Fatalf("expected forbidden for automation persona patch without execute grant, got %v", err)
	}

	// Changing model_override acquires L1 barrier.
	prov, err := llm.Resolve(svc.cfg.Get().LLM.Provider)
	if err != nil || len(prov.Describe().Models) == 0 {
		t.Fatalf("resolve provider models: %v", err)
	}
	modelName := prov.Describe().Models[0]
	barriersBefore := chat.barrierCalls
	patchedModel, err := svc.Patch(ctx, PatchInput{
		RoleID:           autoRole.ID,
		ExpectedRevision: patched.Revision,
		ModelOverride:    &modelName,
	})
	if err != nil || patchedModel.ModelOverride != modelName {
		t.Fatalf("model_override Patch failed: %v (%+v)", err, patchedModel)
	}
	if chat.barrierCalls != barriersBefore+1 {
		t.Fatalf("expected model_override Patch to acquire L1 barrier")
	}

	// Last local role persistence + fallback on archive.
	if err := svc.SetLastLocalRoleID(autoRole.ID); err != nil {
		t.Fatalf("SetLastLocalRoleID failed: %v", err)
	}
	if got := svc.LastLocalRoleID(); got != autoRole.ID {
		t.Fatalf("LastLocalRoleID = %q, want %q", got, autoRole.ID)
	}

	archived, err := svc.SetArchived(ctx, autoRole.ID, true, patchedModel.Revision, false)
	if err != nil || !archived.Archived {
		t.Fatalf("SetArchived failed: %v (%+v)", err, archived)
	}
	if got := svc.LastLocalRoleID(); got != config.DefaultRoleID {
		t.Fatalf("LastLocalRoleID should fall back to default after archive, got %q", got)
	}

	// Delete archived role -> tombstone persisted, LookupState reports Deleted=true.
	if err := svc.Delete(ctx, autoRole.ID, archived.Revision); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	st := svc.LookupState(autoRole.ID)
	if !st.Deleted || st.Exists {
		t.Fatalf("expected Deleted tombstone state, got %+v", st)
	}
	if len(rt.purged) != 1 || rt.purged[0] != autoRole.ID {
		t.Fatalf("expected native purge for %s, got %v", autoRole.ID, rt.purged)
	}
}

func TestRoleServiceResumePendingDelete(t *testing.T) {
	ctx := context.Background()
	svc, _, rt, db := newTestRoleService(t)

	role, err := svc.Create(ctx, CreateInput{Name: "Temporary"})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := svc.SetArchived(ctx, role.ID, true, role.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate crash mid-delete right after native purge.
	if err := db.Put(store.BucketRoleDelete, archived.ID, DeleteRecord{
		RoleID: archived.ID,
		State:  DeleteStateNativeDataRemoved,
	}); err != nil {
		t.Fatal(err)
	}
	svc.ResumePendingDeletes(ctx)
	if st := svc.LookupState(archived.ID); !st.Deleted {
		t.Fatalf("expected resumed delete to reach deleted tombstone, got %+v", st)
	}
	if len(rt.purged) != 0 {
		t.Fatalf("resuming from native_data_removed should not re-run native purge: %v", rt.purged)
	}
}

func TestRoleServicePatchValidationOrder(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestRoleService(t)

	activeRole, err := svc.Create(ctx, CreateInput{Name: "ActiveRole"})
	if err != nil {
		t.Fatal(err)
	}
	toDelete, err := svc.Create(ctx, CreateInput{Name: "DeletedRole"})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := svc.SetArchived(ctx, toDelete.ID, true, toDelete.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, archived.ID, archived.Revision); err != nil {
		t.Fatal(err)
	}

	invalidName := "   "
	tests := []struct {
		name     string
		input    PatchInput
		wantCode string
	}{
		{
			name: "deleted_role_with_invalid_name_returns_role_deleted",
			input: PatchInput{
				RoleID:           archived.ID,
				ExpectedRevision: archived.Revision,
				Name:             &invalidName,
			},
			wantCode: "role_deleted",
		},
		{
			name: "active_role_with_invalid_name_returns_invalid_request",
			input: PatchInput{
				RoleID:           activeRole.ID,
				ExpectedRevision: activeRole.Revision,
				Name:             &invalidName,
			},
			wantCode: "invalid_request",
		},
		{
			name: "deleted_role_with_empty_revision_returns_invalid_request",
			input: PatchInput{
				RoleID:           archived.ID,
				ExpectedRevision: "",
				Name:             &invalidName,
			},
			wantCode: "invalid_request",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Patch(ctx, tc.input)
			if err == nil {
				t.Fatalf("expected error code %q, got nil", tc.wantCode)
			}
			pub := conversation.PublicError(err)
			if pub.Code != tc.wantCode {
				t.Fatalf("Patch error code = %q, want %q (err=%v)", pub.Code, tc.wantCode, err)
			}
		})
	}
}
