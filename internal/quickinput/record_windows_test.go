//go:build windows

package quickinput

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestRecordRouterKeepsLocalCapture(t *testing.T) {
	peer := func() *remoteSurface {
		return &remoteSurface{process: &pipeHost{}, out: make(chan hostipc.Message, 8), done: make(chan struct{})}
	}
	origin, host := peer(), peer()
	id := "capture-recording"
	r := captureRouter{controller: &Controller{}, host: host, pending: &captureRequest{begin: capturePacket{ID: id, Op: "start"}, origin: origin, hidden: origin}}
	m := capturePacket{ID: id, Op: "recording"}
	if !m.Valid(true) || m.Valid(false) {
		t.Fatal("direction")
	}
	r.fromCapture(m)
	r.fromInput(origin, capturePacket{ID: id, Op: "cancel"})
	r.fromCapture(capturePacket{ID: id, Op: "append", Data: []byte{1}, Total: 1})
	if r.pending == nil || !r.pending.recording || len(host.out) > 0 || len(origin.out) > 0 {
		t.Fatal("chat interfered with local recording")
	}
	r.fromCapture(capturePacket{ID: id, Op: "editing"})
	r.fromInput(origin, capturePacket{ID: id, Op: "cancel"})
	if r.pending != nil || len(host.out) != 1 || len(origin.out) != 2 {
		t.Fatal("normal screenshot behavior not restored")
	}
}

func TestRecordHotkeyRecoversThenStartsNewCapture(t *testing.T) {
	const id = "original-screen"
	recover := capturePacket{Op: "reveal_recording", ID: id}
	if !recover.Valid(false) || recover.Valid(true) {
		t.Fatal("window recovery must be sent by the node only")
	}
	for _, origin := range []string{"screen", "start"} {
		proc := &captureGrantHost{}
		host := &remoteSurface{process: proc, out: make(chan hostipc.Message, 8), done: make(chan struct{})}
		active := &captureRequest{begin: capturePacket{ID: id, Op: origin}}
		router := captureRouter{controller: &Controller{}, host: host, pending: active}
		next := capturePacket{Op: "screen", ID: "hotkey-again"}
		router.begin(nil, next)
		if len(host.out) != 0 {
			t.Fatal("hotkey changed an ordinary screenshot")
		}
		router.fromCapture(capturePacket{ID: id, Op: "recording"})
		router.begin(nil, next)
		if proc.calls != 1 || len(host.out) != 1 || router.pending != active || !active.recording {
			t.Fatal("hotkey replaced or lost the recording")
		}
		if got := (<-host.out).Capture; got.Op != recover.Op || got.ID != id {
			t.Fatalf("wrong recording recovery request: %+v", got)
		}
		router.fromCapture(capturePacket{ID: id, Op: "end"})
		if router.pending != nil {
			t.Fatal("recording still owns screenshot after close")
		}
		router.begin(nil, next)
		if len(host.out) != 1 {
			t.Fatal("next screenshot did not start")
		}
		if got := (<-host.out).Capture; got.Op != next.Op || got.ID != next.ID {
			t.Fatalf("unexpected next capture: %+v", got)
		}
	}
}

func TestRecordVisibleBounds(t *testing.T) {
	work := windowBounds{-1920, -200, 0, 840}
	for _, tc := range []struct{ from, want windowBounds }{
		{windowBounds{-2630, 50, -1810, 634}, windowBounds{-1920, 50, -1100, 634}},
		{windowBounds{-1400, 40, -580, 624}, windowBounds{-1400, 40, -580, 624}},
		{windowBounds{-10, 800, 810, 1384}, windowBounds{-820, 256, 0, 840}},
		{windowBounds{600, -800, 1036, -746}, windowBounds{-436, -200, 0, -146}},
		{windowBounds{-3900, -900, 900, 1090}, work},
	} {
		if got := recordingVisibleBounds(tc.from, work); got != tc.want {
			t.Errorf("fit %+v: got %+v, want %+v", tc.from, got, tc.want)
		}
	}
}

