package web

import (
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDesktopPanelHTML(t *testing.T) {
	if DesktopPanelHTML("unknown-host") != "" {
		t.Fatal("unknown host should not return panel HTML")
	}
	html := DesktopPanelHTML("codex")
	if agHTML := DesktopPanelHTML("antigravity"); agHTML == "" || agHTML != html {
		t.Fatal("antigravity should share the bundled MCP App HTML document")
	}
	for _, part := range []string{
		"ui/initialize", "ui/notifications/initialized",
		"panel_read", "panel_action",
		"web.desktop_panel.empty",
		"function renderWorkerMarkdownBlock",
		"function collectAnswers",
		"function mountDesktopPanel",
		"__mods[\"./workers-text-page.mjs\"]",
		"__mods[\"./desktop-panel-state.mjs\"]",
	} {
		if !strings.Contains(html, part) {
			t.Fatalf("Missing embedded dependency %s", part)
		}
	}
	for _, part := range []string{
		"<!--styles-->", "<!--app-->",
		"\nimport ", "\nexport {",
		"workers_wait", "ui/message",
		"fetch(", "XMLHttpRequest", `src="http`,
	} {
		if strings.Contains(html, part) {
			t.Fatalf("Unexpected external reference or model interaction %s", part)
		}
	}
	if strings.Count(html, "</script>") != 1 {
		t.Fatal("expected one inline script")
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed, skipping inline JavaScript syntax and boot checks")
	}
	_, script, _ := strings.Cut(html, `<script type="module">`)
	js, _, _ := strings.Cut(script, "</script>")

	// 1. Syntax check.
	checkCmd := exec.Command(node, "--input-type=module", "--check")
	checkCmd.Stdin = strings.NewReader(js)
	if output, err := checkCmd.CombinedOutput(); err != nil {
		t.Fatalf("inline JS syntax: %s: %s", err, output)
	}

	// 2. Real Node boot check: execute the bundled script against a minimal DOM
	// and verify it starts cleanly and sends ui/initialize without missing bindings.
	bootHarness := `
const posted = [];
const makeEl = id => ({
  id, hidden: false, disabled: false, value: "", textContent: "", title: "",
  checked: false, readOnly: false, placeholder: "",
  dataset: {}, style: {}, options: [], children: [],
  append() {}, prepend() {}, replaceChildren() {}, remove() {}, insertBefore() {},
  setAttribute() {}, getAttribute() { return null; }, toggleAttribute() {},
  addEventListener() {}, removeEventListener() {},
  querySelectorAll() { return []; }, querySelector() { return null; },
  focus() {}, click() {},
});
const elements = new Map();
const doc = {
  hidden: false, title: "",
  documentElement: { lang: "en", style: {} },
  body: makeEl("body"),
  getElementById(id) { if (!elements.has(id)) elements.set(id, makeEl(id)); return elements.get(id); },
  createElement(tag) { return makeEl(tag); },
  createTextNode(text) { return { textContent: text }; },
  createDocumentFragment() { return makeEl("frag"); },
  querySelectorAll() { return []; },
  addEventListener() {}, removeEventListener() {},
};
const win = {
  navigator: { language: "en-US" },
  parent: { postMessage(msg) { posted.push(msg); } },
  addEventListener() {}, removeEventListener() {},
};
globalThis.document = doc;
globalThis.window = win;
` + js + `
const init = posted.find(m => m && m.jsonrpc === "2.0" && m.method === "ui/initialize");
if (!init) {
  console.error("missing ui/initialize message, posted:", posted);
  process.exit(1);
}
process.exit(0);
`
	bootCmd := exec.Command(node, "--input-type=module")
	bootCmd.Stdin = strings.NewReader(bootHarness)
	if output, err := bootCmd.CombinedOutput(); err != nil {
		t.Fatalf("inline JS boot to ui/initialize failed: %s: %s", err, output)
	}
}

func TestDesktopPanelFromDir(t *testing.T) {
	for _, caller := range []string{"codex", "antigravity"} {
		got, err := BuildDesktopPanelHTMLFromDir(caller, ".")
		if err != nil || got == "" || got != DesktopPanelHTML(caller) {
			t.Fatalf("%s: worktree bytes differ from embedded: %v", caller, err)
		}
	}
	if got, err := BuildDesktopPanelHTMLFromDir("unknown", "missing"); got != "" || err != nil {
		t.Fatalf("unsupported host: %q %v", got, err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, Files); err != nil {
		t.Fatal(err)
	}
	for _, css := range []string{"/* first */", "/* second */"} {
		if err := os.WriteFile(filepath.Join(dir, "desktop-panel.css"), []byte(css), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := BuildDesktopPanelHTMLFromDir("codex", dir)
		if err != nil || !strings.Contains(got, css) {
			t.Fatalf("CSS change %q: %v", css, err)
		}
	}
}

func TestDesktopPanelRejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, Files); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "outside.mjs"), []byte("export const secret = 1;"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := []byte(`import {secret} from "./link/outside.mjs";`)
	if err := os.WriteFile(filepath.Join(dir, "desktop-panel-mcp-entry.mjs"), entry, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// A junction exercises the same directory escape without SeCreateSymbolicLinkPrivilege.
		cmd := exec.Command("pwsh", "-NoProfile", "-Command", "New-Item -ItemType Junction -Path $env:LINK_PATH -Target $env:LINK_TARGET")
		cmd.Env = append(os.Environ(), "LINK_PATH="+link, "LINK_TARGET="+target)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, out)
		}
	}
	if got, err := BuildDesktopPanelHTMLFromDir("codex", dir); err == nil || got != "" || !strings.Contains(err.Error(), "outside.mjs") {
		t.Fatalf("external module link was not rejected: %v", err)
	}
}

