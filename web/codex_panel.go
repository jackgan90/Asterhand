package web

import (
	"regexp"
	"strings"
	"sync"
)

// CodexPanelHTML is a self-contained MCP App. The sandbox has no access to the
// Web console's origin, cookies or asset paths. All inputs are embedded files.
func CodexPanelHTML() string { return codexPanelHTML() }

var codexPanelHTML = sync.OnceValue(func() string {
	source := func(name string) string {
		b, err := Files.ReadFile(name)
		if err != nil {
			panic(err) // static build manifest, checked in TestCodexPanelHTML
		}
		return string(b)
	}
	// These modules use named imports only. Concatenate in dependency order
	// rather than relying on blob:/data: imports prohibited by some hosts.
	imports := regexp.MustCompile("(?m)^(?:import|export) [\\t ]*\\{[^}]*\\}(?: from [\"'][^\"'\\n]+[\"'])?;")
	scripts := []string{
		"i18n-catalog", "i18n-runtime", "i18n", "ui",
		"markdown-markup", "markdown-table", "markdown-render", "workers-markdown",
		"workers-timeline-format", "workers-context", "worker-interaction-model",
		"codex-panel-bridge", "codex-panel-turn", "codex-panel-input", "codex-panel",
	}
	var js strings.Builder
	for _, name := range scripts {
		mod := imports.ReplaceAllString(source(name+".mjs"), "")
		js.WriteString(strings.ReplaceAll(mod, "</script", "<\\/script"))
		js.WriteByte('\n')
	}
	return strings.NewReplacer(
		"<!--styles-->", source("markdown.css")+"\n"+source("codex-panel.css"),
		"<!--app-->", js.String(),
	).Replace(source("codex-panel.html"))
})