func TestRecordAutoStop(t *testing.T) {
	for _, low := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		status, worker := io.Pipe()
		in, commands := io.Pipe()
		go func() {
			defer worker.Close()
			io.WriteString(worker, "ready\n")
			buf := make([]byte, 5)
			if _, err := io.ReadFull(in, buf); err == nil && string(buf) == "stop\n" {
				io.WriteString(worker, "time 1200\ndone\n")
			}
		}()
		limit := time.Millisecond
		if low {
			limit = time.Minute
		}
		got, code := controlRecorder(ctx, limit, nil, commands, status, func(recordUpdate) {}, func() bool { return low })
		cancel()
		commands.Close()
		in.Close()
		status.Close()
		if code != "" || got != 1200 {
			t.Fatal("automatic finalize", low, got, code)
		}
	}
}

func TestRecordDisplayChange(t *testing.T) {
	r := &recordingSession{phase: "recording", commands: make(chan string, 1)}
	if !r.windowEvent(nil, 0, 0x7e, 0, 0) || !r.displayChanged || r.phase != "stopping" || <-r.commands != "stop" {
		t.Fatal("recording continued on a different screen")
	}
}

func TestRecordSelection(t *testing.T) {
	displays := []captureDisplay{{-1920, 0, 1920, 1080, 144}, {0, -200, 3840, 2160, 192}}
	frame := captureFrame{bounds: desktopBounds(displays), displays: displays}
	devices := recordingDevices{mics: []recordingEndpoint{{"Mic", "{id}"}}}
	spec := recordingOptions{Width: 1920, Height: 1080, Format: "mp4", FPS: 120, Mic: true, System: true, MicIndex: 1, Cursor: true, Highlight: true}
	p, code := planRecording(frame, devices, 0, 200, spec)
	if code != "" || !reflect.DeepEqual(p.args("out.mp4"), []string{"--record", "-1920", "0", "1920", "1080", "120", "mp4", "2", "1", "{id}", "out.mp4"}) {
		t.Fatal(p, code)
	}
	for _, location := range []image.Point{{1, 200}, {-1, 200}, {0, 0}, {0, int(^uint(0) >> 1)}} {
		if _, code := planRecording(frame, devices, location.X, location.Y, spec); code != "region" {
			t.Fatalf("accepted %+v", location)
		}
	}
	for _, set := range []func(*recordingOptions){
		func(o *recordingOptions) { o.Width = 63 },
		func(o *recordingOptions) { o.Height = 99 },
		func(o *recordingOptions) { o.MicIndex = 2 },
		func(o *recordingOptions) { o.Format = "gif"; o.FPS = 15 },
		func(o *recordingOptions) { o.Format = "avi" },
		func(o *recordingOptions) { o.FPS = 0 },
	} {
		o := spec
		set(&o)
		if _, code := planRecording(frame, devices, 0, 200, o); code == "" {
			t.Fatal("accepted", o)
		}
	}
	for _, fps := range []int{10, 15, 20, 30} {
		o := recordingOptions{Width: 3840, Height: 2160, Format: "gif", FPS: fps}
		p, code := planRecording(frame, devices, 1920, 0, o)
		if code != "" || p.limit() != time.Minute || p.system != "0" || p.mic != "0" {
			t.Fatal(p, code)
		}
	}
	for _, preview := range []bool{false, true} {
		work := image.Rect(-1920, 0, 0, 1000)
		got := recordPlacement(p, work, 144, preview)
		if !got.In(work) || got.Empty() {
			t.Fatal(got)
		}
	}
}

func TestRecordPreviewRanges(t *testing.T) {
	for _, v := range []struct {
		raw           string
		start, length int64
		status        int
	}{
		{"", 0, 100, 200}, {"bytes=0-", 0, 100, 206}, {"bytes=-8", 92, 8, 206}, {"bytes=20-24", 20, 5, 206},
		{"bytes=99-900", 99, 1, 206}, {"bytes=100-", 0, 0, 416}, {"bytes=1-2,4-5", 0, 0, 416},
		{"bytes=1-0", 0, 0, 416}, {"bytes=18446744073709551615-", 0, 0, 416}, {"bytes=-0", 0, 0, 416},
	} {
		start, n, status := previewRange(v.raw, 100)
		if start != v.start || n != v.length || status != v.status {
			t.Error(v.raw, start, n, status)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &recordingSession{ctx: ctx, phase: "preview", result: recordingResult{url: captureOrigin + "/preview-unique.mp4"}}
	s := &nativeSurface{capture: &captureSurface{record: r}}
	if !r.canRead(s, "GET", r.result.url) || r.canRead(s, "POST", r.result.url) || r.canRead(s, "GET", r.result.url+"?extra") {
		t.Fatal("preview isolation")
	}
	cancel()
	if r.canRead(s, "GET", r.result.url) {
		t.Fatal("expired preview")
	}
}

func TestRecordPreviewNativeStream(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := oleDLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) < 0 {
		t.Fatal(hr)
	}
	defer oleDLL.NewProc("CoUninitialize").Call()
	home := filepath.Join(t.TempDir(), "录像")
	dir := filepath.Join(home, recordingCache, "take-1234")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "recording.mp4")
	if err := os.WriteFile(path, []byte("abcdefghijklm"), 0600); err != nil {
		t.Fatal(err)
	}
	source, _, err := openRecordingSource(home, "take-1234", "mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	stream := previewStream(path, 4, 5)
	if stream == nil {
		t.Fatal("no region")
	}
	defer stream.release()
	var read uint32
	buf := make([]byte, 32)
	err = stream.call(3, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&read)))
	if err != nil || string(buf[:read]) != "efghi" {
		t.Fatal(err, read, string(buf))
	}
}

