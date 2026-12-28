package web

import "embed"

//go:embed index.html app.js style.css i18n.mjs i18n-catalog.mjs locale-controller.mjs desktop-settings.mjs desktop-shortcut.mjs api-client.mjs app-lifecycle.mjs browser-actions.mjs ui.mjs node-controller.mjs node-settings.mjs local-commands.mjs command-run.mjs graph-model.mjs graph-editor.mjs graph-history.mjs graph-canvas.mjs graph-inspector.mjs graph-menu.mjs graph-editor.css live-editors.mjs
//go:embed desktop-autostart.mjs hotkey-recorder.mjs capture-settings.mjs
//go:embed command-selection.mjs
//go:embed tool-settings.mjs web-search-settings.mjs
//go:embed roles-settings.mjs roles-form-state.mjs roles-view.mjs roles-actions.mjs roles.css
//go:embed harnesses-settings.mjs
//go:embed dialogs.css settings.css local-commands.css responsive.css
//go:embed markdown.css
//go:embed markdown-markup.mjs
//go:embed markdown-table.mjs
//go:embed markdown-render.mjs
//go:embed workers-markdown.mjs
//go:embed workers-panel.mjs
//go:embed workers-selection.mjs
//go:embed workers-context.mjs
//go:embed workers-timeline.mjs workers-timeline-format.mjs workers-summary.mjs
//go:embed workers-turn-detail.mjs workers-turn-logs.mjs workers-turn-view.mjs workers-text-page.mjs
//go:embed workers-interactions.mjs
//go:embed workers.css
//go:embed credential-settings.mjs
//go:embed node-group.mjs node-network.css
//go:embed settings-feedback.mjs settings-async.mjs
//go:embed desktop-toggle.mjs
//go:embed i18n-runtime.mjs worker-interaction-model.mjs
//go:embed desktop-panel.html desktop-panel.css desktop-panel*.mjs
var Files embed.FS
