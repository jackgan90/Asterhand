package quickinput

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestCaptureDesktopAndImagePacking(t *testing.T) {
	displays := []captureDisplay{{-1920, 0, 1920, 1080, 120}, {0, -180, 2400, 1800, 144}}
	if got := desktopBounds(displays); got != image.Rect(-1920, -180, 2400, 1620) {
		t.Fatal(got)
	}
	if validFrameSize(0, 1) || validFrameSize(1, 1<<30) || validFrameSize(8192, 4097) || !validFrameSize(8192, 4096) {
		t.Fatal("pixel budget")
	}
	bmp := screenBitmap(2, 3)
	if len(bmp) != 78 || string(bmp[:2]) != "BM" || int32(binary.LittleEndian.Uint32(bmp[22:])) != -3 {
		t.Fatal("desktop orientation")
	}
	img := image.NewNRGBA(image.Rect(0, 0, 1, 3))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	img.Set(0, 2, color.NRGBA{B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dib := pngDIB(buf.Bytes())
	if !bytes.Equal(dib[40:], []byte{255, 0, 0, 255, 255, 255, 255, 255, 0, 0, 255, 255}) {
		t.Fatal("clipboard DIB should be bottom-up BGR with white background", dib[40:])
	}
	if pngDIB(buf.Bytes()[:36]) != nil {
		t.Fatal("truncated PNG")
	}
}

func TestCaptureStreamContinuityAndLifetime(t *testing.T) {
	var stream captureStream
	start := time.Now()
	chunk := []byte{1, 2}
	if stream.accept("pin", 1, 4, chunk, start) || stream.accept("pin", 0, hostipc.CaptureLimit+1, chunk, start) ||
		!stream.accept("pin", 0, 4, chunk, start) {
		t.Fatal("first chunk")
	}
	if stream.accept("view", 2, 4, chunk, start) || stream.accept("pin", 0, 4, chunk, start) || stream.accept("pin", 2, 5, chunk, start) ||
		stream.accept("pin", 2, 4, chunk, start.Add(16*time.Second)) {
		t.Fatal("mixed, repeated or stale chunk")
	}
	if !stream.accept("pin", 2, 4, chunk, start.Add(time.Second)) || len(stream.data) != 4 {
		t.Fatal("last chunk")
	}
	stream.last = start.Add(89 * time.Second)
	if !stream.expired(start.Add(91 * time.Second)) {
		t.Fatal("total time limit")
	}
}

func TestCaptureEnvelopeAndRole(t *testing.T) {
	packet := capturePacket{Op: "view", ID: "capture-id", Total: hostipc.CaptureChunk, Data: make([]byte, hostipc.CaptureChunk)}
	m := hostipc.Message{Version: hostipc.Version, Kind: hostipc.Capture, Session: "1234567890123456", Capture: &packet}
	for _, host := range []bool{true, false} {
		var buf bytes.Buffer
		if err := hostipc.Write(&buf, m, host); err != nil {
			t.Fatal(err)
		}
		if got, err := hostipc.Read(&buf, host); err != nil || got.Capture.Total != packet.Total {
			t.Fatal(err)
		}
	}
	m.Text = "unrelated draft"
	if m.Validate(true) == nil {
		t.Fatal("unexpected fields accepted")
	}
	packet.Data = append(packet.Data, 0)
	if packet.Valid(true) {
		t.Fatal("oversized data")
	}
	packet = capturePacket{Op: "screen", ID: "capture-id"}
	if packet.Valid(true) || !packet.Valid(false) {
		t.Fatal("screen direction")
	}
	packet.Op = "hidden"
	if !packet.Valid(true) || packet.Valid(false) {
		t.Fatal("hidden direction")
	}
	if _, err := decodeBridgeMessage(`{"kind":"capture","version":1,"capture":{"op":"screen","id":"capture-id"}}`); err == nil {
		t.Fatal("webview may not invoke global hotkey")
	}
}

func TestCaptureFocusDiagnostics(t *testing.T) {
	const id = "screen-1234"
	report := &hostipc.CaptureFocusReport{
		Initial: "overlay", Verified: "editor", Recovery: "restored", Exit: "cancel",
	}
	p := capturePacket{Op: "end", ID: id, Focus: report}
	m := hostipc.Message{Version: hostipc.Version, Kind: hostipc.Capture, Session: "1234567890123456", Capture: &p}
	var buf bytes.Buffer
	if err := hostipc.Write(&buf, m, true); err != nil {
		t.Fatal(err)
	}
	got, err := hostipc.Read(&buf, true)
	if err != nil || got.Capture.Focus == nil || *got.Capture.Focus != *report {
		t.Fatalf("capture focus round trip: %v, %v", got.Capture, err)
	}
	if p.Valid(false) || (&remoteSurface{initialized: true}).receive(got) != hostipc.ErrProtocol {
		t.Fatal("diagnostics crossed the capture host boundary")
	}
	if _, err := decodeBridgeMessage(`{"kind":"capture","version":1,"capture":{"op":"end","id":"screen-1234","focus":{"recovery":"restored","exit":"cancel"}}}`); err == nil {
		t.Fatal("page supplied a focus report")
	}
	p.Op = "editing"
	if p.Valid(true) {
		t.Fatal("diagnostics on a nonterminal event")
	}
	p.Op = "error"
	report.Exit = "cancel\nforged_log"
	if p.Valid(true) {
		t.Fatal("untrusted diagnostic text")
	}
	report.Exit, report.Recovery = "", "unknown"
	if p.Valid(true) {
		t.Fatal("unrecognized recovery result")
	}
	report.Exit, report.Recovery = "initial_focus", "retry_foreground"
	report.Initial, report.Verified = "source", "source"
	if !p.Valid(true) {
		t.Fatal("missing initial activation failure")
	}
	for _, field := range []*string{&report.Initial, &report.Verified} {
		old := *field
		*field = "unknown\nforged_log"
		if p.Valid(true) {
			t.Fatal("untrusted initial activation result")
		}
		*field = old
	}

	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	router := captureRouter{controller: &Controller{}, pending: &captureRequest{
		begin: capturePacket{Op: "screen", ID: id},
	}}
	host := &remoteSurface{initialized: true, captureOnly: true, onCapture: func(_ *remoteSurface, packet capturePacket) {
		router.fromCapture(packet)
	}}
	router.fromCapture(capturePacket{ID: "stale-id", Op: "end", Focus: got.Capture.Focus})
	if err := host.receive(got); err != nil {
		t.Fatal(err)
	}
	router.fromCapture(*got.Capture)
	want := "capture_focus id=screen-1234 initial=overlay verified=editor recovery=restored exit=cancel"
	if strings.Count(logs.String(), "capture_focus") != 1 || !strings.Contains(logs.String(), want) {
		t.Fatalf("unexpected diagnostic: %s", logs.String())
	}
}

type captureGrantHost struct {
	pipeHost
	calls int
	err   error
}

func (p *captureGrantHost) GrantForeground() error {
	p.calls++
	return p.err
}

func TestCaptureGrantProtocol(t *testing.T) {
	const id = "screen-1234"
	ready := capturePacket{Op: "prepared", ID: id}
	ack := capturePacket{Op: "activate_screen", ID: id}
	if !ready.Valid(true) || ready.Valid(false) || !ack.Valid(false) || ack.Valid(true) {
		t.Fatal("wrong direction for screen activation")
	}
	if _, err := decodeBridgeMessage(`{"kind":"capture","version":1,"capture":{"op":"prepared","id":"screen-1234"}}`); err == nil {
		t.Fatal("page could request foreground")
	}
	if (&remoteSurface{initialized: true}).receive(hostipc.Message{Kind: hostipc.Capture, Capture: &ready}) != hostipc.ErrProtocol {
		t.Fatal("chat host could request foreground")
	}
	for _, tc := range []struct {
		name  string
		alter func(*captureRequest, *captureGrantHost)
		want  bool
	}{
		{"current", func(a *captureRequest, p *captureGrantHost) {}, true},
		{"denied", func(a *captureRequest, p *captureGrantHost) { p.err = errors.New("denied") }, true},
		{"expired", func(a *captureRequest, p *captureGrantHost) { a.deadline = time.Now().Add(-time.Second) }, false},
		{"already editing", func(a *captureRequest, p *captureGrantHost) { a.deadline = time.Time{} }, false},
		{"hiding chat", func(a *captureRequest, p *captureGrantHost) { a.waitingHide = true }, false},
		{"chat", func(a *captureRequest, p *captureGrantHost) { a.begin.Op = "start" }, false},
		{"stale", func(a *captureRequest, p *captureGrantHost) { a.begin.ID = "other-5678" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := &captureGrantHost{}
			host := &remoteSurface{process: proc, out: make(chan hostipc.Message, 4), done: make(chan struct{})}
			a := &captureRequest{begin: capturePacket{Op: "screen", ID: id}, deadline: time.Now().Add(time.Second)}
			tc.alter(a, proc)
			r := captureRouter{controller: &Controller{}, host: host, pending: a}
			r.fromCapture(ready)
			r.fromCapture(ready)
			if !tc.want {
				if proc.calls != 0 || len(host.out) != 0 {
					t.Fatal("unexpected activation")
				}
				return
			}
			if proc.calls != 1 || len(host.out) != 1 || !a.activationSent {
				t.Fatalf("grant count=%d response count=%d sent=%v", proc.calls, len(host.out), a.activationSent)
			}
			if p := (<-host.out).Capture; p.Op != ack.Op || p.ID != id {
				t.Fatalf("wrong ack: %+v", p)
			}
		})
	}
}

func TestCaptureRouterOnlyRestoresOriginalOnce(t *testing.T) {
	peer := func() *remoteSurface {
		return &remoteSurface{process: &pipeHost{}, out: make(chan hostipc.Message, 8), done: make(chan struct{})}
	}
	input, other, host := peer(), peer(), peer()
	ctrl := &Controller{surface: input}
	ctrl.status.Surface = "ready"
	id := "capture-1234"
	r := captureRouter{controller: ctrl, host: host, pending: &captureRequest{begin: capturePacket{Op: "start", ID: id}, origin: input, hidden: input, waitingHide: true}}
	r.fromInput(other, capturePacket{ID: id, Op: "hidden"})
	r.fromInput(input, capturePacket{ID: "capture-stale", Op: "hidden"})
	if len(host.out) != 0 {
		t.Fatal("wrong generation started capture")
	}
	r.fromInput(input, capturePacket{ID: id, Op: "hidden"})
	if got := (<-host.out).Capture; got.Op != "start" || got.ID != id {
		t.Fatal(got)
	}
	r.fromCapture(capturePacket{ID: id, Op: "editing"})
	r.fromCapture(capturePacket{ID: id, Op: "append", Total: 1, Data: []byte{1}})
	r.fromInput(other, capturePacket{ID: id, Op: "result"})
	if len(host.out) > 0 || len(input.out) != 1 || (<-input.out).Capture.Op != "append" {
		t.Fatal("wrong recipient")
	}
	r.fromInput(input, capturePacket{ID: id, Op: "result", Code: "cancel"})
	if len(host.out) != 1 || (<-host.out).Capture.Code != "cancel" || r.pending == nil {
		t.Fatal("picker cancellation incorrectly closes editor")
	}
	r.fromCapture(capturePacket{ID: id, Op: "end"})
	r.fromCapture(capturePacket{ID: id, Op: "end"})
	if len(input.out) != 2 || (<-input.out).Capture.Op != "restore" || (<-input.out).Capture.Op != "end" || len(other.out) > 0 {
		t.Fatal("wrong restoration")
	}
}
