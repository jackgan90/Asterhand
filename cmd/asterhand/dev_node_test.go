package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/devnodes"
)

func TestDevelopmentHomeRequiresDedicatedOwnership(t *testing.T) {
	parent := t.TempDir()
	node := devnodes.Instance{Name: "A", Home: filepath.Join(parent, "home")}
	if err := ensureDevelopmentHome(node, []string{parent}); err == nil {
		t.Fatal("accepted normal data location")
	}
	if err := os.Mkdir(node.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureDevelopmentHome(node, nil); err == nil {
		t.Fatal("adopted an existing home")
	}
	node.Home = filepath.Join(parent, "test-A", "home")
	if err := ensureDevelopmentHome(node, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(node.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureDevelopmentHome(node, nil); err != nil {
		t.Fatal(err)
	}
	node.Name = "B"
	if err := ensureDevelopmentHome(node, nil); err == nil {
		t.Fatal("reused data marked for a different node")
	}
}

func TestDevelopmentCLIRejectsNormalListenerAndHomeFlags(t *testing.T) {
	for _, flag := range []string{"--home", "--web", "--peer"} {
		if err := runDevelopmentNode([]string{"--manifest", "nodes.json", "--instance", "A", flag, "override"}); err == nil {
			t.Fatalf("accepted development override %q", flag)
		}
	}
}
