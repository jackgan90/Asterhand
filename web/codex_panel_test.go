package web

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCodexPanelHTML(t *testing.T) {
	html := CodexPanelHTML()
	for _, part := range []string{"ui/initialize", "ui/notifications/initialized", "panel_read", "panel_action", "web.codex_panel.empty", "function renderWorkerMarkdownBlock", "function collectAnswers", "function startPanel()"} {
		if !strings.Contains(html, part) {
			t.Fatalf("Missing embedded dependency %s", part)
		}
	}
	for _, part := range []string{"<!--styles-->", "<!--app-->", "\nimport ", "\nexport {", "workers_wait", "ui/message", "fetch(", "XMLHttpRequest", "src=\"http"} {
		if strings.Contains(html, part) {
			t.Fatalf("Unexpected external reference or model interaction %s", part)
		}
	}
	if strings.Count(html, "</script>") != 1 {
		t.Fatal("expected one inline script")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed, skipping inline JavaScript syntax check")
	}
	_, script, _ := strings.Cut(html, "<script type=\"module\">")
	js, _, _ := strings.Cut(script, "</script>")
	cmd := exec.Command(node, "--input-type=module", "--check")
	cmd.Stdin = strings.NewReader(js)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("inline JS: %s: %s", err, output)
	}
}

func TestCodexPanelBrowser(t *testing.T) {
	if os.Getenv("ASTERHAND_PLAYWRIGHT_MODULE") == "" || os.Getenv("ASTERHAND_BROWSER_EXECUTABLE") == "" {
		t.Skip("set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE")
	}
	cmd := exec.Command("node", "../tests/workers-codex-panel-browser.mjs")
	cmd.Stdin = strings.NewReader(CodexPanelHTML())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("headless panel: %s: %s", err, output)
	}
}
