//go:build windows

package workers

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"golang.org/x/sys/windows"
)

const jobObjectBasicAccountingInformation int32 = 1

type jobObjectBasicAccountingInfo struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

func queryJobActiveProcesses(job windows.Handle) (uint32, error) {
	var info jobObjectBasicAccountingInfo
	err := windows.QueryInformationJobObject(
		job,
		jobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	)
	if err != nil {
		return 0, err
	}
	return info.ActiveProcesses, nil
}

type managedProc struct {
	mu          sync.Mutex
	job         windows.Handle
	process     windows.Handle
	stdin       *os.File
	stdout      *os.File
	stderr      *os.File
	done        chan struct{}
	exitCode    uint32
	exitKnown   bool
	stdinClosed bool
	ioClosed    bool
	killOnce    sync.Once
	killErr     error
}

const (
	windowsMaxCommandLineUTF16 = 32767 // CreateProcessW hard limit including trailing NUL
	windowsMaxCmdExeLineUTF16  = 8191  // cmd.exe command-line limit for .cmd/.bat wrappers
)

func validateWindowsCommandLine(executable, cmdLine string) error {
	utf16Units := len(utf16.Encode([]rune(cmdLine))) + 1 // include trailing NUL
	ext := strings.ToLower(filepath.Ext(executable))
	if (ext == ".cmd" || ext == ".bat") && utf16Units > windowsMaxCmdExeLineUTF16 {
		return fmt.Errorf("command line exceeds Windows cmd.exe limit (%d > %d UTF-16 code units); pass long instructions via file or shorten arguments", utf16Units, windowsMaxCmdExeLineUTF16)
	}
	if utf16Units > windowsMaxCommandLineUTF16 {
		return fmt.Errorf("command line exceeds Windows CreateProcessW limit (%d > %d UTF-16 code units); pass long instructions via file or shorten arguments", utf16Units, windowsMaxCommandLineUTF16)
	}
	return nil
}

func spawnManagedProcess(executable string, args []string, workdir string, env []string) (*managedProc, error) {
	return spawnManagedProcessWithAdmit(executable, args, workdir, env, nil)
}

func spawnManagedProcessWithAdmit(
	executable string,
	args []string,
	workdir string,
	env []string,
	admit func(proc workerProcess, resume func() error) error,
) (*managedProc, error) {
	spawnExe, cmdLine := buildWindowsCommandLine(executable, args)
	if err := validateWindowsCommandLine(executable, cmdLine); err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}

	token, err := userprocess.OrdinaryToken()
	if err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	if token != 0 {
		defer token.Close()
	}

	jobName := `Local\Asterhand.Worker.` + model.ID()
	job, err := userprocess.NewKillOnCloseJob(jobName, 0)
	if err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}

	mp := &managedProc{
		job:    job,
		stdin:  inW,
		stdout: outR,
		stderr: errR,
		done:   make(chan struct{}),
	}

	var resumed atomic.Bool
	res, err := userprocess.SpawnAttachedJob(userprocess.SpawnConfig{
		Job:         job,
		Token:       token,
		Executable:  spawnExe,
		CommandLine: cmdLine,
		WorkingDir:  workdir,
		Environment: env,
		Stdin:       windows.Handle(inR.Fd()),
		Stdout:      windows.Handle(outW.Fd()),
		Stderr:      windows.Handle(errW.Fd()),
		AfterSuspended: func(proc windows.Handle) error {
			mp.mu.Lock()
			mp.process = proc
			mp.mu.Unlock()
			return nil
		},
		AdmitResume: func(resume func() error) error {
			wrappedResume := func() error {
				if rErr := resume(); rErr != nil {
					return rErr
				}
				resumed.Store(true)
				return nil
			}
			if admit != nil {
				return admit(mp, wrappedResume)
			}
			return wrappedResume()
		},
	})
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		if stopErr := mp.closeOnSpawnFailure(res.Process, resumed.Load()); stopErr != nil {
			return nil, errors.Join(err, stopErr)
		}
		return nil, err
	}

	go func() {
		status, err := windows.WaitForSingleObject(res.Process, windows.INFINITE)
		if err == nil && status == windows.WAIT_OBJECT_0 {
			mp.exitKnown = windows.GetExitCodeProcess(res.Process, &mp.exitCode) == nil
		}
		_ = windows.CloseHandle(res.Process)
		close(mp.done)
	}()
	return mp, nil
}

func (p *managedProc) closeOnSpawnFailure(procHandle windows.Handle, wasResumed bool) error {
	p.mu.Lock()
	job := p.job
	p.job = 0
	if procHandle == 0 {
		procHandle = p.process
	}
	p.process = 0
	closeStdin := !p.stdinClosed && p.stdin != nil
	p.stdinClosed = true
	p.mu.Unlock()

	if closeStdin {
		_ = p.stdin.Close()
	}

	var stopErr error
	deadline := time.Now().Add(2 * time.Second)
	if job != 0 {
		jobConfirmed := true
		if tErr := windows.TerminateJobObject(job, 1); tErr != nil {
			if active, qErr := queryJobActiveProcesses(job); qErr != nil || active != 0 {
				jobConfirmed = false
				if wasResumed {
					stopErr = fmt.Errorf("%w: terminate worker process tree failed: %v", ErrProcessStopUnconfirmed, tErr)
				}
			}
		} else if wasResumed && !waitJobEmpty(job, deadline) {
			jobConfirmed = false
			stopErr = ErrProcessStopUnconfirmed
		}
		_ = jobConfirmed
		_ = windows.CloseHandle(job)
	}
	if procHandle != 0 {
		if wasResumed && stopErr == nil {
			remMs := uint32(250)
			if rem := time.Until(deadline); rem > 0 {
				remMs = uint32(rem / time.Millisecond)
			}
			st, wErr := windows.WaitForSingleObject(procHandle, remMs)
			if wErr != nil || st != windows.WAIT_OBJECT_0 {
				stopErr = ErrProcessStopUnconfirmed
			}
		}
		_ = windows.CloseHandle(procHandle)
	}
	p.closeOutputPipes()
	return stopErr
}

