//go:build !windows

package workers

func trustedReadOnlyGitRoot(_, _ string) string { return "" }
