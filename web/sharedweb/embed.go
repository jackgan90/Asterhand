// Package sharedweb holds the modules common to management and the external panel.
package sharedweb

import "embed"

//go:embed ui.mjs i18n.mjs i18n-catalog.mjs workers-action-log.mjs workers-context.mjs workers-markdown.mjs workers-timeline-format.mjs workers-text-page.mjs
var FS embed.FS
