//go:build windows

package devtool

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestJobProbeChildHelper(t *testing.T) {
	mode := os.Getenv("ASTERHAND_DEV_JOB_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "parent":
		// Wait until test coordinator assigns this process into the 0x3000 Job.
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			os.Exit(3)
		}
		grand := exec.Command(exe, "-test.run=^TestJobProbeChildHelper$")
		grand.Env = append(os.Environ(),
			"ASTERHAND_DEV_JOB_HELPER_MODE=grandchild",
			"ASTERHAND_DEV_JOB_TARGET_PID="+strconv.Itoa(os.Getpid()),
		)
		out, err := grand.Output()
		if err != nil {
			fmt.Fprintf(os.Stderr, "grandchild failed: %v\n", err)
			os.Exit(4)
		}
		_, _ = os.Stdout.Write(out)
		os.Exit(0)
	case "grandchild":
		targetPID, err := strconv.Atoi(os.Getenv("ASTERHAND_DEV_JOB_TARGET_PID"))
		if err != nil || targetPID <= 0 {
			os.Exit(5)
		}
		probe := ProbeJob(targetPID, 0)
		encoded, err := json.Marshal(probe)
		if err != nil {
			os.Exit(6)
		}
		fmt.Println("PROBE_JSON:" + string(encoded))
		os.Exit(0)
	}
}

func TestWindowsJobProbeProcessInspectionAndJunctionTarget(t *testing.T) {
	if got := CheckProcessInCurrentJob(0); got != "not_in_job" {
		t.Fatalf("CheckProcessInCurrentJob(0) = %q, want not_in_job", got)
	}
	probe := ProbeCurrentJob(0)
	if probe.PIDInCurrentJob != "not_in_job" {
		t.Fatalf("ProbeCurrentJob(0).PIDInCurrentJob = %q, want not_in_job", probe.PIDInCurrentJob)
	}
	if probe.KillOnCloseRisk != probe.InJob {
		t.Fatalf("KillOnCloseRisk (%v) must equal InJob (%v)", probe.KillOnCloseRisk, probe.InJob)
	}

	// ProbeDesktopShell must run safely without spawning any process or panicking.
	_ = ProbeDesktopShell()

	// InspectProcess + LaunchStillRunning on current test process.
	pid := os.Getpid()
	info, err := InspectProcess(pid)
	if err != nil || !info.Running || info.Created <= 0 || info.Executable == "" {
		t.Fatalf("InspectProcess(self) failed: info=%+v err=%v", info, err)
	}
	still, err := LaunchStillRunning(pid, info.Created, info.Executable)
	if err != nil || !still {
		t.Fatalf("LaunchStillRunning(self) = %v, err=%v", still, err)
	}
	wrongTime, err := LaunchStillRunning(pid, info.Created+1, info.Executable)
	if err != nil || wrongTime {
		t.Fatalf("LaunchStillRunning(wrong created) = %v, err=%v", wrongTime, err)
	}
	wrongExe, err := LaunchStillRunning(pid, info.Created, `C:\nonexistent\other.exe`)
	if err != nil || wrongExe {
		t.Fatalf("LaunchStillRunning(wrong exe) = %v, err=%v", wrongExe, err)
	}

	// Junction installDir must be rejected by VerifyDetachedLauncherTarget.
	tmp := t.TempDir()
	realInstall := filepath.Join(tmp, "real-install")
	writeTestFile(t, filepath.Join(realInstall, "AsterhandLauncher.exe"), "stub")
	juncInstall := filepath.Join(tmp, "junc-install")
	createJunction(t, juncInstall, realInstall)

	if _, err := VerifyDetachedLauncherTarget(juncInstall, filepath.Join(juncInstall, "AsterhandLauncher.exe"), "--quiet"); err == nil || !strings.Contains(err.Error(), "reparse-point installation directory") {
		t.Fatalf("expected junction installDir rejection, got %v", err)
	}
}

