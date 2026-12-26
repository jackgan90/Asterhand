package conversation

import (
	"sort"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace"
)

// DefaultMaxConcurrentTurns bounds node-wide simultaneous active generations
// across all roles, matching the M0-6 concurrency preflight baseline.
const DefaultMaxConcurrentTurns = 4

// RoleState describes the authoritative host lifecycle state of a role on this node.
type RoleState struct {
	Exists   bool
	Archived bool
	Deleting bool
	Deleted  bool
	Revision string
}

// RoleLookup resolves a role ID on this node without acquiring conversation locks.
type RoleLookup func(roleID string) RoleState

// RoleDescriptorRuntime is an optional Runtime extension returning effective
// configuration and capabilities for a specific role.
type RoleDescriptorRuntime interface {
	DescribeRole(roleID string) (Descriptor, error)
}

// RoleWorkspaceRuntime is an optional WorkspaceRuntime extension exposing
// per-role isolated workspace services.
type RoleWorkspaceRuntime interface {
	WorkspaceForRole(roleID string) (*workspace.Service, error)
	CurrentWorkspaceForRole(roleID string) *workspace.Service
}

type roleSlot struct {
	roleID         string
	observe        sync.Mutex
	active         *turnRecord
	dispatching    bool
	creating       map[string]bool
	queue          []*queuedOperation
	queuePaused    string
	queueFailures  []*queuedOperation
	queueWake      chan struct{}
	queueStarted   bool
	queueRevision  uint64
	dispatchImages []string
	fault          error
}

func newRoleSlot(roleID string) *roleSlot {
	return &roleSlot{
		roleID:    roleID,
		creating:  map[string]bool{},
		queueWake: make(chan struct{}, 1),
	}
}

// SetRoleLookup registers the authoritative host role registry resolver.
// When unset (e.g. single-role unit tests), only DefaultRole is recognized.
func (s *Service) SetRoleLookup(lookup RoleLookup) {
	s.mu.Lock()
	s.roleLookup = lookup
	s.mu.Unlock()
}

// SetMaxConcurrentTurns overrides the node-wide concurrent active turn cap.
func (s *Service) SetMaxConcurrentTurns(limit int) {
	if limit <= 0 {
		limit = DefaultMaxConcurrentTurns
	}
	s.mu.Lock()
	s.maxConcurrentTurns = limit
	s.mu.Unlock()
}

func (s *Service) maxConcurrentTurnsLocked() int {
	if s.maxConcurrentTurns <= 0 {
		return DefaultMaxConcurrentTurns
	}
	return s.maxConcurrentTurns
}

func (s *Service) roleState(roleID string) RoleState {
	if roleID == "" {
		return RoleState{}
	}
	s.mu.Lock()
	lookup := s.roleLookup
	s.mu.Unlock()
	if lookup != nil {
		return lookup(roleID)
	}
	if roleID == DefaultRole {
		return RoleState{Exists: true, Revision: "default-v1"}
	}
	return RoleState{}
}

func (s *Service) slotLocked(roleID string) *roleSlot {
	if roleID == "" {
		roleID = DefaultRole
	}
	if s.slots == nil {
		s.slots = map[string]*roleSlot{}
	}
	if slot, ok := s.slots[roleID]; ok {
		return slot
	}
	slot := newRoleSlot(roleID)
	s.slots[roleID] = slot
	s.fairOrder = append(s.fairOrder, roleID)
	return slot
}

func (s *Service) existingSlotLocked(roleID string) *roleSlot {
	if roleID == "" {
		roleID = DefaultRole
	}
	if s.slots == nil {
		return nil
	}
	return s.slots[roleID]
}

func (s *Service) sortedSlotIDsLocked() []string {
	ids := make([]string, 0, len(s.slots))
	for id := range s.slots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *Service) activeSlotCountLocked() int {
	count := 0
	for _, slot := range s.slots {
		if slot.active != nil {
			count++
		}
	}
	return count
}

// ActiveTurnCount returns the number of currently active unsettled turns across all roles.
func (s *Service) ActiveTurnCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeSlotCountLocked()
}

// RoleBusy reports whether roleID has any active turn, in-flight creation, or queued operations.
func (s *Service) RoleBusy(roleID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.existingSlotLocked(roleID)
	if slot == nil {
		return false
	}
	return slot.active != nil || len(slot.creating) != 0 || len(slot.queue) != 0
}

func (s *Service) busyRoleIDsLocked() []string {
	var busy []string
	for _, id := range s.sortedSlotIDsLocked() {
		slot := s.slots[id]
		if slot.active != nil || len(slot.creating) != 0 || len(slot.queue) != 0 {
			busy = append(busy, id)
		}
	}
	return busy
}

func (s *Service) hasAnyWorkLocked() bool {
	for _, slot := range s.slots {
		if slot.active != nil || len(slot.creating) != 0 || len(slot.queue) != 0 {
			return true
		}
	}
	return false
}

