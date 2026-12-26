//go:build windows

package quickinput

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/model"
)

func TestManagedLogWindowIndependentHost(t *testing.T) {
	directory := os.Getenv("ASTERHAND_INPUT_HOST_TEST_DIRECTORY")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("requires built host and desktop validation")
	}
	home := t.TempDir()
	script := filepath.Join(home, "run.cmd")
	if err := os.WriteFile(script, []byte("@echo off\r\necho log-window-live\r\nping -n 60 127.0.0.1 >nul\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := localcommands.NewRunManager(home, localcommands.NewPlatformBackend(), nil)
	defer m.Close(context.Background())
	c := localcommands.Command{ID: model.ID(), Name: "log_window", Graph: commandTestGraph(script)}
	run, err := m.Start(c)
	if err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, r commandswire.Request) commandswire.Response {
		var value any
		var err error
		switch r.Action {
		case "status":
			value = m.Run(r.ID, r.RunID)
		case "runs":
			data, _ := json.Marshal(m.Runs(r.ID))
			return commandswire.Response{Runs: data}
		case "stop_all":
			err = m.StopAll(r.ID, r.RunIDs)
		case "read_log", "tail_log":
			cursor := r.Cursor
			if r.Action == "tail_log" {
				cursor = -1
			}
			value, err = m.Read(r.ID, r.RunID, cursor)
		case "stop":
			value, err = m.Stop(r.ID, r.RunID, "user_stop")
		}
		if err != nil {
			return localcommands.Failure(err)
		}
		data, _ := json.Marshal(value)
		if r.Action == "read_log" || r.Action == "tail_log" {
			return commandswire.Response{Log: data}
		}
		return commandswire.Response{Run: data}
	}
	host := logwindow.NewHost(home, call, func() (logwindow.Process, error) { return launchWindowsHostMode(directory, true) })
	defer host.Close()
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err = host.Open(ctx, c.ID)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		host.(*logwindow.ManagedHost).CloseActiveConnection()
		if !m.Busy(c.ID) {
			t.Fatal("closing log host stopped script")
		}
	}
	if _, err = m.Stop(c.ID, run.ID, "user_stop"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Current(c.ID).Result != "interrupted" {
		t.Fatal(m.Current(c.ID))
	}
}
