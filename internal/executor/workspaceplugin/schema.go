// Package workspaceplugin exposes the checked-in workspace tool contracts to the Go broker.
package workspaceplugin

import _ "embed"

//go:embed platform-schema.json
var PlatformSchema string

//go:embed normalize-rules.json
var NormalizeRules string
