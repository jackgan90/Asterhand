//go:build windows

package executor

import (
	"os/exec"
	"sync"
	"syscall"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"golang.org/x/sys/windows"
)

// The prompt is written only after the child belongs to a kill-on-close job.
// Descendants therefore share the lifetime of this task and of the owning service.
func startManaged(cmd *exec.Cmd) (func(), error) {
	job, err := userprocess.NewKillOnCloseJob("", 0)
	if err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err = cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = userprocess.TerminateAndWaitJob(job, 1, 0, 0)
			windows.CloseHandle(job)
		})
	}, nil
}
