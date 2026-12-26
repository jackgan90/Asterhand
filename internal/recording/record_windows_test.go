//go:build windows

package recording

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestRecordVisibleBounds(t *testing.T) {
	work := webviewhost.WindowBounds{Left: -1920, Top: -200, Right: 0, Bottom: 840}
	for _, tc := range []struct{ from, want webviewhost.WindowBounds }{
		{webviewhost.WindowBounds{Left: -2630, Top: 50, Right: -1810, Bottom: 634}, webviewhost.WindowBounds{Left: -1920, Top: 50, Right: -1100, Bottom: 634}},
		{webviewhost.WindowBounds{Left: -1400, Top: 40, Right: -580, Bottom: 624}, webviewhost.WindowBounds{Left: -1400, Top: 40, Right: -580, Bottom: 624}},
		{webviewhost.WindowBounds{Left: -10, Top: 800, Right: 810, Bottom: 1384}, webviewhost.WindowBounds{Left: -820, Top: 256, Right: 0, Bottom: 840}},
		{webviewhost.WindowBounds{Left: 600, Top: -800, Right: 1036, Bottom: -746}, webviewhost.WindowBounds{Left: -436, Top: -200, Right: 0, Bottom: -146}},
		{webviewhost.WindowBounds{Left: -3900, Top: -900, Right: 900, Bottom: 1090}, work},
	} {
		if got := VisibleBounds(tc.from, work); got != tc.want {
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
		got, code := ControlRecorder(ctx, limit, nil, commands, status, func(Update) {}, func() bool { return low })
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
	r := &Session{phase: "recording", commands: make(chan string, 1)}
	if !r.WindowEvent(nil, nil, 0, webviewhost.WmDisplayChange, 0, 0) || !r.displayChanged || r.phase != "stopping" || <-r.commands != "stop" {
		t.Fatal("recording continued on a different screen")
	}
}

func TestRecordSelection(t *testing.T) {
	displays := []Display{{-1920, 0, 1920, 1080, 144}, {0, -200, 3840, 2160, 192}}
	var bounds image.Rectangle
	for _, d := range displays {
		bounds = bounds.Union(d.Bounds())
	}
	frame := Frame{Bounds: bounds, Displays: displays}
	devices := Devices{Mics: []Endpoint{{Name: "Mic", ID: "{id}"}}}
	spec := Options{Width: 1920, Height: 1080, Format: "mp4", FPS: 120, Mic: true, System: true, MicIndex: 1, Cursor: true, Highlight: true}
	p, code := PlanRecording(frame, devices, 0, 200, spec)
	if code != "" || !reflect.DeepEqual(p.Args("out.mp4"), []string{"--record", "-1920", "0", "1920", "1080", "120", "mp4", "2", "1", "{id}", "out.mp4"}) {
		t.Fatal(p, code)
	}
	for _, location := range []image.Point{{1, 200}, {-1, 200}, {0, 0}, {0, int(^uint(0) >> 1)}} {
		if _, code := PlanRecording(frame, devices, location.X, location.Y, spec); code != "region" {
			t.Fatalf("accepted %+v", location)
		}
	}
	for _, set := range []func(*Options){
		func(o *Options) { o.Width = 63 },
		func(o *Options) { o.Height = 99 },
		func(o *Options) { o.MicIndex = 2 },
		func(o *Options) { o.Format = "gif"; o.FPS = 15 },
		func(o *Options) { o.Format = "avi" },
		func(o *Options) { o.FPS = 0 },
	} {
		o := spec
		set(&o)
		if _, code := PlanRecording(frame, devices, 0, 200, o); code == "" {
			t.Fatal("accepted", o)
		}
	}
	for _, fps := range []int{10, 15, 20, 30} {
		o := Options{Width: 3840, Height: 2160, Format: "gif", FPS: fps}
		p, code := PlanRecording(frame, devices, 1920, 0, o)
		if code != "" || p.Limit() != time.Minute || p.System != "0" || p.Mic != "0" {
			t.Fatal(p, code)
		}
	}
	for _, preview := range []bool{false, true} {
		work := image.Rect(-1920, 0, 0, 1000)
		got := RecordPlacement(p, work, 144, preview)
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
		start, n, status := PreviewRange(v.raw, 100)
		if start != v.start || n != v.length || status != v.status {
			t.Error(v.raw, start, n, status)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &Session{ctx: ctx, phase: "preview", result: Result{URL: "https://screen-capture.asterhand.invalid/preview-unique.mp4"}}
	s := &webviewhost.Surface{}
	if !r.CanRead(s, true, "GET", r.result.URL) || r.CanRead(s, true, "POST", r.result.URL) || r.CanRead(s, true, "GET", r.result.URL+"?extra") {
		t.Fatal("preview isolation")
	}
	cancel()
	if r.CanRead(s, true, "GET", r.result.URL) {
		t.Fatal("expired preview")
	}
}

func TestRecordPreviewNativeStream(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := webviewhost.Ole32DLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) < 0 {
		t.Fatal(hr)
	}
	defer webviewhost.Ole32DLL.NewProc("CoUninitialize").Call()
	home := filepath.Join(t.TempDir(), "录像")
	dir := filepath.Join(home, CacheDir, "take-1234")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "recording.mp4")
	if err := os.WriteFile(path, []byte("abcdefghijklm"), 0600); err != nil {
		t.Fatal(err)
	}
	source, _, err := OpenSource(home, "take-1234", "mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	stream := PreviewStream(path, 4, 5)
	if stream == nil {
		t.Fatal("no region")
	}
	defer stream.Release()
	var read uint32
	buf := make([]byte, 32)
	err = stream.Call(3, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&read)))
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
	publish := func(e Update) {
		events <- e.State
		switch len(events) {
		case 1:
			requests <- "pause"
		case 2:
			requests <- "resume"
		case 3:
			requests <- "stop"
		}
	}
	elapsed, code := ControlRecorder(ctx, time.Minute, requests, commands, status, publish, func() bool { return false })
	if code != "" || elapsed != 1400 || len(events) != 4 {
		t.Fatal(code, elapsed, len(events))
	}
	for _, state := range []string{"recording", "paused", "recording", "stopping"} {
		if got := <-events; got != state {
			t.Error(got, state)
		}
	}
	for text, want := range map[string]string{"error encoder\n": "encoder", "ready\n": "internal", "done\n": "internal", "error injected\n": "internal"} {
		_, code = ControlRecorder(ctx, time.Minute, nil, io.Discard, strings.NewReader(text), func(Update) {}, func() bool { return false })
		if code != want {
			t.Error(text, code)
		}
	}
}

func TestRecordExportIsolation(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, CacheDir)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "take-")
	if err != nil {
		t.Fatal(err)
	}
	r := Result{Format: "gif", Path: filepath.Join(dir, "recording.gif"), Size: 8}
	target := filepath.Join(home, "录像.gif")
	if r.ValidTarget(filepath.Join(root, "another.gif")) {
		t.Fatal("accepted temporary tree")
	}
	for path, value := range map[string]string{r.Path: "animated", target: "old"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if r.Publish(cancelCtx, target) == nil || r.Publish(t.Context(), target+".mp4") == nil || r.Publish(t.Context(), r.Path) == nil {
		t.Fatal("bad save")
	}
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Fatal("replaced on cancel")
	}
	if err := r.Publish(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	drop := DropPayload(target)
	if binary.LittleEndian.Uint32(drop) != 20 || drop[16] != 1 || !bytes.HasSuffix(drop, []byte{0, 0, 0, 0}) {
		t.Fatal(drop)
	}
	CleanCache(root, "take-", "")
	if _, err := os.Stat(r.Path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "animated" {
		t.Fatal("lost save")
	}
}

func TestRecordSendPinsPreviewAndPreservesSave(t *testing.T) {
	for _, format := range []string{"mp4", "gif"} {
		t.Run(format, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, CacheDir, "take-3897")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			const data = "synthetic\x00bytes"
			path := filepath.Join(dir, "recording."+format)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			preview, size, err := OpenSource(home, "take-3897", format)
			if err != nil {
				t.Fatal(err)
			}
			defer preview.Close()
			if size != int64(len(data)) || preview.Name() != path {
				t.Fatal(size, preview.Name())
			}
			if os.WriteFile(path, []byte("other"), 0600) == nil || os.Remove(path) == nil {
				t.Fatal("preview could be replaced")
			}
			result := Result{URL: "preview", Path: path, Size: size, Format: format}
			offer, code := result.Offer(home, "capture-recording")
			if code != "" || offer.Op != "record_offer" || offer.Take != "take-3897" || offer.Total != len(data) || offer.Format != format {
				t.Fatal(offer, code)
			}
			source, n, err := OpenSource(home, offer.Take, offer.Format)
			if err != nil {
				t.Fatal(err)
			}
			sent, err := io.ReadAll(source)
			source.Close()
			if err != nil || n != size || string(sent) != data {
				t.Fatal("wrong source", n, err)
			}
			target := filepath.Join(home, "另存."+format)
			if err := result.Publish(t.Context(), target); err != nil {
				t.Fatal(err)
			}
			preview.Close()
			RemoveRecording(path)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("preview not released", err)
			}
			if saved, err := os.ReadFile(target); err != nil || string(saved) != data {
				t.Fatal("saved copy changed", err)
			}
		})
	}
}

