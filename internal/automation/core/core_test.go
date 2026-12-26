package core_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

func TestErrorAndCodes(t *testing.T) {
	err := core.Fail(core.CodeInvalidParameters, "bad field")
	if err.Code != "invalid_parameters" || err.Message != "bad field" {
		t.Fatalf("unexpected error: %+v", err)
	}
	if err.Error() != "invalid_parameters: bad field" {
		t.Fatalf("Error() = %q", err.Error())
	}
	codes := map[string]string{
		core.CodeInvalidParameters: "invalid_parameters",
		core.CodeForbidden:         "forbidden",
		core.CodeConflict:          "conflict",
		core.CodeNotFound:          "not_found",
		core.CodeBusy:              "busy",
		core.CodeUnavailable:       "unavailable",
		core.CodeInvalidRequest:    "invalid_request",
		core.CodeInvalidCursor:     "invalid_cursor",
	}
	for got, want := range codes {
		if got != want {
			t.Fatalf("code mismatch: got %q, want %q", got, want)
		}
	}
	if core.APIVersion != "1" || core.MaxRequest != 1<<20 || core.MaxResponse != 64<<10 || core.MaxWait != 30*time.Second {
		t.Fatalf("unexpected protocol limits")
	}
}

func TestPrincipalAuthorization(t *testing.T) {
	p := core.Principal{
		ID:       "harness:codex",
		Roles:    []string{"read", "execute"},
		Scopes:   map[string][]string{"workers": {"wrk_1"}, "commands": {"*"}},
		Toolsets: map[string]bool{core.ToolsetCollab: true},
	}
	if !p.Role("") || !p.Role("read") || p.Role("edit") {
		t.Fatalf("unexpected role check")
	}
	if !p.AllowsToolset(core.ToolsetCollab) || !p.AllowsToolset(core.ToolsetCore) || p.AllowsToolset(core.ToolsetGeneral) || p.AllowsToolset("") {
		t.Fatalf("unexpected toolset check")
	}
	if !p.Allows("workers", "wrk_1") || p.Allows("workers", "wrk_2") || !p.Allows("commands", "any") {
		t.Fatalf("unexpected scope check")
	}
	var ae *core.Error
	if err := p.Require("workers", "wrk_2"); !errors.As(err, &ae) || ae.Code != core.CodeForbidden {
		t.Fatalf("expected forbidden error, got %v", err)
	}
	if err := p.Require("workers", "wrk_1"); err != nil {
		t.Fatalf("unexpected require error: %v", err)
	}
	unrestricted := core.Principal{}
	if !unrestricted.AllowsToolset(core.ToolsetGeneral) || !unrestricted.AllowsToolset(core.ToolsetCollab) {
		t.Fatalf("nil Toolsets should remain unrestricted")
	}
}
