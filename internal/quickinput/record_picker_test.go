package quickinput

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/inputhost"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestRecordingPickerProtocol(t *testing.T) {
	id, token := model.ID(), model.ID()
	offer := capturePacket{Op: "record_offer", ID: id, Token: token, Take: "take-7", Format: "gif", Total: wire.MaxFileSize}
	prompt := capturePacket{Op: "record_send", ID: id, Token: token, NodeID: model.ID(), RoleID: "default", Text: strings.Repeat("<", wire.MaxInputBytes)}
	if !offer.Valid(true) || offer.Valid(false) || !prompt.Valid(true) || prompt.Valid(false) {
		t.Fatal("directions")
	}
	raw, err := json.Marshal(inputhost.BridgeMessage{Version: 1, Kind: "capture", Capture: &offer})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputhost.DecodeBridgeMessage(string(raw)); err == nil {
		t.Fatal("input page named a native take")
	}
	raw, err = json.Marshal(inputhost.BridgeMessage{Version: 1, Kind: "capture", Capture: &prompt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputhost.DecodeBridgeMessage(string(raw)); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	m := hostipc.Message{Kind: hostipc.Capture, Session: model.ID(), Version: hostipc.Version, Capture: &prompt}
	if err := hostipc.Write(&buf, m, true); err != nil {
		t.Fatal(err)
	}
	decoded, err := hostipc.Read(&buf, true)
	if err != nil || decoded.Capture.Text != prompt.Text {
		t.Fatal("lost long caption", err)
	}
	for _, bad := range []string{"take-", "take-9\\file", "../take-1", "take-1:", "take-+9", "take-12345678901"} {
		v := offer
		v.Take = bad
		if v.Valid(true) {
			t.Fatal(bad)
		}
	}
	for _, change := range []func(*capturePacket){
		func(p *capturePacket) { p.Take = offer.Take }, func(p *capturePacket) { p.Text += "x" },
		func(p *capturePacket) { p.Code = "cancel" }, func(p *capturePacket) { p.Total = 1 },
		func(p *capturePacket) { p.Data = []byte{1} }, func(p *capturePacket) { p.Scope = "bad" },
		func(p *capturePacket) { p.RoleID = "" }, func(p *capturePacket) { p.Op = "cancel" },
		func(p *capturePacket) { p.Op = "record_ready" }, func(p *capturePacket) { p.Token = "invalid" },
	} {
		v := prompt
		change(&v)
		if v.Valid(true) {
			t.Fatal("accepted mixed or malformed fields")
		}
	}
}

func TestRecordingPickerOnlyActiveInputMayConfirm(t *testing.T) {
	peer := func() *remoteSurface {
		return &remoteSurface{process: &pipeHost{}, out: make(chan hostipc.Message, 12), done: make(chan struct{})}
	}
	input, other, host := peer(), peer(), peer()
	c := &Controller{surface: input}
	c.status.Surface = "ready"
	id := model.ID()
	a := &captureRequest{begin: capturePacket{Op: "screen", ID: id}, recording: true}
	r := captureRouter{controller: c, host: host, pending: a}
	offer := capturePacket{Op: "record_offer", ID: id, Token: model.ID(), Take: "take-376", Format: "mp4", Total: wire.MaxFileSize}
	show := func() {
		t.Helper()
		r.fromCapture(offer)
		r.fromCapture(offer)
		if a.picker == nil || len(input.out) != 2 || (<-input.out).Capture.Op != "reveal" {
			t.Fatal("duplicate or missing picker")
		}
		got := (<-input.out).Capture
		if got.Op != "record_offer" || got.Take != "" || !got.Valid(false) || got.Token != offer.Token || got.Total != offer.Total {
			t.Fatal("bad picker payload", got)
		}
	}
	show()
	ready := capturePacket{Op: "record_ready", ID: id, Token: offer.Token}
	confirm := capturePacket{Op: "record_send", ID: id, Token: offer.Token, NodeID: model.ID(), RoleID: "default"}
	r.fromInput(input, confirm)
	r.fromInput(other, ready)
	if a.picker == nil || a.deadline.IsZero() {
		t.Fatal("unacknowledged picker accepted an action")
	}
	r.fromInput(input, ready)
	r.fromInput(other, confirm)
	r.fromInput(input, capturePacket{Op: "result", ID: id})
	r.begin(nil, capturePacket{Op: "screen", ID: model.ID()})
	if !a.deadline.IsZero() || len(host.out) != 0 || len(input.out) != 1 || (<-input.out).Capture.Op != "reveal" {
		t.Fatal("lost recipient binding or revealed hidden preview")
	}
	cancel := capturePacket{Op: "record_cancel", ID: id, Token: offer.Token}
	r.fromInput(input, cancel)
	if r.pending != a || a.picker != nil || !a.recording || len(host.out) != 1 || len(input.out) != 1 ||
		(<-input.out).Capture.Code != "cancel" || (<-host.out).Capture.Code != "cancel" {
		t.Fatal("cancel discarded take")
	}
	offer.Token = model.ID()
	show()
	r.fromInput(input, cancel)
	if a.picker == nil {
		t.Fatal("late cancellation dismissed retry")
	}
	ready.Token = offer.Token
	r.fromInput(input, ready)
	confirm.Token = offer.Token
	r.fromInput(input, confirm) // No chat service in this fixture.
	if a.picker != nil || len(host.out) != 1 || (<-host.out).Capture.Code != recordSendError {
		t.Fatal("failed send didn't restore preview")
	}
}