func TestRecordSendRejectsLinkedSource(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, CacheDir, "take-41")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "unrelated.mp4")
	if err := os.WriteFile(target, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(dir, "recording.mp4")); err != nil {
		t.Fatal(err)
	}
	if f, _, err := OpenSource(home, "take-41", "mp4"); err == nil {
		f.Close()
		t.Fatal("opened hardlink")
	}
	t.Run("directory", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "recording.gif"), []byte("gif"), 0600); err != nil {
			t.Fatal(err)
		}
		// A junction needs no developer-mode symlink privilege.
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "take-42", "take-41")
		cmd.Dir = filepath.Join(home, CacheDir)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, output)
		}
		if f, _, err := OpenSource(home, "take-42", "gif"); err == nil {
			f.Close()
			t.Fatal("followed directory junction")
		}
	})
}

func TestRecordSendOfferBoundToNativeResult(t *testing.T) {
	home := t.TempDir()
	result := Result{Path: filepath.Join(home, CacheDir, "take-8", "recording.mp4"), Format: "mp4", Size: wire.MaxFileSize, URL: "original"}
	first, code := result.Offer(home, "capture-recording")
	retry, retryCode := result.Offer(home, "capture-recording")
	if code != "" || retryCode != "" || first.Token == retry.Token || !first.Valid(true) || first.Valid(false) {
		t.Fatal("invalid request or reused token")
	}
	if _, code := result.Offer(t.TempDir(), "capture-recording"); code == "" {
		t.Fatal("accepted a different home")
	}
	result.Size++
	if _, code := result.Offer(home, "capture-recording"); code != "quickinput.record.error.send_limit" {
		t.Fatal("wrong error", code)
	}
}
