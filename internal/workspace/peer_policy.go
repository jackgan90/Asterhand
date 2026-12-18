package workspace

import (
	"path"
	"strings"
)

// A turn keeps the sending node and the exact grant in force at admission.
// Both are host-only values. The model cannot opt into a different grant.
func (s *Service) SetTurnPolicy(check func(string, string) (bool, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnPolicy = check
}

type turnPolicyView struct {
	DelegationDepth uint8 `json:"delegation_depth"`
	Remote          bool  `json:"remote"`
	Chat            bool  `json:"chat"`
	Execute         bool  `json:"execute"`
}

func (s *Service) chatPolicy() turnPolicyView {
	s.mu.Lock()
	scope, turn, check := s.scope, s.turn, s.turnPolicy
	s.mu.Unlock()
	if turn == "" {
		// Runtime bootstrap does not own a model turn.
		return turnPolicyView{}
	}
	return policyForScope(scope, check)
}

func policyForScope(scope Scope, check func(string, string) (bool, bool)) turnPolicyView {
	if scope.Source == "" {
		return turnPolicyView{Chat: true, Execute: true, DelegationDepth: scope.DelegationDepth}
	}
	policy := turnPolicyView{Remote: true, DelegationDepth: scope.DelegationDepth}
	if check != nil {
		policy.Chat, policy.Execute = check(scope.Source, scope.Grant)
	}
	return policy
}

func (s *Service) scopePolicy(scope Scope) turnPolicyView {
	if scope.Source == "" {
		return policyForScope(scope, nil)
	}
	s.mu.Lock()
	current, check := scope == s.scope && scope.Turn == s.turn && !s.turnCancelled, s.turnPolicy
	s.mu.Unlock()
	if !current {
		return turnPolicyView{Remote: true}
	}
	return policyForScope(scope, check)
}

func (p turnPolicyView) permitsPlan(tool string, plan PreparedPlan) bool {
	if !p.Chat || p.blocksForwarding(tool) {
		return false
	}
	return p.Execute || memoryCall(tool, plan.ReadPath, plan.Targets)
}

func (p turnPolicyView) blocksForwarding(tool string) bool {
	return p.DelegationDepth != 0 && (tool == "node_chat_send" || tool == "nodes_list")
}

func memoryCall(tool, readPath string, targets []Target) bool {
	switch tool {
	case "memory_search", "memory_get":
		return true
	case "read_file":
		return memoryDocument(readPath)
	case "write_file", "edit_file":
		return len(targets) == 1 && !targets[0].Remove && memoryDocument(targets[0].Path)
	}
	return false
}

// Mkdir still enforces effects, active phase and the held claims. Restrict
// chat-only requests further to ancestors of the declared memory document.
func (s *Service) memoryParent(id, name string) bool {
	rel, err := relative(name, false)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.lookupActiveCallLocked(id)
	if c == nil || c.entry == nil {
		return false
	}
	targets := c.entry.plan.Targets
	return len(targets) == 1 && memoryCall(c.op.Tool, "", targets) &&
		strings.HasPrefix(pathKey(targets[0].Path), pathKey(rel)+"/")
}

func memoryDocument(name string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "\\", "/"))
	return name == path.Clean(name) && !strings.Contains(name, ":") && IsMemorySourcePath(name) && strings.HasSuffix(name, ".md")
}

// A failed acquire poll ends the plugin's wait. Release the matching
// queued registration so that it cannot block the remaining memory calls.
func (s *Service) releaseDeniedPoll(scope Scope, req bridgeRequest) {
	if scope.Source == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	e := s.sched.entries[req.ID]
	release := e != nil && e.sealed && !e.granted && e.scope == scope && e.fingerprint == req.Fingerprint
	if release {
		s.sched.releaseEntryLocked(e)
	}
	s.sched.mu.Unlock()
	if release {
		s.releaseRegisteredSlotLocked(req.ID, "not_authorized")
	}
}

func (s *Service) permitBridge(req bridgeRequest) error {
	switch req.Action {
	case "chat/policy", "end", "cancel", "seal":
		return nil
	}
	p := s.chatPolicy()
	if p.blocksForwarding(req.Tool) {
		return fail("not_authorized")
	}
	if !p.Remote || p.Chat && p.Execute {
		return nil
	}
	if !p.Chat {
		return fail("not_authorized")
	}
	if req.Action == "chat/results" {
		return nil
	}
	// The private bootstrap bridge is used by OpenClaw itself for role and memory.
	if req.Bootstrap && req.ID == "" && (req.Action == "read" || req.Action == "stat" || req.Action == "list") {
		return nil
	}
	switch req.Action {
	case "register", "begin":
		// Registration carries only a name and fingerprint. Batch seal validates
		// the final targets before the scheduler admits the operation.
		if req.Action == "register" && req.Path == "" && len(req.Targets) == 0 {
			switch req.Tool {
			case "read_file", "write_file", "edit_file":
				return nil
			}
		}
		if memoryCall(req.Tool, req.Path, req.Targets) {
			return nil
		}
	case "acquire":
		s.sched.mu.Lock()
		e := s.sched.entries[req.ID]
		ok := e != nil && e.sealed && p.permitsPlan(e.tool, e.plan)
		s.sched.mu.Unlock()
		if ok {
			return nil
		}
	case "stat", "read", "write", "create":
		if memoryDocument(req.Path) {
			return nil
		}
	case "search":
		s.mu.Lock()
		op := s.records[req.ID]
		s.mu.Unlock()
		if op.Tool == "memory_search" && req.Path == "memory" && req.Query == ".md" && !req.Content {
			return nil
		}
	case "mkdir":
		if s.memoryParent(req.ID, req.Path) {
			return nil
		}
	}
	return fail("not_authorized")
}
