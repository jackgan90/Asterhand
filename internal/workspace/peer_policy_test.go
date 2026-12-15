package workspace

import "testing"

func TestPeerMemoryOnlyAndToolGates(t *testing.T) {
	s := &Service{turn: "test", scope: Scope{Source: "peer", Grant: "granted"}}
	chat, exec := true, false
	s.SetTurnPolicy(func(source, grant string) (bool, bool) { return chat, exec })
	for _, doc := range []string{"MEMORY.md", "USER.md", "memory/english-lesson.md"} {
		for _, tool := range []string{"write_file", "edit_file"} {
			if err := s.permitBridge(bridgeRequest{Action: "register", Tool: tool, Targets: []Target{{Path: doc}}}); err != nil {
				t.Fatal(doc, err)
			}
		}
	}
	for _, tool := range []string{"memory_search", "memory_get"} {
		if err := s.permitBridge(bridgeRequest{Action: "register", Tool: tool}); err != nil {
			t.Fatal(tool, err)
		}
	}
	for _, bad := range []string{"memory/../config.md", "memory/note.ps1", "memory/../USER.md", "project/game.md", "SOUL.md", "AGENTS.md", "memory/bad.md:hidden.md"} {
		if s.permitBridge(bridgeRequest{Action: "register", Tool: "edit_file", Targets: []Target{{Path: bad}}}) == nil {
			t.Fatal(bad)
		}
	}
	s.records = map[string]Operation{"lookup": {Tool: "memory_search"}}
	if err := s.permitBridge(bridgeRequest{Action: "search", ID: "lookup", Path: "memory", Query: ".md"}); err != nil {
		t.Fatal(err)
	}
	if s.permitBridge(bridgeRequest{Action: "search", ID: "lookup", Path: "project", Query: ".md"}) == nil {
		t.Fatal("memory indexing allowed an unrelated directory")
	}
	if err := s.permitBridge(bridgeRequest{Action: "register", Tool: "write_file"}); err != nil {
		t.Fatal(err)
	}
	_, denied := s.prepareSealPlans([]SealItem{{ID: "wrong", Tool: "write_file", Fingerprint: "sealed", Targets: []Target{{Path: "code.go"}}}})
	if denied["wrong"] != "not_authorized" {
		t.Fatal("final path was not checked", denied)
	}
	r := bridgeRequest{Action: "register", Tool: "coding_worker_send"}
	if s.permitBridge(r) == nil {
		t.Fatal("chat enabled tools")
	}
	exec = true
	if err := s.permitBridge(r); err != nil {
		t.Fatal(err)
	}
	s.scope.DelegationDepth = 1
	for _, tool := range []string{"nodes_list", "node_chat_send"} {
		if s.permitBridge(bridgeRequest{Action: "register", Tool: tool}) == nil {
			t.Fatal("delegated request could use", tool)
		}
	}
	chat = false
	if s.permitBridge(r) == nil {
		t.Fatal("chat revoked")
	}
}

func TestIdlePolicyDoesNotAdvertiseTurnTools(t *testing.T) {
	s := &Service{}
	if policy := s.chatPolicy(); policy.Chat || policy.Execute {
		t.Fatal("idle bridge should not advertise a local turn", policy)
	}
	s.turn = "local"
	if p := s.chatPolicy(); !p.Chat || !p.Execute || p.Remote {
		t.Fatal("local turn lost its local permissions", p)
	}
}