func (p *managedProc) closeOutputPipes() {
	p.mu.Lock()
	closeIO := !p.ioClosed
	p.ioClosed = true
	p.mu.Unlock()
	if closeIO {
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if p.stderr != nil {
			_ = p.stderr.Close()
		}
	}
}

func (p *managedProc) Stdin() io.WriteCloser { return p.stdin }
func (p *managedProc) Stdout() io.ReadCloser { return p.stdout }
func (p *managedProc) Stderr() io.ReadCloser { return p.stderr }
func (p *managedProc) Done() <-chan struct{} { return p.done }

func (p *managedProc) ExitCode() (uint32, bool) {
	select {
	case <-p.done:
		return p.exitCode, p.exitKnown
	default:
		return 0, false
	}
}

func (p *managedProc) Kill() error {
	p.killOnce.Do(func() {
		p.killErr = p.killOnceImpl()
	})
	return p.killErr
}

func (p *managedProc) killOnceImpl() error {
	p.mu.Lock()
	job := p.job
	p.job = 0
	closeStdin := !p.stdinClosed && p.stdin != nil
	p.stdinClosed = true
	p.mu.Unlock()

	if closeStdin {
		_ = p.stdin.Close()
	}

	deadline := time.Now().Add(2 * time.Second)
	var termErr error
	jobConfirmed := true
	if job != 0 {
		if err := windows.TerminateJobObject(job, 1); err != nil {
			termErr = err
			// Independently verify whether the job is actually empty. If we
			// cannot confirm ActiveProcesses == 0, do NOT trust root-process
			// exit alone because descendant processes may still be alive.
			if active, qErr := queryJobActiveProcesses(job); qErr == nil && active == 0 {
				jobConfirmed = true
			} else {
				jobConfirmed = false
			}
		} else {
			jobConfirmed = waitJobEmpty(job, deadline)
		}
		_ = windows.CloseHandle(job)
	}

	rootExited := true
	if p.done != nil {
		rem := time.Until(deadline)
		if rem <= 0 {
			select {
			case <-p.done:
				rootExited = true
			default:
				rootExited = false
			}
		} else {
			select {
			case <-p.done:
				rootExited = true
			case <-time.After(rem):
				rootExited = false
			}
		}
	}

	// Always close stdout/stderr pipes after the bounded stop wait so any pipe
	// reader goroutines unblock even when a descendant refused to exit.
	p.closeOutputPipes()
	if rootExited && jobConfirmed {
		return nil
	}
	if termErr != nil {
		return fmt.Errorf("%w: terminate worker process tree failed: %v", ErrProcessStopUnconfirmed, termErr)
	}
	return ErrProcessStopUnconfirmed
}

func waitJobEmpty(job windows.Handle, deadline time.Time) bool {
	for {
		active, err := queryJobActiveProcesses(job)
		if err != nil {
			return false
		}
		if active == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func buildWindowsCommandLine(executable string, args []string) (string, string) {
	ext := strings.ToLower(filepath.Ext(executable))
	if ext == ".cmd" || ext == ".bat" {
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = `C:\Windows\System32\cmd.exe`
		}
		var b strings.Builder
		b.WriteString(quoteWinArg(comspec))
		b.WriteString(` /d /s /c "`)
		b.WriteString(quoteWinArg(executable))
		for _, a := range args {
			b.WriteByte(' ')
			b.WriteString(quoteWinArg(a))
		}
		b.WriteByte('"')
		return comspec, b.String()
	}
	var b strings.Builder
	b.WriteString(quoteWinArg(executable))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(quoteWinArg(a))
	}
	return executable, b.String()
}

func quoteWinArg(s string) string {
	return windows.EscapeArg(s)
}

func sanitizedWorkerEnv() []string {
	return sanitizedWorkerEnvWith(nil)
}

func sanitizedWorkerEnvWith(overrides map[string]string) []string {
	upperOverrides := map[string]string{}
	for k, v := range overrides {
		upperOverrides[strings.ToUpper(k)] = k + "=" + v
	}
	out := []string{}
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "ASTERHAND_") {
			continue
		}
		if eq := strings.IndexByte(upper, '='); eq > 0 {
			if _, skip := upperOverrides[upper[:eq]]; skip {
				continue
			}
		}
		out = append(out, kv)
	}
	out = append(out, "ASTERHAND_MANAGED_WORKER=1")
	for _, kv := range upperOverrides {
		out = append(out, kv)
	}
	return out
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

func fmtProcessErr(msg string, err error) error {
	return fmt.Errorf("%s: %w", msg, err)
}
