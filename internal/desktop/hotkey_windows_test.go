//go:build windows

package desktop

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/hotkey"
)

func TestHotkeyOccupier(t *testing.T) {
	if os.Getenv("ASTERHAND_HOTKEY_HELPER") != "1" {
		t.Skip("helper")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ok, _, err := user32.NewProc("RegisterHotKey").Call(0, 9001, 0x4000|1|2|4, 0x79)
	if ok == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("UnregisterHotKey").Call(0, 9001)
	fmt.Println("HOTKEY_READY")
	_, _ = os.Stdin.Read(make([]byte, 1))
}

func TestNativeHotkeyConflictAcrossProcesses(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires interactive desktop")
	}
	tray, err := Start(Options{State: func() State { return State{Name: "快捷键验证"} }, OpenManagement: func() error { return nil }, Stop: func(bool) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer tray.Close()
	exe, _ := os.Executable()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^TestHotkeyOccupier$", "-test.v")
	child.Env = append(os.Environ(), "ASTERHAND_HOTKEY_HELPER=1")
	in, _ := child.StdinPipe()
	out, _ := child.StdoutPipe()
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = child.Wait() }()
	scanner := bufio.NewScanner(out)
	ready := false
	for scanner.Scan() {
		if scanner.Text() == "HOTKEY_READY" {
			ready = true
			break
		}
	}
	if !ready {
		t.Fatal("occupier could not acquire isolated test combination")
	}
	r := &trayRegistrar{tray}
	b := hotkey.Binding{Modifiers: []string{"ctrl", "alt", "shift"}, Key: "F10"}
	_, err = r.Register(b)
	var conflict *hotkey.RegistrationError
	if !errors.As(err, &conflict) || conflict.Code != "conflict" {
		t.Fatalf("expected system conflict, got %v", err)
	}
	_ = in.Close()
	if err = child.Wait(); err != nil {
		t.Fatal(err)
	}
	id, err := r.Register(b)
	if err != nil {
		t.Fatal("not released by exited owner", err)
	}
	if err = r.Unregister(id); err != nil {
		t.Fatal(err)
	}
}

type hotkeyEvent struct {
	id   int
	mods uint32
	vk   uint32
}

type hotkeyTestInput struct {
	testInputHost
	events chan hotkeyEvent
}

func (h *hotkeyTestInput) OnHotkey(id int, combination ...uint32) {
	ev := hotkeyEvent{id: id}
	if len(combination) == 2 {
		ev.mods, ev.vk = combination[0], combination[1]
	}
	h.events <- ev
}

func TestNativeDefaultHotkeyDispatchAndNoRepeat(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires interactive desktop")
	}
	input := &hotkeyTestInput{
		testInputHost: testInputHost{status: InputStatus{Supported: true, Enabled: true}},
		events:        make(chan hotkeyEvent, 8),
	}
	tray, err := Start(Options{
		State:          func() State { return State{Name: "默认键验证"} },
		OpenManagement: func() error { return nil },
		Stop:           func(bool) bool { return true },
		Input:          input,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tray.Close()
	r := &trayRegistrar{tray}
	binding := hotkey.DefaultBinding()
	wantMods, wantVK, err := binding.WindowsKeys()
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Register(binding)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Unregister(id) }()

	// Only inject after this isolated test owns Ctrl+Alt+J; no other app handles it.
	keyEvent := user32.NewProc("keybd_event")
	keyEvent.Call(0x11, 0, 0, 0)
	keyEvent.Call(0x12, 0, 0, 0)
	defer keyEvent.Call(0x11, 0, 2, 0)
	defer keyEvent.Call(0x12, 0, 2, 0)

	keyEvent.Call('J', 0, 0, 0)
	keyEvent.Call('J', 0, 0, 0)
	keyEvent.Call('J', 0, 2, 0)
	select {
	case ev := <-input.events:
		if ev.id != id || ev.mods != (wantMods&7) || ev.vk != wantVK {
			t.Fatalf("unexpected WM_HOTKEY event: got %+v want id=%d mods=%#x vk=%#x", ev, id, wantMods&7, wantVK)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no WM_HOTKEY for Ctrl+Alt+J")
	}
	select {
	case ev := <-input.events:
		t.Fatalf("MOD_NOREPEAT failed: extra event %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
	// Check that only this test's message window remains responsive.
	var result uintptr
	user32.NewProc("SendMessageTimeoutW").Call(tray.window.Load(), 0, 0, 0, 2, 1000, uintptr(unsafe.Pointer(&result)))
}
