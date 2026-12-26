//go:build windows

package quickinput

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

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostbundle"
	"golang.org/x/sys/windows"
)

// The worker inherits the ordinary desktop user's token and the host's process
// job. Only the private command/status pipes and the fixed arguments are used.
func startRecorder(ctx context.Context, plan recordingPlan, path string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, string) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, nil, "unavailable"
	}
	guard, err := hostbundle.VerifyRecorder(filepath.Dir(exe), config.Version, config.SourceDigest)
	if err != nil {
		return nil, nil, nil, "unavailable"
	}
	defer guard.Close()
	cmd := exec.CommandContext(ctx, guard.Name(), plan.args(path)...)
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

type recordUpdate struct {
	state, code string
	result      recordingResult
}

func (r *recordingSession) run(s *nativeSurface, home string) {
	ctx := r.ctx
	publish := func(u recordUpdate) {
		if ctx.Err() != nil {
			return
		}
		if err := s.dispatch(ctx, func() {
			if !s.closing && s.capture.record == r && ctx.Err() == nil && !s.capture.closed {
				s.capture.applyRecording(s, r, u)
			}
		}); err != nil && ctx.Err() == nil {
			r.cancel()
			if s.onFailure != nil {
				s.onFailure(err)
			}
		}
	}
	fail := func(code string) { publish(recordUpdate{state: "error", code: code}) }
	root := filepath.Join(home, recordingCache)
	if os.MkdirAll(root, 0700) != nil || !plainRecordingDirectory(root) {
		fail("write")
		return
	}
	dir, err := os.MkdirTemp(root, "take-")
	if err != nil {
		fail("write")
		return
	}
	path := filepath.Join(dir, "recording."+r.plan.format)
	defer removeRecording(path)
	if lowRecordingSpace(dir) {
		fail("write")
		return
	}
	child, kill := context.WithCancel(ctx)
	defer kill()
	cmd, in, out, code := startRecorder(child, r.plan, path)
	if code != "" {
		fail(code)
		return
	}
	var warning string
	space := func() bool {
		if lowRecordingSpace(dir) {
			warning = "space"
			return true
		}
		return false
	}
	elapsed, code := controlRecorder(child, r.plan.limit(), r.commands, in, out, publish, space)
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
	source, size, err := openRecordingSource(home, filepath.Base(dir), r.plan.format)
	if err != nil {
		fail("write")
		return
	}
	defer source.Close()
	result := recordingResult{path: path, format: r.plan.format, size: size, elapsed: elapsed,
		url: captureOrigin + "/preview-" + model.ID() + "." + r.plan.format}
	publish(recordUpdate{state: "preview", result: result, code: warning})
	<-ctx.Done()
}

func lowRecordingSpace(dir string) bool {
	path, err := windows.UTF16PtrFromString(dir)
	var free uint64
	return err == nil && windows.GetDiskFreeSpaceEx(path, &free, nil, nil) == nil && free < 256<<20
}

// A decoder may briefly retain the file during navigation. Never recursively
// remove the cache: each take owns only its one exact path.
func removeRecording(path string) {
	for attempt := 0; attempt < 60; attempt++ {
		dir := filepath.Dir(path)
		if !plainRecordingDirectory(filepath.Dir(dir)) || !plainRecordingDirectory(dir) {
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

// Worker acknowledgements, not clicks, determine the recording clock. A stuck
// handshake or stop must never leave an invisible capture running.
func controlRecorder(ctx context.Context, limit time.Duration, commands <-chan string, in io.Writer, out io.Reader, publish func(recordUpdate), lowSpace func() bool) (int64, string) {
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
				publish(recordUpdate{state: phase})
			case op == "paused" && phase == "pausing":
				phase = "paused"
				active += time.Since(started)
				timer.Stop()
				publish(recordUpdate{state: phase})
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
			publish(recordUpdate{state: phase})
		default:
			continue
		}
		timer.Reset(30 * time.Second)
		if _, err := io.WriteString(in, action+"\n"); err != nil {
			return 0, "internal"
		}
	}
}
