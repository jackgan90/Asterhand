//go:build windows

package quickinput

import (
	"testing"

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