// canAcquireTurnSlotLocked enforces the node-wide concurrency cap with round-robin
// fairness across roles waiting in queue. Never holds locks while waiting.
func (s *Service) canAcquireTurnSlotLocked(roleID string, queued bool) bool {
	if s.activeSlotCountLocked() >= s.maxConcurrentTurnsLocked() {
		return false
	}
	if !queued {
		return true
	}
	if s.fairPreferred != "" && s.fairPreferred != roleID && time.Since(s.fairWakeAt) < 120*time.Millisecond {
		if pref := s.slots[s.fairPreferred]; pref != nil && pref.active == nil && pref.fault == nil && pref.queuePaused == "" && len(pref.queue) > 0 && pref.queue[0].item.State == "queued" {
			return false
		}
	}
	return true
}

func (s *Service) advanceFairCursorLocked(roleID string) {
	if s.fairPreferred == roleID {
		s.fairPreferred = ""
	}
	for i, id := range s.fairOrder {
		if id == roleID {
			s.fairCursor = (i + 1) % len(s.fairOrder)
			return
		}
	}
}

// wakeWaitingRolesLocked notifies waiting roles in round-robin order whenever
// a node-wide generation slot becomes available.
func (s *Service) wakeWaitingRolesLocked() {
	if s.stopping || s.configuring || len(s.fairOrder) == 0 {
		return
	}
	free := s.maxConcurrentTurnsLocked() - s.activeSlotCountLocked()
	if free <= 0 {
		return
	}
	n := len(s.fairOrder)
	woken := 0
	for i := 0; i < n && woken < free; i++ {
		idx := (s.fairCursor + i) % n
		id := s.fairOrder[idx]
		slot := s.slots[id]
		if slot == nil || slot.active != nil || slot.fault != nil || slot.queuePaused != "" || len(slot.queue) == 0 {
			continue
		}
		if slot.queue[0].item.State != "queued" {
			continue
		}
		if woken == 0 {
			s.fairPreferred = id
			s.fairWakeAt = time.Now()
		}
		s.wakeSlotLocked(slot)
		woken++
	}
}

func (s *Service) resolveTarget(action string, target Target) (Target, RoleState, error) {
	if action == "hello" {
		return s.Target(), s.roleState(DefaultRole), nil
	}
	if target.Node != s.catalog.nodeID {
		return Target{}, RoleState{}, FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if target.Role == "" {
		if action == "inbox" || action == "pending_approvals" {
			return target, RoleState{}, nil
		}
		return Target{}, RoleState{}, FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	state := s.roleState(target.Role)
	if state.Deleted {
		return Target{}, state, FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	if !state.Exists {
		return Target{}, state, FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if state.Deleting {
		switch action {
		case "history", "message", "results", "select", "list", "reconcile", "activities", "image_read", "file_read":
			// Allow in-flight drain reads (e.g. replyBookmark) to finish before purge.
		default:
			return Target{}, state, FailKey("role_deleted", "err.conv.wrong_node_target")
		}
	}
	if state.Archived && actionMutatesRole(action) {
		return Target{}, state, FailKey("role_archived", "err.conv.role_archived")
	}
	return target, state, nil
}

func actionMutatesRole(action string) bool {
	switch action {
	case "create", "prepare", "enqueue", "submit", "cancel", "approve_tool",
		"image_generate", "image_upload", "image_draft", "image_discard", "file_upload", "file_sync":
		return true
	default:
		return false
	}
}

func (s *Service) describeRole(roleID string) (Descriptor, error) {
	if roleID == "" {
		roleID = DefaultRole
	}
	if rt, ok := s.runtime.(RoleDescriptorRuntime); ok {
		return rt.DescribeRole(roleID)
	}
	return s.runtime.Describe()
}

func (s *Service) workspaceForRole(roleID string) (*workspace.Service, error) {
	if roleID == "" {
		roleID = DefaultRole
	}
	if rt, ok := s.runtime.(RoleWorkspaceRuntime); ok {
		return rt.WorkspaceForRole(roleID)
	}
	if roleID != DefaultRole {
		return nil, FailKey("unsupported", "err.workspace.unsupported")
	}
	provider, ok := s.runtime.(WorkspaceRuntime)
	if !ok {
		return nil, FailKey("unsupported", "err.workspace.unsupported")
	}
	return provider.Workspace()
}

func (s *Service) currentWorkspaceForRole(roleID string) *workspace.Service {
	if roleID == "" {
		roleID = DefaultRole
	}
	if rt, ok := s.runtime.(RoleWorkspaceRuntime); ok {
		return rt.CurrentWorkspaceForRole(roleID)
	}
	if roleID != DefaultRole {
		return nil
	}
	if provider, ok := s.runtime.(interface{ CurrentWorkspace() *workspace.Service }); ok {
		return provider.CurrentWorkspace()
	}
	return nil
}

func (s *Service) roleFault(roleID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slot := s.existingSlotLocked(roleID); slot != nil {
		return slot.fault
	}
	return nil
}

func (r conversationRecord) roleID() string {
	if r.Conversation.Target.Role != "" {
		return r.Conversation.Target.Role
	}
	if r.Binding.Role != "" {
		return r.Binding.Role
	}
	return DefaultRole
}

func (r turnRecord) roleID() string {
	if r.Target.Role != "" {
		return r.Target.Role
	}
	if r.Binding.Role != "" {
		return r.Binding.Role
	}
	return DefaultRole
}

func (q queueIntent) roleID() string {
	if q.RoleID != "" {
		return q.RoleID
	}
	return DefaultRole
}
