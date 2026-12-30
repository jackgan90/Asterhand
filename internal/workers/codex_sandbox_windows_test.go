//go:build windows

package workers

import (
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCodexFeaturesOutputSupportsPreferMXC(t *testing.T) {
	if !codexFeaturesOutputSupportsPreferMXC("elevated_windows_sandbox removed false\nprefer_mxc under development false\n") {
		t.Fatal("expected prefer_mxc under development supported")
	}
	if codexFeaturesOutputSupportsPreferMXC("prefer_mxc removed false\n") {
		t.Fatal("removed prefer_mxc must not be treated as supported")
	}
	if codexFeaturesOutputSupportsPreferMXC("something_else stable true\n") {
		t.Fatal("absent prefer_mxc must return false")
	}
}

func TestCodexSandboxArgsForFeaturesIncludesUnelevatedFallback(t *testing.T) {
	withMXC := codexSandboxArgsForFeatures("prefer_mxc under development false\n")
	wantMXC := []string{"--enable", "prefer_mxc", "-c", `windows.sandbox="unelevated"`}
	if !slices.Equal(withMXC, wantMXC) {
		t.Fatalf("got %v, want %v", withMXC, wantMXC)
	}

	withoutMXC := codexSandboxArgsForFeatures("prefer_mxc removed false\n")
	wantFallback := []string{"-c", `windows.sandbox="unelevated"`}
	if !slices.Equal(withoutMXC, wantFallback) {
		t.Fatalf("got %v, want %v", withoutMXC, wantFallback)
	}

	if got := codexWindowsSandboxArgsForMode(harnesses.AccessWorkspaceWrite, `C:\nonexistent\codex.exe`); got != nil {
		t.Fatalf("workspace_write must not inject Windows sandbox overrides, got %v", got)
	}
}
