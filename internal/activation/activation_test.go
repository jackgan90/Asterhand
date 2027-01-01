package activation

import "testing"

func TestNavigationOnly(t *testing.T) {
	const id = "abc_-123456789de"
	for _, good := range []Target{{}, {View: "nodes"}, {View: "workers"}, {View: "commands", CommandID: id}, {View: "settings", CommandID: id}} {
		if !good.Valid() {
			t.Errorf("rejected %v", good)
		}
	}
	for _, bad := range []Target{
		{View: "https://localhost"}, {View: "node.stop"}, {View: "settings.save_credential"}, {View: "transfers"},
		{CommandID: id}, {View: "workers", CommandID: id}, {View: "commands", CommandID: "../other"},
	} {
		if bad.Valid() {
			t.Errorf("accepted %v", bad)
		}
	}
}
