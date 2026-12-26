//go:build windows

// Package inputhost owns the dedicated AsterhandInputHost.exe child process
// entrypoint, quick-input WebView2 surface role, and dispatch to isolated
// capture, log-window, and notification hosts with zero parent business deps.
package inputhost

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/capture"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/noticehost"
	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// Run is the dedicated GUI entry point. It never opens node settings,
// credentials, a service listener, a database, or an executor.
func Run(args []string) error {
	flags := flag.NewFlagSet("input-host", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	inputHandle := flags.String("command-handle", "", "inherited command pipe")
	outputHandle := flags.String("status-handle", "", "inherited status pipe")
	logs := flags.Bool("log-host", false, "independent command log windows")
	capHost := flags.Bool("capture-host", false, "screen capture and pins")
	notices := flags.Bool("notification-host", false, "completion notification windows")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *inputHandle == *outputHandle {
		return hostipc.ErrProtocol
	}
	input, err := inheritedPipe(*inputHandle, "input-host-commands")
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := inheritedPipe(*outputHandle, "input-host-status")
	if err != nil {
		return err
	}
	defer output.Close()
	if err = userprocess.VerifyToken(windows.GetCurrentProcessToken()); err != nil {
		return err
	}
	if err = webviewhost.CheckInteractiveDesktop(); err != nil {
		return err
	}
	webviewhost.User32DLL.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3))
	initial, err := hostipc.Read(input, false)
	if err != nil || initial.Kind != hostipc.Initialize || initial.AppVersion != buildinfo.Version || initial.Source != buildinfo.SourceDigest || !filepath.IsAbs(initial.Home) {
		return hostipc.ErrProtocol
	}
	if *capHost {
		if *logs || *notices {
			return hostipc.ErrProtocol
		}
		return capture.ServeHost(input, output, initial)
	}
	if *logs {
		if *notices {
			return hostipc.ErrProtocol
		}
		return logwindow.ServeHost(input, output, initial)
	}
	if *notices {
		return noticehost.ServeHost(input, output, initial)
	}
	return serveInputHost(input, output, initial)
}

func serveInputHost(input io.Reader, output io.Writer, initial hostipc.Message) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer := hostipc.NewPeer(ctx, input, output, initial.Session)
	send, fail := peer.Send, peer.Fail
	if err := webviewhost.CheckRuntimePolicy(); err != nil {
		peer.TerminalFailure("runtime_override")
		return err
	}
	if initial.Locale != "" {
		i18n.SetDefaultPreference(initial.Locale)
	}
	relay := newEditorRelay(initial.Epoch, initial.Revision, send, fail)
	draft := &Draft{text: initial.Text, revision: initial.Revision}
	failed := func(err error) {
		var native *webviewhost.Error
		if errors.As(err, &native) && native.Code == "focus_denied" {
			_ = send(hostipc.Message{Kind: hostipc.Failure, Code: native.Code})
			return
		}
		fail(err)
	}
	surface, err := startConfiguredSurface(initial.Home, nil, failed, relay, draft)
	if err != nil {
		peer.TerminalFailure(runtimeFailureCode(err))
		return err
	}
	defer surface.Close()
	if err = surface.Dispatch(ctx, func() {
		surface.role.chatSend = send
		surface.role.commandSend = send
		surface.role.editorSend = send
	}); err != nil {
		return err
	}
	if err = surface.Update(initial.Theme); err != nil {
		return err
	}
	if initial.Locale != "" {
		if err = surface.UpdateLocale(initial.Locale); err != nil {
			return err
		}
	}
	if initial.Recovered {
		_ = surface.Dispatch(ctx, func() {
			_ = surface.PostJSON(map[string]string{
				"kind":        "error",
				"message":     i18n.T(i18n.Effective(), "status.quickinput.recovery_banner"),
				"message_key": "status.quickinput.recovery_banner",
			})
		})
	}
	if err = send(hostipc.Message{Kind: hostipc.Ready, AppVersion: buildinfo.Version, Source: buildinfo.SourceDigest, Runtime: surface.Version()}); err != nil {
		return err
	}
	var snapshotBusy atomic.Bool
	for {
		select {
		case err := <-peer.Failures:
			peer.TerminalFailure("renderer_failed")
			return err
		case <-surface.Done():
			return fmt.Errorf("input window closed")
		case m := <-peer.In:
			if m.Kind == hostipc.Quit {
				return surface.Close()
			}
			if err := serveHostCommand(ctx, surface, relay, &snapshotBusy, m, send, fail); err != nil {
				return err
			}
		}
	}
}

