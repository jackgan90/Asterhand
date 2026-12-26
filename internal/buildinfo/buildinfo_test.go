package buildinfo

import (
	"strings"
	"testing"
)

func TestBuildInfoDefaults(t *testing.T) {
	if strings.TrimSpace(Version) == "" {
		t.Fatal("Version must not be empty")
	}
	if SourceDigest != "development" {
		t.Fatalf("default SourceDigest = %q, want %q", SourceDigest, "development")
	}
}
