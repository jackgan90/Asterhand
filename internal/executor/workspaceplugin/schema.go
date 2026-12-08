// Package workspaceplugin exposes the checked-in platform contract to the Go broker.
package workspaceplugin

import _ "embed"

//go:embed platform-schema.json
var PlatformSchema string
