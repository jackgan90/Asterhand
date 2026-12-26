//go:build windows

package userprocess

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestJobDrainZeroAndEmptyHandle(t *testing.T) {
	if err := TerminateAndWaitJob(0, 1, time.Second, 10*time.Millisecond); err != nil {
		t.Fatalf("TerminateAndWaitJob(0) = %v, want nil", err)
	}
	if err := WaitJobDrained(context.Background(), 0, 10*time.Millisecond); err != nil {
		t.Fatalf("WaitJobDrained(0) = %v, want nil", err)
	}

	job, err := NewKillOnCloseJob("", 0)
	if err != nil {
		t.Fatalf("NewKillOnCloseJob: %v", err)
	}
	defer windows.CloseHandle(job)

	if err := WaitJobDrained(context.Background(), job, 10*time.Millisecond); err != nil {
		t.Fatalf("WaitJobDrained(empty job) = %v, want nil", err)
	}
	if err := TerminateAndWaitJob(job, 1, time.Second, 10*time.Millisecond); err != nil {
		t.Fatalf("TerminateAndWaitJob(empty job) = %v, want nil", err)
	}
}

func TestJobDrainHelperSleep(t *testing.T) {
	if os.Getenv("ASTERHAND_USERPROCESS_SLEEP") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

func TestTerminateAndWaitJobDrainsLiveChild(t *testing.T) {
	job, err := NewKillOnCloseJob("", 0)
	if err != nil {
		t.Fatalf("NewKillOnCloseJob: %v", err)
	}
	defer windows.CloseHandle(job)

	cmd := exec.Command(os.Args[0], "-test.run=^TestJobDrainHelperSleep$")
	cmd.Env = append(os.Environ(), "ASTERHAND_USERPROCESS_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess: %v", err)
	}
	assignErr := windows.AssignProcessToJobObject(job, proc)
	_ = windows.CloseHandle(proc)
	if assignErr != nil {
		t.Fatalf("AssignProcessToJobObject: %v", assignErr)
	}

	// WaitJobDrained with an already-cancelled context must fail while child lives.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitJobDrained(canceled, job, 10*time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitJobDrained(canceled) = %v, want context.Canceled", err)
	}

	if err := TerminateAndWaitJob(job, 1, 3*time.Second, 15*time.Millisecond); err != nil {
		t.Fatalf("TerminateAndWaitJob: %v", err)
	}
	active, err := JobProcessCount(job)
	if err != nil || active != 0 {
		t.Fatalf("JobProcessCount after drain = %d, err=%v; want 0, nil", active, err)
	}
	_ = cmd.Wait()
}
