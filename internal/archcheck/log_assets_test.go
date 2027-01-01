package archcheck

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
)

// The Go dependency rules cover the host process. Follow the real log page's
// imports too, so adding the management bridge through a helper cannot slip in.
func TestLogPageProtocolIsolation(t *testing.T) {
	const assets = "internal/quickinput/assets/"
	repo := os.DirFS("../..")
	for _, file := range webmodules.Closure(t, repo, assets+"command-log.html") {
		if !strings.HasPrefix(file, assets) && !strings.HasPrefix(file, "web/sharedassets/") {
			t.Errorf("log page imports %s outside input and shared assets", file)
		}
		src, err := fs.ReadFile(repo, file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "desktop-bridge.mjs") {
			t.Errorf("log page must not use the management bridge via %s", file)
		}
	}
}