func serveHostCommand(ctx context.Context, surface *quickInputSurface, relay *editorRelay, busy *atomic.Bool, m hostipc.Message, send func(hostipc.Message) error, fail func(error)) error {
	switch m.Kind {
	case hostipc.Capture:
		return surface.Dispatch(ctx, func() { surface.role.inputCaptureCommand(surface.Surface, *m.Capture) })
	case hostipc.EditorCall:
		return surface.Dispatch(ctx, func() { surface.role.beginEditorRequest(surface.Surface, m) })
	case hostipc.CommandResult:
		return surface.Dispatch(ctx, func() {
			_ = surface.PostJSON(map[string]any{"kind": "command_result", "id": m.CommandID, "response": m.CommandReply})
		})
	case hostipc.Accepted:
		return relay.accept(m)
	case hostipc.OpenQuickInput, hostipc.ReviewApprovals, hostipc.OpenWorkspace, hostipc.OpenInbox:
		return surface.showInput(nil, m.Kind)
	case hostipc.ChatChanged:
		_ = surface.Dispatch(ctx, func() {
			if surface.ContentVisible() {
				_ = surface.PostJSON(map[string]string{"kind": string(m.Kind), "conversation_id": m.ChatID})
			}
		})
		return nil
	case hostipc.ReplyCompleted:
		// Attention is optional: a saturated/closing UI queue must not terminate
		// the host command loop or discard the user's in-memory draft.
		_ = surface.Dispatch(ctx, surface.ReplyCompleted)
		return nil
	case hostipc.ChatResult:
		return surface.Dispatch(ctx, func() {
			_ = surface.PostJSON(map[string]any{"kind": "chat_result", "id": m.ChatID, "reply": m.ChatReply})
		})
	case hostipc.Toggle:
		surface.traceHostToggle(m.Request, send)
		return surface.Dispatch(ctx, func() { _ = send(hostipc.Message{Kind: hostipc.State, Request: m.Request}) })
	case hostipc.Theme:
		if err := surface.Update(m.Theme); err != nil {
			return err
		}
		return surface.Dispatch(ctx, func() { _ = send(hostipc.Message{Kind: hostipc.State, Request: m.Request}) })
	case hostipc.Locale:
		i18n.SetDefaultPreference(m.Locale)
		if err := surface.UpdateLocale(m.Locale); err != nil {
			return err
		}
		return surface.Dispatch(ctx, func() { _ = send(hostipc.Message{Kind: hostipc.State, Request: m.Request}) })
	case hostipc.Snapshot:
		if !busy.CompareAndSwap(false, true) {
			return hostipc.ErrProtocol
		}
		go func() {
			defer busy.Store(false)
			result := hostipc.Message{Kind: hostipc.SnapshotDone, Request: m.Request}
			if err := surface.Snapshot(ctx); err != nil {
				result.Code = "snapshot_failed"
			}
			result.Epoch, result.Sequence, result.Revision = relay.state()
			if err := send(result); err != nil {
				fail(err)
			}
		}()
		return nil
	default:
		return hostipc.ErrProtocol
	}
}

func runtimeFailureCode(err error) string {
	var native *webviewhost.Error
	if errors.As(err, &native) && native.Code == "runtime_unavailable" {
		return native.Code
	}
	return "runtime_initialization_failed"
}

func inheritedPipe(value string, name string) (*os.File, error) {
	raw, err := strconv.ParseUint(value, 10, 64)
	if err != nil || raw == 0 {
		return nil, i18n.Err("err.quickinput.missing_parent_pipes")
	}
	h := windows.Handle(raw)
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		return nil, i18n.Err("err.quickinput.invalid_host_channel")
	}
	if err = windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), strings.TrimSpace(name)), nil
}
