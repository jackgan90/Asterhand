package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	wsexec "github.com/jackgan90/Asterhand/internal/workspace/exec"
	"github.com/jackgan90/Asterhand/internal/workspace/web"
)

type call struct {
	mu               sync.Mutex
	op               Operation
	entry            *schedEntry
	held             map[string]*heldFile
	newBytes         int64
	written          int64
	remove           map[string]bool
	oldBytes         int64
	newFiles         int
	unsettledBytes   int64
	unsettledFiles   int
	resVersion       int64
	resActivity      int64
	pinned           bool
	ephemeral        bool
	webRequestDigest string
	mediaReadBytes   int64
	mediaReadSeen    map[string]bool
}

type Service struct {
	turnPolicy                          func(string, string) (bool, bool)
	platformBridge                      PlatformBridge
	attachmentSource                    AttachmentSource
	platformClosed                      bool
	platformShutdown                    bool
	platformPreparing, platformInflight int
	pdf                                 pdfRuntime
	runPDF                              pdfRunner
	mu                                  sync.Mutex
	root                                string
	journal                             string
	id                                  string
	policy                              string
	enabled                             bool
	turn                                string
	turnCancelled                       bool
	web                                 *web.Service
	scope                               Scope
	calls                               int
	publicMutating                      bool
	callsByID                           map[string]*call
	registered                          map[string]bool
	sched                               *scheduler
	sequence                            int64
	records                             map[string]Operation
	journalSizes                        map[string]int64
	pinnedJournals                      map[string]int
	publishGen                          uint64
	reservedVersionBytes                int64
	reservedActivityBytes               int64
	blocked                             bool
	overQuota                           bool
	homeRoot                            string
	bundledNodeDir                      string
	exec                                *wsexec.Manager

	traceMu      sync.Mutex
	traceEnabled bool
	traceLimit   int
	traceSeq     int64
	trace        []TraceEvent
	ioHook       func(callID, tool string, eff Effect, relPath string)
	endHook      func(callID, stage string)
}

func Open(root, journal, id string) (*Service, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{root, journal, filepath.Join(journal, "staging"), filepath.Join(journal, "sandbox-temp")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			return nil, err
		}
	}
	// Handle pinning and relative effect checks must use the same spelling.
	// Expand only these trusted bases, never names from a tool request.
	root = winfs.ExpandShortPath(root)
	journal = winfs.ExpandShortPath(journal)
	if err := cleanStagingOrphans(filepath.Join(journal, "staging")); err != nil {
		return nil, err
	}
	s := &Service{
		root:           root,
		journal:        journal,
		id:             id,
		callsByID:      map[string]*call{},
		registered:     map[string]bool{},
		sched:          newScheduler(),
		records:        map[string]Operation{},
		journalSizes:   map[string]int64{},
		pinnedJournals: map[string]int{},
		web:            web.NewService(),
	}
	s.exec = wsexec.NewManager(execHost{s: s}, sandbox.NewBackend(), filepath.Join(journal, "sandbox-temp"))
	if err := s.exec.PrepareAndClean(); err != nil {
		return nil, err
	}
	if _, _, qErr := s.measureWorkspaceDisk(0, 0); Code(qErr) == "workspace_limit" {
		s.overQuota = true
	}
	if err := s.loadJournalOnOpen(); err != nil {
		return nil, err
	}
	return s, nil
}

