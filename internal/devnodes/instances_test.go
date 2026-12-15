package devnodes

import (
	"os"
	"path/filepath"
	"testing"
)

func writeManifest(t *testing.T, body string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "dev-nodes", "group")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "nodes.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGroupHasDistinctStableLoopbackAddresses(t *testing.T) {
	if _, on := Current(); on || Candidates() != nil || ProtectedRoots() != nil {
		t.Fatal("normal process entered development mode")
	}
	path := writeManifest(t, `{"schema":1,"count":3,"base_port":30580}`)
	other := t.TempDir()
	t.Cleanup(func() { current.Store(nil) })
	b, err := Activate(path, "B", true, other)
	if err != nil {
		t.Fatal(err)
	}
	if instance, ok := Current(); !ok || instance != b || b.Web != "127.0.0.1:30582" ||
		b.Endpoint != "https://127.0.0.1:30583" || !b.Headless || b.Home != filepath.Join(filepath.Dir(path), "B", "home") {
		t.Fatalf("unexpected selected instance %#v", b)
	}
	peers := Candidates()
	if len(peers) != 2 || peers[0].Name != "A" || peers[0].Peer != "127.0.0.1:30581" ||
		peers[1].Name != "C" || peers[1].Peer != "127.0.0.1:30585" || peers[0].Home == peers[1].Home {
		t.Fatalf("unexpected peers %#v", peers)
	}
	roots := ProtectedRoots()
	if len(roots) != 2 || roots[0] != filepath.Dir(path) || roots[1] != other {
		t.Fatalf("unexpected protected roots: %v", roots)
	}
	peers[0].Name, roots[0] = "D", ""
	if Candidates()[0].Name != "A" || ProtectedRoots()[0] == "" {
		t.Fatal("mutable group snapshot")
	}
	if _, err := Activate(path, "A", false); err == nil {
		t.Fatal("changing the instance of a live process should fail")
	}
}

func TestGroupRejectsUnknownInstancesAndUnsafeOverrides(t *testing.T) {
	const valid = `{"schema":1,"count":2,"base_port":20000}`
	for _, test := range []struct{ name, body string }{
		{"C", valid}, {"..", valid}, {"a", valid}, {"A", valid + "{}"},
		{"A", `{"schema":1,"count":2,"base_port":65534}`},
		{"A", `{"schema":1,"count":2,"base_port":65533}`},
		{"A", `{"schema":1,"count":3,"base_port":65531}`},
		{"A", `{"schema":1,"count":2,"count":3,"base_port":20200}`},
		{"A", `{"schema":1,"Count":2,"base_port":20200}`},
		{"A", `{"schema":1,"count":6,"base_port":20200}`},
		{"A", `{"schema":1,"count":2,"base_port":20200,"home":"../"}`},
		{"A", `{"schema":1,"count":2,"base_port":20200,"peer":"0.0.0.0:80"}`},
	} {
		if _, err := readGroup(writeManifest(t, test.body), test.name); err == nil {
			t.Fatalf("accepted %q with manifest %s", test.name, test.body)
		}
	}
}

func TestGroupCanUseLastPairOfPorts(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"B", `{"schema":1,"count":2,"base_port":65532}`},
		{"C", `{"schema":1,"count":3,"base_port":65530}`},
	} {
		g, err := readGroup(writeManifest(t, tc.body), tc.name)
		if err != nil || g.self.Peer != "127.0.0.1:65535" {
			t.Fatal("invalid final peer address", err)
		}
	}
}
