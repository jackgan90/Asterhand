//go:build windows

package management

import (
	"os"
	"path/filepath"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

type platformLauncher struct{ directory string }

type windowsHost struct {
	input, output *os.File
	job           windows.Handle
	child         userprocess.SpawnResult
}

func (l platformLauncher) Launch() (Host, error) {
	if err := webviewhost.CheckInteractiveSession(); err != nil {
		return nil, i18n.Wrap("err.management.unavailable", nil, err)
	}
	if l.directory == "" {
		path, err := os.Executable()
		if err != nil {
			return nil, err
		}
		l.directory = filepath.Dir(path)
	}
	guard, err := bundleverify.VerifyManagementHost(l.directory, buildinfo.Version, buildinfo.SourceDigest)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	token, err := userprocess.OrdinaryToken()
	if err != nil {
		return nil, err
	}
	if token != 0 {
		defer token.Close()
	}

	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	output, status, err := os.Pipe()
	if err != nil {
		write.Close()
		return nil, err
	}
	defer status.Close()
	p := &windowsHost{input: write, output: output}
	p.job, err = userprocess.NewKillOnCloseJob("", 0)
	if err == nil {
		err = p.spawn(guard.Name(), token, read, status)
	}
	if err != nil {
		p.release()
		return nil, i18n.Wrap("err.management.unavailable", nil, err)
	}
	return p, nil
}

func (p *windowsHost) spawn(path string, token windows.Token, read, status *os.File) error {
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer sink.Close()
	p.child, err = userprocess.SpawnAttachedJob(userprocess.SpawnConfig{
		Job: p.job, Token: token, Executable: path, CommandLine: windows.ComposeCommandLine([]string{path}),
		WorkingDir: filepath.Dir(path), Environment: hostEnvironment(),
		Stdin: windows.Handle(read.Fd()), Stdout: windows.Handle(status.Fd()), Stderr: windows.Handle(sink.Fd()),
		AfterSuspended: func(process windows.Handle) error {
			var actual windows.Token
			if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &actual); err != nil {
				return err
			}
			defer actual.Close()
			return userprocess.VerifyToken(actual)
		},
	})
	return err
}

// In particular never inherit node secrets, path overrides or WEBVIEW2_*.
func hostEnvironment() []string {
	env := []string{"PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")}
	for _, key := range []string{"SystemRoot", "WINDIR", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "COMSPEC"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func (p *windowsHost) Read(b []byte) (int, error)  { return p.output.Read(b) }
func (p *windowsHost) Write(b []byte) (int, error) { return p.input.Write(b) }
func (p *windowsHost) GrantForeground() {
	webviewhost.User32DLL.NewProc("AllowSetForegroundWindow").Call(uintptr(p.child.PID))
}

func (p *windowsHost) release() {
	if p.job != 0 {
		windows.CloseHandle(p.job)
	}
	if p.child.Process != 0 {
		windows.CloseHandle(p.child.Process)
	}
	p.input.Close()
	p.output.Close()
}

// Wait for BrowserProcessExited and the host's normal exit before reaping
// remaining job members. Never reuse a profile while this job is draining.
func (p *windowsHost) Close() error {
	defer p.release()
	result, err := windows.WaitForSingleObject(p.child.Process, 12000)
	if stopErr := userprocess.TerminateAndWaitJob(p.job, 1, 5*time.Second, 0); stopErr != nil {
		return stopErr
	}
	if err != nil || result != windows.WAIT_OBJECT_0 {
		return i18n.Err("err.management.shutdown")
	}
	var code uint32
	if windows.GetExitCodeProcess(p.child.Process, &code) != nil || code != 0 {
		return i18n.Err("err.management.shutdown")
	}
	return nil
}
