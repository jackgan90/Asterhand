//go:build !windows

package workers

func codexWindowsSandboxArgsForMode(_, _ string) []string { return nil }
