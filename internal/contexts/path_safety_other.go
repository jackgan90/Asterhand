//go:build !windows

package contexts

import (
	"context"
	"io"
)

type fileIdentity struct{}

func (a fileIdentity) sameFile(b fileIdentity) bool { return true }

type pinnedReadFile struct{}

func (p *pinnedReadFile) Close()                        {}
func (p *pinnedReadFile) Reader() io.Reader             { return nil }
func (p *pinnedReadFile) EndOffset() int64              { return 0 }
func (p *pinnedReadFile) Identity() fileIdentity        { return fileIdentity{} }
func (p *pinnedReadFile) SameIdentity(fileIdentity) bool { return true }
func (p *pinnedReadFile) VerifyStable() error {
	return fail("unsupported_context_source", "Context source extraction is not yet supported on this platform")
}

func openPinnedReadOnly(_, _ string) (*pinnedReadFile, error) {
	return nil, fail("unsupported_context_source", "Context source extraction is not yet supported on this platform")
}

func readPinnedDirEntries(_ string) ([]pinnedDirEntry, error) {
	return nil, fail("unsupported_context_source", "Context source extraction is not yet supported on this platform")
}

func queryAntigravitySummaryRow(_ context.Context, _, _ string) (string, string, bool, error) {
	return "", "", false, fail("unsupported_context_source", "Context source extraction is not yet supported on this platform")
}

func CleanupStaleMirrorDirs() {}

func platformSupportsContextSource() bool { return false }
