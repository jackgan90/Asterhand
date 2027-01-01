//go:build windows

package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/management"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/notifications"
	"github.com/jackgan90/Asterhand/internal/operations"
)

// Observe the message delivered to the same host for every entry point. A
// second process cannot satisfy this test or silently replace its editor.
func verifyManagementEntryPoints(t *testing.T, host *ipc.Peer, a *App) {
	t.Helper()
	expect := func(want activation.Target) {
		t.Helper()
		message, err := readManagementHost(host)
		var got activation.Target
		if err != nil || message.Type != ipc.Activate || json.Unmarshal(message.Payload, &got) != nil || got != want {
			t.Fatalf("activation=%+v; want=%+v type=%s err=%v", got, want, message.Type, err)
		}
	}
	if err := a.OpenManagement(); err != nil {
		t.Fatal(err)
	}
	expect(activation.Target{})
	if result := a.commandCall(t.Context(), wire.Request{Action: "settings"}); result.Error != nil {
		t.Fatal(result.Error)
	}
	expect(activation.Target{})

	command, _ := batchDeleteCommand(t, a, "editor_target")
	target := activation.Target{View: "commands", CommandID: command.ID}
	if result := a.commandCall(t.Context(), wire.Request{Action: "settings", ID: command.ID}); result.Error != nil {
		t.Fatal(result.Error)
	}
	expect(target)
	if key := a.openNotification(t.Context(), notifications.Card{Count: 3}); key != "" {
		t.Fatal(key)
	}
	expect(activation.Target{View: "commands"})
	_, token := grantTestAutomation(t, a, []string{"execute"}, map[string][]string{"commands": {command.ID}})
	args := map[string]string{"view": "settings", "command_id": command.ID}
	reply := testAutomationCall(a, token, "desktop_open", operations.NewID(time.Now()), args)
	if reply.Error != nil || reply.Receipt == nil || !reply.Receipt.Accepted {
		t.Fatal(reply)
	}
	expect(target)
	args["view"] = "workers"
	rejected := testAutomationCall(a, token, "desktop_open", operations.NewID(time.Now()), args)
	if rejected.Error == nil || rejected.Error.Code != "invalid_parameters" {
		t.Fatalf("unregistered desktop target: %+v", rejected)
	}
}

type entryLogHost struct {
	opened []string
	runs   []string
}

func (l *entryLogHost) Open(ctx context.Context, id string) error {
	l.opened = append(l.opened, id)
	l.runs = append(l.runs, logwindow.RunTarget(ctx))
	return nil
}
func (*entryLogHost) Close() error          { return nil }
func (*entryLogHost) Update(string, string) {}

func TestDesktopOpenLogsAndSingleNotificationStayIndependent(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	if err := a.Commands.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	backend := &batchDeleteBackend{entered: make(chan struct{}), release: make(chan struct{})}
	defer backend.ForceStop()
	if err := a.Commands.ConfigureRuns(localcommands.NewRunManager(t.TempDir(), backend, nil)); err != nil {
		t.Fatal(err)
	}
	if err := a.Commands.SetJournal(a.Store); err != nil {
		t.Fatal(err)
	}
	cmd, _ := batchDeleteCommand(t, a, "log_target")
	if reply := a.commandCall(t.Context(), wire.Request{Action: "launch", ID: cmd.ID, Revision: cmd.Revision, Sequence: 1}); !reply.Started {
		t.Fatal(reply.Error)
	}
	select {
	case <-backend.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("controlled command did not start")
	}
	if err := a.CommandLogs.Close(); err != nil {
		t.Fatal(err)
	}
	logs := &entryLogHost{}
	a.CommandLogs = logs
	_, token := grantTestAutomation(t, a, []string{"execute"}, map[string][]string{"commands": {cmd.ID}})
	reply := testAutomationCall(a, token, "desktop_open", operations.NewID(time.Now()), map[string]string{"view": "logs", "command_id": cmd.ID})
	if reply.Error != nil {
		t.Fatal(reply.Error)
	}
	run := a.Commands.CurrentRun(cmd.ID)
	if run == nil {
		t.Fatal("missing command run")
	}
	if key := a.openNotification(t.Context(), notifications.Card{CommandID: cmd.ID, RunID: run.ID}); key != "" {
		t.Fatal(key)
	}
	if len(logs.opened) != 2 || logs.opened[0] != cmd.ID || logs.opened[1] != cmd.ID || logs.runs[0] != "" || logs.runs[1] != run.ID {
		t.Fatalf("wrong log targets %+v", logs)
	}
	var sent []ipc.Message
	page := &managementPage{app: a, ctx: t.Context(), regular: make(chan struct{}, 1), send: func(m ipc.Message) error { sent = append(sent, m); return nil }}
	page.Handle(ipc.Message{Type: ipc.Request, ID: "logs", Op: "commands.open_logs", Payload: compactResult(map[string]string{"id": cmd.ID})})
	page.pending.Wait()
	if len(sent) != 1 || sent[0].Type != ipc.Response || sent[0].Failed || len(logs.opened) != 3 {
		t.Fatalf("open logs must reply without reloading the catalog: %+v", sent)
	}
	if a.Management.State() != management.Stopped {
		t.Fatal("log request launched management")
	}
}

func TestManagementUnavailableWithoutDesktop(t *testing.T) {
	for _, a := range []*App{{webAddress: "127.0.0.1:1"}, {Management: management.New(management.Options{Home: t.TempDir()})}} {
		if err := a.OpenManagement(); !errors.Is(err, activation.ErrUnavailable) {
			t.Fatalf("missing desktop: %v", err)
		}
		if result := a.commandCall(t.Context(), wire.Request{Action: "settings"}); result.Error == nil || result.Error.MessageKey != "err.management.unavailable" {
			t.Fatal(result.Error)
		}
		if key := a.openNotification(t.Context(), notifications.Card{Count: 2}); key != "err.management.unavailable" {
			t.Fatal(key)
		}
	}
}
