//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestOpenAndStartOpenFocusVerifiedNodeWithoutBrowserToken(t *testing.T) {
	c, unlock, err := config.OpenLocked(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var wrong atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id := c.Get().NodeID
		if wrong.Load() {
			id = "another-node"
		}
		fmt.Fprintf(w, `{"node_id":%q,"pid":%d}`, id, os.Getpid())
	}))
	defer server.Close()
	record, err := json.Marshal(map[string]any{"address": strings.TrimPrefix(server.URL, "http://"), "pid": os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AtomicFile(filepath.Join(c.Home, "runtime.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	listener, err := activation.Listen(c.Home, func(target activation.Target) error {
		if target != (activation.Target{}) {
			t.Errorf("ordinary activation changed route: %+v", target)
		}
		attempts.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, tc := range []struct {
		command string
		args    []string
		key     string
		count   int32
	}{
		{"open", nil, "", 1},
		{"start", []string{"--open"}, "", 2},
		{"open", []string{"--no-window"}, "", 2},
		{"open", []string{"--no-browser"}, "", 2},
		{"open", []string{"--browser"}, "err.launch.login_secret_unavailable", 2},
		{"start", []string{"--open", "--browser"}, "err.launch.login_secret_unavailable", 2},
	} {
		args := append([]string{"--home", c.Home}, tc.args...)
		err := runNodeCommand(tc.command, args)
		key, _, _ := i18n.ErrorDetails(err)
		if key != tc.key || (err != nil) != (tc.key != "") || attempts.Load() != tc.count {
			t.Fatalf("%s %v: key=%q err=%v activation count=%d", tc.command, tc.args, key, err, attempts.Load())
		}
	}
	wrong.Store(true)
	if err := runNodeCommand("open", []string{"--home", c.Home}); err == nil || attempts.Load() != 2 {
		t.Fatalf("mismatched node received an activation: %v", err)
	}
}