func TestRecordControl(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	status, worker := io.Pipe()
	in, commands := io.Pipe()
	defer in.Close()
	defer commands.Close()
	defer worker.Close()
	events := make(chan string, 5)
	requests := make(chan string, 1)
	go func() {
		io.WriteString(worker, "ready\r\n")
		defer worker.Close()
		buf := make([]byte, 32)
		for _, cmd := range []struct{ action, reply string }{
			{"pause\n", "time 750\npaused\n"}, {"resume\n", "resumed\n"}, {"stop\n", "time 1400\ndone\n"},
		} {
			n, err := in.Read(buf)
			if err != nil || string(buf[:n]) != cmd.action {
				return
			}
			io.WriteString(worker, cmd.reply)
		}
	}()
	publish := func(e recordUpdate) {
		events <- e.state
		switch len(events) {
		case 1:
			requests <- "pause"
		case 2:
			requests <- "resume"
		case 3:
			requests <- "stop"
		}
	}
	elapsed, code := controlRecorder(ctx, time.Minute, requests, commands, status, publish, func() bool { return false })
	if code != "" || elapsed != 1400 || len(events) != 4 {
		t.Fatal(code, elapsed, len(events))
	}
	for _, state := range []string{"recording", "paused", "recording", "stopping"} {
		if got := <-events; got != state {
			t.Error(got, state)
		}
	}
	for text, want := range map[string]string{"error encoder\n": "encoder", "ready\n": "internal", "done\n": "internal", "error injected\n": "internal"} {
		_, code = controlRecorder(ctx, time.Minute, nil, io.Discard, strings.NewReader(text), func(recordUpdate) {}, func() bool { return false })
		if code != want {
			t.Error(text, code)
		}
	}
}

func TestRecordExportIsolation(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, recordingCache)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "take-")
	if err != nil {
		t.Fatal(err)
	}
	r := recordingResult{format: "gif", path: filepath.Join(dir, "recording.gif"), size: 8}
	target := filepath.Join(home, "录像.gif")
	if r.validTarget(filepath.Join(root, "another.gif")) {
		t.Fatal("accepted temporary tree")
	}
	for path, value := range map[string]string{r.path: "animated", target: "old"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if r.publish(cancelCtx, target) == nil || r.publish(t.Context(), target+".mp4") == nil || r.publish(t.Context(), r.path) == nil {
		t.Fatal("bad save")
	}
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Fatal("replaced on cancel")
	}
	if err := r.publish(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	drop := recordingDrop(target)
	if binary.LittleEndian.Uint32(drop) != 20 || drop[16] != 1 || !bytes.HasSuffix(drop, []byte{0, 0, 0, 0}) {
		t.Fatal(drop)
	}
	cleanRecordingCache(root, "take-", "")
	if _, err := os.Stat(r.path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "animated" {
		t.Fatal("lost save")
	}
}

func TestRecordLockAndFocus(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &recordingSession{ctx: ctx, cancel: cancel, phase: "recording"}
	c := &captureSurface{record: r, id: "job", events: make(chan captureEvent, 2)}
	s := &nativeSurface{capture: c, pageInitialized: true}
	c.windowEvent(s, 0, 0x1c, 0, 0)
	if c.closed || ctx.Err() != nil {
		t.Fatal("switching to target application ended capture")
	}
	c.windowEvent(s, 0, 0x2b1, 7, 0)
	if !c.closed || ctx.Err() == nil {
		t.Fatal("lock did not shut down recorder")
	}
}
