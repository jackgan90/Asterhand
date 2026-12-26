//go:build windows

package recording

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// StartRecorder verifies and launches the sibling AsterhandRecorder.exe worker.
func StartRecorder(ctx context.Context, plan Plan, path string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, string) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, nil, "unavailable"
	}
	guard, err := bundleverify.VerifyRecorder(filepath.Dir(exe), buildinfo.Version, buildinfo.SourceDigest)
	if err != nil {
		return nil, nil, nil, "unavailable"
	}
	defer guard.Close()
	cmd := exec.CommandContext(ctx, guard.Name(), plan.Args(path)...)
	cmd.Dir = filepath.Dir(guard.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, "unavailable"
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, nil, nil, "unavailable"
	}
	if cmd.Start() != nil {
		stdin.Close()
		stdout.Close()
		return nil, nil, nil, "unavailable"
	}
	return cmd, stdin, stdout, ""
}

type Update struct {
	State, Code string
	Result      Result
}

func (r *Session) Run(s *webviewhost.Surface, host Host, home, previewOrigin string) {
	ctx := r.ctx
	publish := func(u Update) {
		if ctx.Err() != nil {
			return
		}
		if err := s.Dispatch(ctx, func() {
			if !s.Closing() && host.ActiveSession() == r && ctx.Err() == nil && host.Active() {
				r.ApplyUpdate(s, host, u)
			}
		}); err != nil && ctx.Err() == nil {
			r.cancel()
			s.NotifyFailure(err)
		}
	}
	fail := func(code string) { publish(Update{State: "error", Code: code}) }
	root := filepath.Join(home, CacheDir)
	if os.MkdirAll(root, 0700) != nil || !PlainDirectory(root) {
		fail("write")
		return
	}
	dir, err := os.MkdirTemp(root, "take-")
	if err != nil {
		fail("write")
		return
	}
	path := filepath.Join(dir, "recording."+r.plan.Format)
	defer RemoveRecording(path)
	if LowSpace(dir) {
		fail("write")
		return
	}
	child, kill := context.WithCancel(ctx)
	defer kill()
	cmd, in, out, code := StartRecorder(child, r.plan, path)
	if code != "" {
		fail(code)
		return
	}
	var warning string
	space := func() bool {
		if LowSpace(dir) {
			warning = "space"
			return true
		}
		return false
	}
	elapsed, code := ControlRecorder(child, r.plan.Limit(), r.commands, in, out, publish, space)
	in.Close()
	if code != "" {
		kill()
	}
	timeout := time.AfterFunc(5*time.Second, kill)
	err = cmd.Wait()
	timeout.Stop()
	kill()
	if ctx.Err() != nil {
		return
	}
	if code != "" {
		fail(code)
		return
	}
	if err != nil {
		fail("internal")
		return
	}
	source, size, err := OpenSource(home, filepath.Base(dir), r.plan.Format)
	if err != nil {
		fail("write")
		return
	}
	defer source.Close()
	result := Result{
		Path: path, Format: r.plan.Format, Size: size, Elapsed: elapsed,
		URL: previewOrigin + "/preview-" + model.ID() + "." + r.plan.Format,
	}
	publish(Update{State: "preview", Result: result, Code: warning})
	<-ctx.Done()
}

func LowSpace(dir string) bool {
	path, err := windows.UTF16PtrFromString(dir)
	var free uint64
	return err == nil && windows.GetDiskFreeSpaceEx(path, &free, nil, nil) == nil && free < 256<<20
}

// RemoveRecording deletes only the exact take file and its parent directory.
func RemoveRecording(path string) {
	for attempt := 0; attempt < 60; attempt++ {
		dir := filepath.Dir(path)
		if !PlainDirectory(filepath.Dir(dir)) || !PlainDirectory(dir) {
			return
		}
		if err := os.Remove(path); err == nil || os.IsNotExist(err) {
			_ = os.Remove(filepath.Dir(path))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func readRecorder(ctx context.Context, out io.Reader) <-chan string {
	lines := make(chan string, 8)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 256), 512)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

// ControlRecorder drives the worker command/status pipe with health and limit timers.
func ControlRecorder(ctx context.Context, limit time.Duration, commands <-chan string, in io.Writer, out io.Reader, publish func(Update), lowSpace func() bool) (int64, string) {
	lines := readRecorder(ctx, out)
	health := time.NewTicker(time.Second)
	defer health.Stop()
	lastUpdate := time.Now()
	phase := "starting"
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	var started time.Time
	var active time.Duration
	var elapsed int64
	for {
		var action string
		select {
		case <-ctx.Done():
			return 0, "cancel"
		case <-health.C:
			if phase != "recording" {
				continue
			}
			if time.Since(lastUpdate) > 15*time.Second {
				return 0, "timeout"
			}
			if !lowSpace() {
				continue
			}
			action = "stop"
		case <-timer.C:
			if phase != "recording" {
				return 0, "timeout"
			}
			action = "stop"
		case action = <-commands:
		case msg, ok := <-lines:
			if !ok {
				if phase == "done" {
					return elapsed, ""
				}
				return 0, "internal"
			}
			op, value, _ := strings.Cut(msg, " ")
			switch {
			case op == "error":
				switch value {
				case "invalid", "region", "capture", "encoder", "audio", "write", "device", "internal":
					return 0, value
				}
				return 0, "internal"
			case op == "time":
				if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
					elapsed = n
					lastUpdate = time.Now()
				}
			case op == "ready" && phase == "starting", op == "resumed" && phase == "resuming":
				phase = "recording"
				started = time.Now()
				lastUpdate = started
				timer.Reset(limit - active)
				publish(Update{State: phase})
			case op == "paused" && phase == "pausing":
				phase = "paused"
				active += time.Since(started)
				timer.Stop()
				publish(Update{State: phase})
			case op == "done" && phase == "stopping":
				phase = "done"
				if elapsed == 0 {
					elapsed = active.Milliseconds()
				}
				timer.Reset(5 * time.Second)
			default:
				return 0, "internal"
			}
			continue
		}
		switch {
		case action == "pause" && phase == "recording":
			phase = "pausing"
		case action == "resume" && phase == "paused":
			phase = "resuming"
		case action == "stop" && (phase == "recording" || phase == "paused"):
			if phase == "recording" {
				active += time.Since(started)
			}
			phase = "stopping"
			publish(Update{State: phase})
		default:
			continue
		}
		timer.Reset(30 * time.Second)
		if _, err := io.WriteString(in, action+"\n"); err != nil {
			return 0, "internal"
		}
	}
}
