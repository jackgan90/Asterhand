package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/devnodes"
)

func pickerSession(t *testing.T) (*App, func(context.Context, string, string, bool, string) *httptest.ResponseRecorder, string) {
	t.Helper()
	n := newNode(t, &fakeExecutor{})
	var cookie *http.Cookie
	call := func(ctx context.Context, method, body string, authenticated bool, csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/local-commands/browse", bytes.NewBufferString(body)).WithContext(ctx)
		req.Host = n.app.Address()
		req.Header.Set("Origin", "http://"+n.app.Address())
		req.Header.Set("X-Asterhand-CSRF", csrf)
		if authenticated {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		n.app.local(out, req)
		return out
	}
	body, _ := json.Marshal(map[string]string{"token": n.app.loginToken})
	req := httptest.NewRequest("POST", "/api/login", bytes.NewReader(body))
	req.Host = n.app.Address()
	req.Header.Set("Origin", "http://"+n.app.Address())
	login := httptest.NewRecorder()
	n.app.local(login, req)
	if login.Code != 200 {
		t.Fatal(login.Body.String())
	}
	cookie = login.Result().Cookies()[0]
	var auth map[string]string
	if err := json.Unmarshal(login.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	return n.app, call, auth["csrf"]
}

func TestScriptPickerAPISelectionCancellationAndAuthentication(t *testing.T) {
	a, call, csrf := pickerSession(t)
	ctx := context.Background()
	chosen := filepath.Join(t.TempDir(), "中文 script.ps1")
	if err := os.WriteFile(chosen, nil, 0600); err != nil {
		t.Fatal(err)
	}
	wantPath, err := filepath.EvalSymlinks(chosen)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.picker.SetPicker(func(context.Context) (string, error) { calls++; return chosen, nil })
	for _, check := range []struct {
		method, body string
		auth         bool
		csrf         string
		code         int
	}{
		{"POST", "{}", false, "", 401}, {"POST", "{}", true, "", 403},
		{"GET", "", true, csrf, 404}, {"POST", `{"path":"injected"}`, true, csrf, 400},
	} {
		if got := call(ctx, check.method, check.body, check.auth, check.csrf); got.Code != check.code {
			t.Fatal(got.Code, got.Body.String())
		}
	}
	if calls != 0 {
		t.Fatal("unauthorized or malformed request opened picker")
	}
	for _, tc := range []struct{ input, want string }{{chosen, wantPath}, {"", ""}} {
		chosen = tc.input
		out := call(ctx, "POST", "{}", true, csrf)
		var result struct {
			Path      string
			Cancelled bool
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &result) != nil || result.Path != tc.want || result.Cancelled != (tc.input == "") {
			t.Fatalf("want path %q, got %d %s", tc.want, out.Code, out.Body.String())
		}
	}
	chosen = filepath.Join(t.TempDir(), "unsupported.exe")
	if err := os.WriteFile(chosen, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := call(ctx, "POST", "{}", true, csrf); got.Code != 400 {
		t.Fatal(got.Code)
	}
	catalog, err := a.Commands.Snapshot()
	if err != nil || len(catalog.Commands) != 0 {
		t.Fatal("choosing saved a command", err)
	}
}

func TestScriptPickerAPIRejectsOverlapAndCancelsWithRequest(t *testing.T) {
	a, call, csrf := pickerSession(t)
	entered, exited := make(chan struct{}), make(chan struct{})
	a.picker.SetPicker(func(ctx context.Context) (string, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return "", ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { call(ctx, "POST", "{}", true, csrf); close(done) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("picker not entered")
	}
	if got := call(context.Background(), "POST", "{}", true, csrf); got.Code != 409 {
		t.Fatal(got.Code)
	}
	cancel()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not reach picker")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("picker request did not finish")
	}
	if a.picker.IsPicking() {
		t.Fatal("picker gate not released")
	}
}

// Development activation is process-wide and permanent. Keep this group in
// a child so other node tests always retain their own home and capabilities.
func TestScriptPickerAPIRejectsSiblingHome(t *testing.T) {
	if os.Getenv("ASTERHAND_PICKER_CHILD") != "1" {
		child := exec.Command(os.Args[0], "-test.run=^TestScriptPickerAPIRejectsSiblingHome$")
		child.Env = append(os.Environ(), "ASTERHAND_PICKER_CHILD=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	a, call, csrf := pickerSession(t)
	base := t.TempDir()
	root := filepath.Join(base, "dev-nodes", "picker")
	home := filepath.Join(root, "B", "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "nodes.json")
	if err := os.WriteFile(manifest, []byte(`{"schema":1,"count":2,"base_port":44100}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := devnodes.Activate(manifest, "A", true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "script.ps1"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "outside")
	if runtime.GOOS == "windows" {
		cmd := exec.Command("pwsh", "-NoProfile", "-Command", "New-Item -ItemType Junction -Path $env:LINK_PATH -Target $env:LINK_TARGET")
		cmd.Env = append(os.Environ(), "LINK_PATH="+link, "LINK_TARGET="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	} else if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{home, link} {
		chosen := filepath.Join(dir, "script.ps1")
		a.picker.SetPicker(func(context.Context) (string, error) { return chosen, nil })
		got := call(t.Context(), "POST", "{}", true, csrf)
		if got.Code != http.StatusBadRequest || !bytes.Contains(got.Body.Bytes(), []byte("err.management.protected")) {
			t.Fatalf("%s: %d %s", dir, got.Code, got.Body.String())
		}
		if path, err := a.validatePickedScript(chosen); err == nil || path != "" {
			t.Fatal("desktop accepted a private script")
		}
	}
}
