//go:build !windows

package devtool

import "errors"

// ProbeCurrentJob returns a non-Job default on non-Windows hosts.
func ProbeCurrentJob(pid int) JobProbeResult {
	return ProbeJob(0, pid)
}

// ProbeJob returns a non-Job default on non-Windows hosts.
func ProbeJob(_ int, checkPID int) JobProbeResult {
	return JobProbeResult{
		PIDInCurrentJob: CheckProcessInCurrentJob(checkPID),
	}
}

// CheckProcessInCurrentJob returns "not_in_job" on non-Windows hosts.
func CheckProcessInCurrentJob(int) string {
	return "not_in_job"
}

func isDesktopInstallEntry(int) bool { return false }

// ProbeDesktopShell reports false on non-Windows hosts.
func ProbeDesktopShell() bool {
	return false
}

// ShellExecuteViaExplorer is unsupported on non-Windows hosts.
func ShellExecuteViaExplorer(string, string, string) error {
	return errors.New("Windows Explorer detached launch is only supported on Windows.")
}

// InspectProcess is unsupported on non-Windows hosts.
func InspectProcess(int) (ProcessInfo, error) {
	return ProcessInfo{}, errors.New("Windows process inspection is only supported on Windows.")
}

// LaunchStillRunning returns false on non-Windows hosts.
func LaunchStillRunning(int, int64, string) (bool, error) {
	return false, nil
}
