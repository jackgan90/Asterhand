package inputassets

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/web/sharedassets"
)

const CaptureOrigin = "https://screen-capture.asterhand.invalid"

// CaptureResource exposes only static capture assets. The active session
// checks the HTTP method, visibility epoch and frame lifetime before dispatch.
func CaptureResource(uri, epoch string) ([]byte, string, int) {
	name, ok := strings.CutPrefix(uri, CaptureOrigin+"/")
	if !ok {
		return []byte("403"), "text/plain", 403
	}
	files := assets.FS
	var mime string
	switch name {
	case "capture.html?epoch=" + epoch:
		name = "capture.html"
		mime = "text/html; charset=utf-8"
	case "capture.css", "capture-record.css":
		mime = "text/css; charset=utf-8"
	case "capture-bridge.mjs", "capture.mjs", "capture-document.mjs", "capture-geometry.mjs",
		"capture-marks.mjs", "capture-render.mjs", "capture-toolbar.mjs", "capture-overlay.mjs",
		"capture-record.mjs", "capture-playback.mjs", "i18n.mjs", "i18n-catalog.mjs", "webview2-bridge.mjs":
		mime = "application/javascript; charset=utf-8"
	case "web/sharedassets/tokens.css":
		files, name = sharedassets.FS, "tokens.css"
		mime = "text/css; charset=utf-8"
	case "web/sharedassets/i18n-runtime.mjs":
		files, name = sharedassets.FS, "i18n-runtime.mjs"
		mime = "application/javascript; charset=utf-8"
	default:
		return []byte("403"), "text/plain", 403
	}
	if data, err := files.ReadFile(name); err == nil {
		return data, mime, 200
	}
	return []byte("403"), "text/plain", 403
}
