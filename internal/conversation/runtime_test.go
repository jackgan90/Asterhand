package conversation

import (
	"context"
	"errors"
	"testing"

	"github.com/jackgan90/Asterhand/internal/workspace"
)

type baseOptionalRuntime struct {
	*fixtureRuntime
	connState   string
	readReady   bool
	prepareErr  error
	bgSummary   string
	ws          *workspace.Service
	prepareCall int
}

func (r *baseOptionalRuntime) Connection(context.Context, bool) string { return r.connState }
func (r *baseOptionalRuntime) PrepareRead(context.Context, Binding) (bool, error) {
	return r.readReady, nil
}
func (r *baseOptionalRuntime) Prepare(context.Context, Binding) error {
	r.prepareCall++
	return r.prepareErr
}
func (r *baseOptionalRuntime) SummarizeBackground(context.Context, string) (string, error) {
	return r.bgSummary, nil
}
func (r *baseOptionalRuntime) Workspace() (*workspace.Service, error) { return r.ws, nil }
func (r *baseOptionalRuntime) SetWorkspacePolicy(context.Context, bool, string) (workspace.Status, error) {
	return workspace.Status{}, nil
}
func (r *baseOptionalRuntime) CurrentWorkspace() *workspace.Service { return r.ws }

type roleOptionalRuntime struct {
	*baseOptionalRuntime
	roleConn string
	roleBG   string
	roleWS   *workspace.Service
}

func (r *roleOptionalRuntime) DescribeRole(roleID string) (Descriptor, error) {
	return Descriptor{ID: "role:" + roleID}, nil
}
func (r *roleOptionalRuntime) ConnectionForRole(_ context.Context, roleID string, connect bool) string {
	if connect {
		return r.roleConn + ":" + roleID + ":connect"
	}
	return r.roleConn + ":" + roleID
}
func (r *roleOptionalRuntime) SummarizeBackgroundForRole(_ context.Context, roleID, _ string) (string, error) {
	return " " + r.roleBG + ":" + roleID + " ", nil
}
func (r *roleOptionalRuntime) WorkspaceForRole(string) (*workspace.Service, error) {
	return r.roleWS, nil
}
func (r *roleOptionalRuntime) CurrentWorkspaceForRole(string) *workspace.Service { return r.roleWS }

func TestRuntimeNarrowInterfaceHelpers(t *testing.T) {
	ctx := t.Context()
	plain := &fixtureRuntime{}
	if _, ok := runtimeConnection(plain, ctx, DefaultRole, false); ok {
		t.Fatal("plain runtime should not report connection support")
	}
	if ready, supported, err := runtimePrepareRead(plain, ctx, Binding{}); !ready || supported || err != nil {
		t.Fatalf("unexpected plain PrepareRead: ready=%v supported=%v err=%v", ready, supported, err)
	}
	if err := runtimePrepareSend(plain, ctx, Binding{}); err != nil {
		t.Fatalf("unexpected plain PrepareSend err: %v", err)
	}
	if got := runtimeSummarizeBackground(plain, ctx, DefaultRole, "facts"); got != "" {
		t.Fatalf("expected empty plain summary, got %q", got)
	}
	if _, err := runtimeWorkspaceForRole(plain, "r_0000000000000001"); PublicError(err).Code != "unsupported" {
		t.Fatalf("expected unsupported workspace for non-default role, got %v", err)
	}

	wsDefault := &workspace.Service{}
	base := &baseOptionalRuntime{
		fixtureRuntime: plain,
		connState:      "connected",
		readReady:      false,
		prepareErr:     errors.New("boom"),
		bgSummary:      "  done  ",
		ws:             wsDefault,
	}
	if conn, ok := runtimeConnection(base, ctx, DefaultRole, false); !ok || conn != "connected" {
		t.Fatalf("base Connection = (%q, %v)", conn, ok)
	}
	if ready, supported, err := runtimePrepareRead(base, ctx, Binding{}); ready || !supported || err != nil {
		t.Fatalf("base PrepareRead = (%v, %v, %v)", ready, supported, err)
	}
	if err := runtimePrepareSend(base, ctx, Binding{}); err == nil || base.prepareCall != 1 {
		t.Fatalf("base PrepareSend = (%v, calls=%d)", err, base.prepareCall)
	}
	if got := runtimeSummarizeBackground(base, ctx, DefaultRole, "facts"); got != "done" {
		t.Fatalf("base SummarizeBackground = %q", got)
	}
	if got, err := runtimeWorkspaceForRole(base, DefaultRole); err != nil || got != wsDefault {
		t.Fatalf("base WorkspaceForRole = (%v, %v)", got, err)
	}
	if got := runtimeCurrentWorkspaceForRole(base, DefaultRole); got != wsDefault {
		t.Fatalf("base CurrentWorkspaceForRole = %v", got)
	}
	if got := runtimeCurrentWorkspaceForRole(base, "r_0000000000000001"); got != nil {
		t.Fatalf("non-default CurrentWorkspaceForRole should be nil without RoleWorkspaceRuntime, got %v", got)
	}

	wsRole := &workspace.Service{}
	roleRT := &roleOptionalRuntime{baseOptionalRuntime: base, roleConn: "role-conn", roleBG: "role-bg", roleWS: wsRole}
	if d, err := runtimeDescribeRole(roleRT, "r_1111111111111111"); err != nil || d.ID != "role:r_1111111111111111" {
		t.Fatalf("DescribeRole = (%+v, %v)", d, err)
	}
	if conn, ok := runtimeConnection(roleRT, ctx, "r_1111111111111111", true); !ok || conn != "role-conn:r_1111111111111111:connect" {
		t.Fatalf("ConnectionForRole = (%q, %v)", conn, ok)
	}
	if got := runtimeSummarizeBackground(roleRT, ctx, "r_1111111111111111", "facts"); got != "role-bg:r_1111111111111111" {
		t.Fatalf("SummarizeBackgroundForRole = %q", got)
	}
	if got, err := runtimeWorkspaceForRole(roleRT, "r_1111111111111111"); err != nil || got != wsRole {
		t.Fatalf("RoleWorkspaceRuntime.WorkspaceForRole = (%v, %v)", got, err)
	}
	if got := runtimeCurrentWorkspaceForRole(roleRT, "r_1111111111111111"); got != wsRole {
		t.Fatalf("RoleWorkspaceRuntime.CurrentWorkspaceForRole = %v", got)
	}
}
