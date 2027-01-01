// Package sharedassets is the static subset common to all desktop hosts.
package sharedassets

import "embed"

//go:embed *.mjs *.css
var FS embed.FS
