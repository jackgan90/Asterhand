//go:build windows

package userprocess

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrJobDrainTimeout indicates a Job Object still reported active processes
// when the bounded drain timeout elapsed.
var ErrJobDrainTimeout = errors.New("job object did not drain before deadline")

func JobProcessCount(job windows.Handle) (uint32, error) {
	var info struct {
		User, Kernel, PeriodUser, PeriodKernel int64
		Faults, Total, Active, Terminated      uint32
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return info.Active, err
}

// WaitJobDrained polls JobProcessCount until job has zero active processes or
// ctx is done. If pollInterval <= 0, 20ms is used.
func WaitJobDrained(ctx context.Context, job windows.Handle, pollInterval time.Duration) error {
	if job == 0 {
		return nil
	}
	if pollInterval <= 0 {
		pollInterval = 20 * time.Millisecond
	}
	count, err := JobProcessCount(job)
	if err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		count, err = JobProcessCount(job)
		if err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
	}
}

// TerminateAndWaitJob terminates all processes in job with exitCode and waits
// up to timeout for JobProcessCount(job) to reach zero.
//
// If TerminateJobObject returns an error, TerminateAndWaitJob still queries
// JobProcessCount and treats an already-empty job as drained. When timeout <= 0
// it issues TerminateJobObject (with the same empty-job check on error) without
// waiting.
func TerminateAndWaitJob(job windows.Handle, exitCode uint32, timeout, pollInterval time.Duration) error {
	if job == 0 {
		return nil
	}
	if err := windows.TerminateJobObject(job, exitCode); err != nil {
		if active, qErr := JobProcessCount(job); qErr == nil && active == 0 {
			return nil
		}
		return err
	}
	if timeout <= 0 {
		return nil
	}
	if pollInterval <= 0 {
		pollInterval = 15 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := WaitJobDrained(ctx, job, pollInterval); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrJobDrainTimeout
		}
		return err
	}
	return nil
}

// JobStopped checks a durable, unpredictable job-object identity. It never
// infers process identity from a recycled PID and never terminates a process.
func JobStopped(name string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	raw, _, callErr := windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW").Call(4, 0, uintptr(unsafe.Pointer(ptr)))
	job := windows.Handle(raw)
	if job == 0 {
		if callErr == windows.ERROR_FILE_NOT_FOUND {
			return true, nil
		}
		return false, callErr
	}
	defer windows.CloseHandle(job)
	count, err := JobProcessCount(job)
	return count == 0, err
}