func TestDesktopEntryProof(t *testing.T) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	winDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	const shellPID, cmdPID, callerPID = 100, 101, 102
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"shared desktop", true}, {"kill on close", false}, {"unknown limits", false},
		{"other caller job", false}, {"other cmd job", false}, {"no shell", false},
		{"nested agent", false}, {"reused shell PID", false}, {"reused cmd PID", false},
		{"other cmd image", false}, {"other shell image", false}, {"other caller", false},
		{"unreadable parent", false}, {"exited parent", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := JobProbeResult{InJob: true, QueryOK: true, LimitFlags: 0x1800, PIDInCurrentJob: "in_current_job"}
			parents := map[int]int{callerPID: cmdPID, cmdPID: shellPID}
			caller := ProcessInfo{Running: true, Created: 3, Executable: `C:\PS\pwsh.exe`}
			cmd := ProcessInfo{Running: true, Created: 2, Executable: filepath.Join(systemDir, "cmd.exe")}
			shell := ProcessInfo{Running: true, Created: 1, Executable: filepath.Join(winDir, "explorer.exe")}
			desktop := shellPID
			switch tc.name {
			case "kill on close":
				job.KillOnClose = true
				job.LimitFlags |= windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
			case "unknown limits":
				job.QueryOK = false
			case "other caller job":
				job.PIDInCurrentJob = "not_in_innermost_job"
			case "no shell":
				desktop = 0
			case "nested agent":
				parents[cmdPID] = 900
				job.LimitFlags = 0
			case "reused shell PID":
				shell.Created = 4
			case "reused cmd PID":
				cmd.Created = 4
			case "other cmd image":
				cmd.Executable = `D:\Other\cmd.exe`
			case "other shell image":
				shell.Executable = `D:\Other\explorer.exe`
			case "other caller":
				caller.Executable = `D:\Other\agent.exe`
			case "exited parent":
				cmd.Running = false
			}
			procs := map[int]ProcessInfo{callerPID: caller, cmdPID: cmd, shellPID: shell}
			inspect := func(pid int, parent *int) (ProcessInfo, error) {
				if tc.name == "unreadable parent" && pid == cmdPID {
					return ProcessInfo{}, windows.ERROR_ACCESS_DENIED
				}
				if parent != nil {
					*parent = parents[pid]
				}
				return procs[pid], nil
			}
			check := func(pid int) string {
				if pid == cmdPID && tc.name != "other cmd job" {
					return "in_current_job"
				}
				return "not_in_innermost_job"
			}
			if got := matchesDesktopEntry(callerPID, desktop, job, inspect, check); got != tc.want {
				t.Fatalf("matchesDesktopEntry = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWindowsJobProbeTargetPIDWithSilentBreakawayJob(t *testing.T) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatalf("CreateJobObject failed: %v", err)
	}
	defer windows.CloseHandle(job)

	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
	); err != nil {
		t.Fatalf("SetInformationJobObject(0x3000) failed: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestJobProbeChildHelper$")
	cmd.Env = append(os.Environ(), "ASTERHAND_DEV_JOB_HELPER_MODE=parent")
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stdoutBuf strings.Builder
	cmd.Stdout = &stdoutBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child helper failed: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	childPID := cmd.Process.Pid
	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(childPID))
	if err != nil {
		t.Fatalf("OpenProcess(child) failed: %v", err)
	}
	assignErr := windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if assignErr != nil {
		t.Fatalf("AssignProcessToJobObject(0x3000) failed: %v", assignErr)
	}

	// Probe from outside the 0x3000 Job using targetPID=childPID.
	directProbe := ProbeJob(childPID, 0)
	if !directProbe.InJob || !directProbe.KillOnCloseRisk {
		t.Fatalf("ProbeJob(jobChildPID) from outside failed to detect Job: %+v", directProbe)
	}

	// Also verify StartInstalledNode detached verification with real 0x3000 Job CallerPID + broken-away SelfInJob=false reports query_unavailable + warning.
	fx := newTestNodeFixture(t)
	startRes, startErr := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		CallerPID:            childPID,
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn:     func(string, string, string) error { return nil },
		ProbeRunningFn:       fx.probeOK,
		SelfInJobFn:          func() bool { return false },
	})
	if startErr != nil || !startRes.Started || startRes.JobCheck != "query_unavailable" || !strings.Contains(startRes.Warning, "unavailable") {
		t.Fatalf("StartInstalledNode with real 0x3000 CallerPID expected query_unavailable + warning: res=%+v err=%v", startRes, startErr)
	}

	// Release child so it spawns grandchild (which silently breaks away from the 0x3000 Job)
	// and verify the broken-away grandchild still detects parent's Job via ProbeJob(parentPID, 0).
	if _, err := stdinPipe.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	_ = stdinPipe.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child helper failed: %v\nstdout: %s", err, stdoutBuf.String())
	}

	var grandProbe JobProbeResult
	foundJSON := false
	for _, line := range strings.Split(stdoutBuf.String(), "\n") {
		if raw, ok := strings.CutPrefix(strings.TrimSpace(line), "PROBE_JSON:"); ok {
			if err := json.Unmarshal([]byte(raw), &grandProbe); err != nil {
				t.Fatalf("unmarshal grandchild probe JSON %q: %v", raw, err)
			}
			foundJSON = true
			break
		}
	}
	if !foundJSON {
		t.Fatalf("missing PROBE_JSON from grandchild, stdout=%q", stdoutBuf.String())
	}
	if !grandProbe.InJob || !grandProbe.KillOnCloseRisk {
		t.Fatalf("broken-away grandchild ProbeJob(parentPID) missed 0x3000 caller Job: %+v", grandProbe)
	}
}