func TestDesktopPanelTemplateMarkers(t *testing.T) {
	const valid = "<!--styles--><!--app-->"
	for _, marker := range []string{"<!--styles-->", "<!--app-->"} {
		for _, tmpl := range []string{strings.Replace(valid, marker, "", 1), valid + marker} {
			fsys := fstest.MapFS{"index": {Data: []byte(tmpl)}}
			if _, err := buildDesktopPanelHTML(fsys, "index", nil, "entry"); err == nil || !strings.Contains(err.Error(), marker) {
				t.Fatalf("expected marker error for %q: %v", tmpl, err)
			}
		}
	}
}

func TestDesktopPanelDevErrorHTML(t *testing.T) {
	const payload = `</script><img src="x" onerror='bad()'>&`
	page := DesktopPanelDevErrorHTML(payload, payload, payload)
	for _, tag := range []string{"h1", "p", "pre"} {
		if !strings.Contains(page, "<"+tag+">"+html.EscapeString(payload)+"</"+tag+">") {
			t.Fatalf("unescaped text in %s", tag)
		}
	}
	for _, forbidden := range []string{"<img", "href=", "<link", "<script src", "http:", "https:", "fetch(", "tools/call", "panel_read"} {
		if strings.Contains(page, forbidden) {
			t.Fatalf("unexpected %s", forbidden)
		}
	}
	_, tail, ok := strings.Cut(page, `<script type="module">`)
	js, _, closed := strings.Cut(tail, "</script>")
	if !ok || !closed || strings.Count(page, "</script>") != 1 || strings.Contains(js, "bad()") {
		t.Fatal("expected one isolated inline module")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the bridge test")
	}
	check := exec.Command(node, "--input-type=module", "--check")
	check.Stdin = strings.NewReader(js)
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("syntax: %v %s", err, out)
	}
	run := exec.Command(node, "--input-type=module")
	run.Stdin = strings.NewReader(`
import assert from "node:assert/strict";
const posted = [];
let listener;
globalThis.window = {
  parent: {postMessage(msg, origin) {assert.equal(origin, "*"); posted.push(msg)}},
  addEventListener(name, fn) {assert.equal(name, "message"); listener = fn},
  removeEventListener(name, fn) {assert.equal(name, "message"); assert.equal(fn, listener); listener = null},
};
` + js + `
const init = posted.shift();
assert.deepEqual(init, {id: init.id, jsonrpc: "2.0", method: "ui/initialize", params: {
  appInfo: {name: "Asterhand", version: "1.0.0"},
  appCapabilities: {availableDisplayModes: ["inline", "fullscreen"]},
  protocolVersion: "2026-01-26",
}});
const reply = (fields, source = window.parent) => listener({source, data: {jsonrpc: "2.0", ...fields}});
const success = {id: init.id, result: {}};
reply(success, {});
reply({...success, jsonrpc: "1.0"});
reply({...success, id: 999});
reply({id: init.id, error: {code: -1}});
assert.equal(posted.length, 0);
reply(success);
reply(success);
assert.deepEqual(posted.splice(0), [{jsonrpc: "2.0", method: "ui/notifications/initialized", params: {}}]);
for (const method of ["ping", "ui/resource-teardown"]) {
  reply({id: 7, method});
  assert.deepEqual(posted.splice(0), [{jsonrpc: "2.0", id: 7, result: {}}]);
}
assert.equal(listener, null);
`)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("handshake: %v %s", err, out)
	}
}

