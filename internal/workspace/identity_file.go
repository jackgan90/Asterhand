package workspace

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"time"
	"unicode/utf8"
)

const (
	IdentityFileName = "IDENTITY.md"
	MaxIdentityBytes = 64 * 1024
)

// IdentityDoc is the host-only snapshot of a role's workspace IDENTITY.md.
type IdentityDoc struct {
	Exists   bool
	Data     []byte
	Revision string
}

// ReadIdentityDocument is a narrow host-only reader for the fixed workspace
// root file IDENTITY.md. Unlike public workspace reads, it works even when
// Tools.Enabled is false so metadata anti-drift detection remains functional
// without weakening general workspace Mutate permissions.
func (s *Service) ReadIdentityDocument(ctx context.Context) (IdentityDoc, error) {
	if !platformSupported() {
		return IdentityDoc{}, fail("unsupported_platform")
	}
	if err := ctx.Err(); err != nil {
		return IdentityDoc{}, err
	}
	release, err := s.acquireHostIdentityClaim(ctx, "host.identity.read", false)
	if err != nil {
		return IdentityDoc{}, err
	}
	defer release()

	h, err := hold(s.root, IdentityFileName, false, false)
	if err != nil {
		return IdentityDoc{}, err
	}
	defer h.close()
	if h.file == nil {
		return IdentityDoc{Exists: false, Revision: MissingRevision}, nil
	}
	data, err := h.bytes(MaxIdentityBytes)
	if err != nil {
		return IdentityDoc{}, err
	}
	return IdentityDoc{Exists: true, Data: data, Revision: revision(data)}, nil
}

// ReplaceIdentityName is a narrow host-only conditional-CAS writer restricted
// strictly to workspace root IDENTITY.md. It works even when Tools.Enabled is
// false, reuses Windows handle/reparse safety, exclusive file locking, revision
// CAS, and pre-image versioning, and never opens general Mutate bypasses.
func (s *Service) ReplaceIdentityName(
	ctx context.Context,
	expectedRevision string,
	transform func(exists bool, current []byte) ([]byte, error),
) (IdentityDoc, error) {
	if !platformSupported() {
		return IdentityDoc{}, fail("unsupported_platform")
	}
	if expectedRevision == "" || transform == nil {
		return IdentityDoc{}, fail("revision_required")
	}
	if err := ctx.Err(); err != nil {
		return IdentityDoc{}, err
	}

	s.mu.Lock()
	if s.blocked {
		s.mu.Unlock()
		return IdentityDoc{}, fail("reconciliation_required")
	}
	if s.turn != "" || s.publicMutating || len(s.callsByID) > 0 {
		s.mu.Unlock()
		return IdentityDoc{}, fail("busy")
	}
	s.publicMutating = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.publicMutating = false
		s.mu.Unlock()
	}()

	release, err := s.acquireHostIdentityClaim(ctx, "host.identity.write", true)
	if err != nil {
		return IdentityDoc{}, err
	}
	defer release()

	h, err := hold(s.root, IdentityFileName, true, false)
	if err != nil {
		return IdentityDoc{}, err
	}
	defer h.close()
	h.staging = filepath.Join(s.journal, "staging")

	exists := h.file != nil
	var current []byte
	currentRev := MissingRevision
	if exists {
		current, err = h.bytes(MaxIdentityBytes)
		if err != nil {
			return IdentityDoc{}, err
		}
		currentRev = revision(current)
	}
	if currentRev != expectedRevision {
		return IdentityDoc{}, fail("revision_conflict")
	}

	next, err := transform(exists, current)
	if err != nil {
		return IdentityDoc{}, err
	}
	if len(next) > MaxIdentityBytes || !utf8.Valid(next) {
		return IdentityDoc{}, fail("file_limit")
	}

	if err := h.write(next); err != nil {
		return IdentityDoc{}, err
	}
	newRev := revision(next)
	s.bumpPublishGen()

	// Record recoverable pre-image version history in s.journal.
	s.mu.Lock()
	s.sequence++
	opID := "idsync-" + rand.Text()
	now := time.Now().UTC()
	op := Operation{
		ID:          opID,
		Scope:       Scope{Policy: s.policy},
		Tool:        "host.identity.sync",
		Fingerprint: newRev,
		Sequence:    s.sequence,
		Started:     now,
		Finished:    now,
		State:       "completed",
		Phase:       PhaseTerminal,
		Changes: []Change{{
			Path:       IdentityFileName,
			Before:     currentRev,
			After:      newRev,
			Restorable: exists,
			Content:    current,
		}},
	}
	if raw, pErr := s.persist(op); pErr == nil {
		s.journalSizes[opID] = int64(len(raw))
		s.records[opID] = publicOperation(op)
	}
	s.mu.Unlock()

	return IdentityDoc{Exists: true, Data: next, Revision: newRev}, nil
}

func (s *Service) acquireHostIdentityClaim(ctx context.Context, tool string, exclusive bool) (func(), error) {
	access := AccessShared
	eff := EffectRead
	if exclusive {
		access = AccessExclusive
		eff = EffectWrite
	}
	plan := PreparedPlan{
		Tool:      tool,
		Semantic:  SemanticFileRead,
		Modifying: exclusive,
		Effects:   map[Effect]bool{eff: true},
		Claims: []ResourceClaim{{
			Root:   DefaultRoot,
			Key:    pathKey(IdentityFileName),
			Access: access,
		}},
	}
	if exclusive {
		plan.Semantic = SemanticFileWrite
	}
	sysID := "sys-id-" + rand.Text()
	s.sched.mu.Lock()
	if s.sched.queuedCountLocked() >= s.sched.maxQueued {
		s.sched.mu.Unlock()
		return nil, fail("queue_limit")
	}
	s.sched.nextTicket++
	entry := &schedEntry{
		id: sysID, batch: sysID, ticket: s.sched.nextTicket,
		tool: tool, plan: plan, phase: PhaseRegistered, sealed: true, system: true,
	}
	s.sched.entries[sysID] = entry
	s.sched.mu.Unlock()

	granted, err := s.sched.acquire(ctx, sysID, "", nil)
	if err != nil {
		return nil, err
	}
	s.sched.mu.Lock()
	granted.phase = PhaseRunning
	s.sched.mu.Unlock()
	return func() {
		s.sched.mu.Lock()
		s.sched.releaseEntryLocked(granted)
		s.sched.mu.Unlock()
	}, nil
}
