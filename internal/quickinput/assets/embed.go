// Package assets exposes the embedded frontend resources for desktop WebView2
// surfaces without pulling any business or OS dependencies.
package assets

import "embed"

//go:embed *.html *.css *.js *.mjs icons vendor
var FS embed.FS
