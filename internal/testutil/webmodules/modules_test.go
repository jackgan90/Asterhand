package webmodules

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestClosureTraversesSiblingFolders(t *testing.T) {
	files := fstest.MapFS{
		"management.html":               {Data: []byte(`<script type="module" src="./app.mjs"></script>`)},
		"app.mjs":                       {Data: []byte(`import "./shell/controller.mjs"`)},
		"shell/controller.mjs":          {Data: []byte(`export {t} from "../sharedweb/i18n.mjs"`)},
		"sharedweb/i18n.mjs":            {Data: []byte(`import "../sharedassets/i18n-runtime.mjs"`)},
		"sharedassets/i18n-runtime.mjs": {Data: []byte("export {}")},
	}
	want := []string{"app.mjs", "sharedassets/i18n-runtime.mjs", "sharedweb/i18n.mjs", "shell/controller.mjs"}
	if got := Closure(t, files, "management.html"); !slices.Equal(got, want) {
		t.Fatalf("module closure = %v, want %v", got, want)
	}
}

func TestModulePathRejectsEscapes(t *testing.T) {
	for _, specifier := range []string{
		"../../outside.mjs", "./../../other.mjs", "/absolute.mjs", "//foreign/x.mjs",
		"file:///data.mjs", "https://foreign/x.mjs", "../%2e%2e/data.mjs", "..\\outside.mjs", "bare",
	} {
		if got, ok := modulePath("shell/router.mjs", specifier); ok {
			t.Errorf("resolved %q to %q", specifier, got)
		}
	}
}