func cleanStagingOrphans(stagingDir string) error {
	orphans, err := os.ReadDir(stagingDir)
	if err != nil {
		return err
	}
	for _, item := range orphans {
		if item.Type().IsRegular() && (strings.HasSuffix(item.Name(), ".old") || strings.HasSuffix(item.Name(), ".new")) {
			if err := os.Remove(filepath.Join(stagingDir, item.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) loadJournalOnOpen() error {
	entries, err := os.ReadDir(s.journal)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		full := filepath.Join(s.journal, entry.Name())
		data, err := os.ReadFile(full)
		var op Operation
		if err != nil || json.Unmarshal(data, &op) != nil || !validID(op.ID) {
			return fail("journal_corrupt")
		}
		// Retired task receipts must not turn into unresolved workspace writes.
		if op.Tool == "node_task_submit" || op.Tool == "node_task_status" {
			if entry.Name() != op.ID+".json" || !entry.Type().IsRegular() {
				return fail("journal_corrupt")
			}
			if err := os.Remove(full); err != nil {
				return err
			}
			continue
		}
		restartSafe := isRestartSafeTool(op.Tool) || isRestartSafePlatformTool(op.Tool)
		if op.State == "started" || op.State == "unknown" && restartSafe {
			op.State = "unknown"
			op.Phase = PhaseTerminal
			op.WaitReason = ""
			if restartSafe {
				op.State, op.Detail = "cancelled", "runtime_stopped"
				op.Finished = time.Now().UTC()
			}
			if isPlatformTool(op.Tool) {
				op.Detail = "runtime_stopped"
				op.Finished = time.Now().UTC()
			}
			if restartSafe || isPlatformTool(op.Tool) {
				if updated, err := s.persist(op); err == nil {
					data = updated
				}
			}
		}
		if op.State == "unknown" && requiresWorkspaceReconciliation(op.Tool) {
			s.blocked = true
		}
		s.records[op.ID] = publicOperation(op)
		s.journalSizes[op.ID] = int64(len(data))
		s.sequence = max(s.sequence, op.Sequence)
	}
	return nil
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 160 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func validStrictID(id string) bool {
	if len(id) == 0 || len(id) > 160 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Service) ID() string   { return s.id }
func (s *Service) Root() string { return s.root }

func (s *Service) busyLocked() bool {
	s.sched.mu.Lock()
	active := s.sched.hasNonTerminalLocked()
	s.sched.mu.Unlock()
	return active || len(s.callsByID) > 0 || s.turn != "" || s.publicMutating || s.sched.activeExec.Load() > 0
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	caps := []string{"files.read", "files.mutate", "files.discover", "memory.search", "progress", "artifacts.read", "versions.restore"}
	limits := map[string]int64{
		"file_bytes": MaxFileBytes, "batch_bytes": MaxBatchBytes, "batch_targets": MaxTargets,
		"workspace_bytes": MaxWorkspaceBytes, "workspace_files": MaxWorkspaceFiles, "turn_calls": MaxCalls,
		"page_bytes": PageBytes, "active_calls": MaxActiveCalls, "modifying_calls": MaxModifyingCalls, "queued_calls": MaxQueuedCalls,
	}
	if platformSupported() {
		caps = append(caps, SemanticWebSearch, SemanticWebFetch, SemanticPDFRead, SemanticImageRead)
		if s.attachmentSource != nil {
			caps = append(caps, SemanticAttachmentMaterialize)
		}
		limits["web_calls"] = MaxWebCalls
		limits["platform_calls"] = MaxPlatformCalls
		if s.platformBridge != nil {
			capabilities := s.platformBridge.Capabilities()
			if capabilities.Commands {
				caps = append(caps, "platform.commands")
			}
			if capabilities.Workers {
				caps = append(caps, "platform.workers")
			}
			if capabilities.Nodes {
				caps = append(caps, "platform.nodes")
			}
		}
		limits["pdf_bytes"] = MaxPDFBytes
		limits["image_bytes"] = MaxImageBytes
		limits["images_per_call"] = MaxImagesPerCall
		limits["media_batch_bytes"] = MaxMediaBatchBytes
		limits["media_calls"] = MaxMediaCalls
		limits["pdf_calls"] = MaxPDFCalls
		limits["pdf_memory_bytes"] = MaxPDFProcessMemoryBytes
	}
	webStatus := s.web.Status()
	if s.exec != nil && s.exec.Supported() {
		caps = append(caps, "scripts.execute", "scripts.escalate")
		limits["exec_timeout_seconds"] = DefaultExecTimeoutSec
		limits["exec_max_timeout_seconds"] = MaxExecTimeoutSec
		limits["exec_output_bytes"] = MaxExecSessionBytes
		limits["exec_sessions_per_turn"] = MaxExecSessionsPerTurn
		limits["sandbox_temp_bytes"] = MaxSandboxTempBytes
		limits["sandbox_temp_files"] = MaxSandboxTempFiles
	}
	execMode, trustRev, trustCount, allowedItems := s.exec.TrustSnapshot()
	state := Status{
		ID: s.id, Supported: platformSupported(), Authorized: s.enabled, Policy: s.policy,
		ExecutionMode: execMode, TrustRevision: trustRev, TrustRuleCount: trustCount, AllowedItems: allowedItems,
		Ready: platformSupported() && s.enabled && !s.blocked, Busy: s.busyLocked(), Enforcement: "restricted_service",
		Capabilities: caps,
		WebSearch:    &webStatus,
		Limits:       limits,
	}
	if !state.Supported {
		state.Reason = "unsupported_platform"
	} else if !state.Authorized {
		state.Reason = "not_authorized"
	} else if s.blocked {
		state.Reason = "reconciliation_required"
	}
	return state
}

func (s *Service) Configure(enabled bool, policy string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busyLocked() {
		return fail("busy")
	}
	s.enabled, s.policy = enabled, policy
	return nil
}

func (s *Service) persist(op Operation) ([]byte, error) {
	data, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	return data, config.AtomicFile(filepath.Join(s.journal, op.ID+".json"), data, 0600)
}
