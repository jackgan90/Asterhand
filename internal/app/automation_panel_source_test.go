package app

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/web/panel"
)

func writePanelFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func panelSourceJSON(t *testing.T, dir string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"schema": 1, "web_dir": dir})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPanelSourceSelection(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../web")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "dev-panel-source.json")
	source := newPanelHTMLSource(home, true)
	if _, ok := source("unknown"); ok {
		t.Fatal("unsupported caller")
	}
	check := func(want string) string {
		t.Helper()
		doc, ok := source("codex")
		if !ok || doc.Source != want || doc.HTML == "" {
			t.Fatalf("got %q, want %q", doc.Source, want)
		}
		if want == "embedded" && doc.HTML != panel.DesktopPanelHTML("codex") {
			t.Fatal("embedded document changed")
		}
		return doc.HTML
	}
	check("embedded")
	config := "\ufeff" + panelSourceJSON(t, dir)
	writePanelFile(t, path, config+strings.Repeat(" ", panelSourceLimit-len(config)))
	if check("live") != panel.DesktopPanelHTML("codex") {
		t.Fatal("live HTML differs from embedded")
	}
	writePanelFile(t, filepath.Join(dir, "panel", "desktop-panel.css"), "/* selected */")
	if !strings.Contains(check("live"), "/* selected */") {
		t.Fatal("stale CSS")
	}
	for _, install := range []launch.Installation{{}, {PackageSHA256: "release"}, {PackageSHA256: "full", LocalBuildSHA256: "stale"}} {
		doc, ok := newPanelHTMLSource(home, install.IsLocalFastBuild())("codex")
		if !ok || doc.Source != "embedded" || doc.HTML != panel.DesktopPanelHTML("codex") {
			t.Fatalf("non-Fast installation followed source: %+v", install)
		}
	}
	for _, bad := range []string{
		"{", "[]", "null", config + " {}", config + " true", config + strings.Repeat(" ", panelSourceLimit+1-len(config)),
		strings.Replace(config, `"schema":1`, `"schema":2`, 1),
		strings.Replace(config, `"schema"`, `"Schema"`, 1),
		strings.Replace(config, `"web_dir"`, `"WEB_DIR"`, 1),
		strings.Replace(config, `"schema":1`, `"schema":null`, 1),
		strings.Replace(config, `"schema":1`, `"schema":"1"`, 1),
		`{"schema":1,"web_dir":null}`, `{"schema":1,"web_dir":42}`,
		panelSourceJSON(t, ""), panelSourceJSON(t, "."), panelSourceJSON(t, path),
	} {
		writePanelFile(t, path, bad)
		check("embedded")
	}
	link := filepath.Join(home, "linked")
	if runtime.GOOS == "windows" {
		cmd := exec.Command("pwsh", "-NoProfile", "-Command", "New-Item -ItemType Junction -Path $env:LINK_PATH -Target $env:LINK_TARGET")
		cmd.Env = append(os.Environ(), "LINK_PATH="+link, "LINK_TARGET="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, out)
		}
	} else if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	writePanelFile(t, path, panelSourceJSON(t, link))
	check("embedded")
	writePanelFile(t, path, config)
	check("live")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	check("embedded")
	check("embedded")
	if strings.Count(logs.String(), "web_dir unavailable") != 1 {
		t.Fatalf("expected a single warning: %s", logs.String())
	}
}

func TestPanelSourceLocalizedErrorAndRecovery(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../web")); err != nil {
		t.Fatal(err)
	}
	writePanelFile(t, filepath.Join(home, "dev-panel-source.json"), panelSourceJSON(t, dir))
	entry := filepath.Join(dir, "panel", "desktop-panel-mcp-entry.mjs")
	writePanelFile(t, entry, "export default '<script>"+strings.Repeat("错", 150)+"';")
	source := newPanelHTMLSource(home, true)
	defer i18n.SetDefaultPreference(i18n.DefaultPreference())
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	defer log.SetFlags(log.Flags())
	log.SetFlags(0)
	log.SetOutput(&logs)
	for _, locale := range []string{"en-US", "zh-CN"} {
		i18n.SetDefaultPreference(locale)
		doc, ok := source("antigravity")
		if !ok || doc.Source != "live_error" || !strings.Contains(doc.HTML, "&lt;script&gt;") ||
			!strings.Contains(doc.HTML, i18n.T(locale, "desktop.panel.dev_error_title")) ||
			!strings.Contains(doc.HTML, i18n.T(locale, "desktop.panel.dev_error_hint")) {
			t.Fatalf("missing localized diagnostic in %s (%s)", locale, doc.Source)
		}
	}
	if warning := strings.TrimSpace(logs.String()); len(warning) > 256 || !utf8.ValidString(warning) || !strings.Contains(warning, "live_error") {
		t.Fatalf("unbounded or invalid diagnostic: %q", warning)
	}
	writePanelFile(t, entry, "const fixed = true;")
	if doc, _ := source("antigravity"); doc.Source != "live" || !strings.Contains(doc.HTML, "const fixed = true;") {
		t.Fatal("next read did not recover")
	}
}

func TestPanelSourceEndpoint(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	access := automation.NewAccess(home)
	token := strings.Repeat("a", 40)
	access.ResolveCaller = func(key string) (automation.Principal, bool, error) {
		return automation.Principal{
			CallerID: "codex", Roles: []string{"read"}, Scopes: map[string][]string{"workers": {"*"}},
			Toolsets: map[string]bool{automation.ToolsetCollab: true}, DesktopPanelEnabled: true, CollabCallerEpoch: 1,
		}, key == token, nil
	}
	s := &automation.Server{Access: access, Registry: automation.NewRegistry("node", "instance", nil), PanelHTML: newPanelHTMLSource(home, true)}
	read := func(auth string, status int, source string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/panel-html", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d headers=%v", w.Code, w.Header())
		}
		if status != http.StatusOK {
			var resp automation.Response
			if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Error == nil || resp.Error.Code != "forbidden" {
				t.Fatal("expected forbidden response")
			}
			return
		}
		var body map[string]string
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || body["api_version"] != automation.APIVersion ||
			body["instance_id"] != "instance" || body["source"] != source || body["html"] == "" {
			t.Fatalf("expected %s, got %s", source, body["source"])
		}
	}
	read("", 403, "")
	read(token, 403, "")
	auth := "Bearer " + token
	read(auth, 200, "embedded")
	writePanelFile(t, filepath.Join(home, "dev-panel-source.json"), panelSourceJSON(t, dir))
	read(auth, 200, "live_error")
	if err := os.CopyFS(dir, os.DirFS("../../web")); err != nil {
		t.Fatal(err)
	}
	read(auth, 200, "live")
	// A broken Codex worktree must still use the embedded bootstrap. On the
	// next request it must serve the corrected bundle without a restart.
	entry := filepath.Join(dir, "panel", "desktop-panel-codex-entry.mjs")
	original, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	writePanelFile(t, entry, "export default 1;")
	read(auth, 200, "live_error")
	doc, ok := s.PanelHTML("codex")
	if !ok || !strings.Contains(doc.HTML, `"kind":"dev_error"`) || !strings.Contains(doc.HTML, "resources/read") {
		t.Fatal("live_error missing Codex bootstrap")
	}
	writePanelFile(t, entry, string(original))
	read(auth, 200, "live")
}