func TestBundleESModulesScopeIsolationAndErrors(t *testing.T) {
	// Duplicate private helper names and aliased imports across modules must bundle cleanly.
	fsys := fstest.MapFS{
		"a.mjs":     {Data: []byte("const helper = () => 'A';\nexport const pair = (x, y) => ({x, y});\nexport const {alpha, beta: b} = {alpha: helper(), beta: 'B'};\n")},
		"b.mjs":     {Data: []byte("import {\n  alpha as renamed,\n  b,\n  pair,\n} from './a.mjs';\nconst helper = () => renamed + b + pair(1, 2).y;\nexport function combined() { return helper(); }\nexport {b as betaOut};\n")},
		"entry.mjs": {Data: []byte("import {combined, betaOut} from './b.mjs';\nconst helper = combined() + ':' + betaOut;\nif (helper !== 'AB2:B') throw new Error('bad:' + helper);\n")},
	}
	js, err := bundleESModules(fsys, "entry.mjs")
	if err != nil {
		t.Fatalf("bundleESModules failed: %v", err)
	}
	if node, err := exec.LookPath("node"); err == nil {
		cmd := exec.Command(node, "--input-type=module")
		cmd.Stdin = strings.NewReader(js)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bundled runtime check failed: %v: %s", err, out)
		}
	}

	// Unsupported ESM syntax, cycles, and non-relative imports must fail loudly.
	cases := []struct {
		name  string
		files fstest.MapFS
	}{
		{"export_let", fstest.MapFS{"entry.mjs": {Data: []byte("export let mutable = 1;\n")}}},
		{"export_multi_const", fstest.MapFS{"entry.mjs": {Data: []byte("export const a = 1, b = 2;\n")}}},
		{"missing_export", fstest.MapFS{
			"a.mjs":     {Data: []byte("export const a = 1;\n")},
			"entry.mjs": {Data: []byte("import {b} from './a.mjs';\nconsole.log(b);\n")},
		}},
		{"export_default", fstest.MapFS{"entry.mjs": {Data: []byte("export default 42;\n")}}},
		{"namespace_import", fstest.MapFS{"entry.mjs": {Data: []byte("import * as all from './a.mjs';\n")}}},
		{"reexport_from", fstest.MapFS{"entry.mjs": {Data: []byte("export {x} from './a.mjs';\n")}}},
		{"dynamic_import", fstest.MapFS{"entry.mjs": {Data: []byte("async function f() { return import('./a.mjs'); }\n")}}},
		{"parent_import", fstest.MapFS{"entry.mjs": {Data: []byte("import {x} from '../outside.mjs';\n")}}},
		{"missing_dep", fstest.MapFS{"entry.mjs": {Data: []byte("import {x} from './missing.mjs';\n")}}},
		{"cycle", fstest.MapFS{
			"entry.mjs": {Data: []byte("import {b} from './b.mjs';\nexport const a = b;\n")},
			"b.mjs":     {Data: []byte("import {a} from './entry.mjs';\nexport const b = a;\n")},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := bundleESModules(tc.files, "entry.mjs"); err == nil {
				t.Fatalf("expected bundleESModules to reject %s", tc.name)
			}
		})
	}
}

func TestDesktopPanelBrowser(t *testing.T) {
	if os.Getenv("ASTERHAND_PLAYWRIGHT_MODULE") == "" || os.Getenv("ASTERHAND_BROWSER_EXECUTABLE") == "" {
		t.Skip("set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE")
	}
	cmd := exec.Command("node", "../tests/workers-desktop-panel-browser.mjs")
	cmd.Stdin = strings.NewReader(DesktopPanelHTML("codex"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("headless panel: %s: %s", err, output)
	}
}
