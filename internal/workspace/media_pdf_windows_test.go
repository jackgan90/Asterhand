//go:build windows

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"golang.org/x/sys/windows"
)

const pdfReadStdin = "for await (const chunk of process.stdin) { /* drain the frame */ }\n"

func pdfWorkerFixture(t *testing.T, body string) pdfRuntime {
	t.Helper()
	node := os.Getenv("ASTERHAND_CHAT_NODE")
	if node == "" {
		cache := filepath.Join(os.Getenv("LOCALAPPDATA"), "Asterhand", "Cache", "local-build", "prepared")
		matches, _ := filepath.Glob(filepath.Join(cache, "dependencies-*", "node-distribution", "node-v24.22.1-win-x64", "node.exe"))
		if len(matches) > 0 {
			node = matches[0]
		}
	}
	if node == "" {
		t.Skip("requires locked Node.js runtime or ASTERHAND_CHAT_NODE")
	}
	worker := filepath.Join(t.TempDir(), "test worker.mjs")
	if err := os.WriteFile(worker, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return pdfRuntime{node: node, worker: worker, clawpdfURL: "file:///fixture"}
}

func TestPDFJobMemoryLimit(t *testing.T) {
	runtime := pdfWorkerFixture(t, pdfReadStdin+`
const memory = new WebAssembly.Memory({initial: 1, maximum: 10000});
try {
  memory.grow(9600);
  console.log(JSON.stringify({unexpected: '600 MiB allocation succeeded'}));
} catch (error) {
  if (!(error instanceof RangeError)) throw error;
  console.log(JSON.stringify({error: 'pdf_memory_limit'}));
}
`)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if output, err := runPDFWorker(ctx, runtime, pdfOptions{}, []byte("%PDF-fixture")); Code(err) != "pdf_memory_limit" {
		t.Fatalf("process memory limit: %s %v", output, err)
	}
}

func TestPDFJobWaitOnSpawnFailure(t *testing.T) {
	runtime := pdfWorkerFixture(t, "throw new Error('must remain suspended');")
	var created windows.Handle
	var waited bool
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := runWindowsPDF(ctx, runtime, pdfOptions{}, nil, pdfProcessHooks{
		spawn: func(cfg userprocess.SpawnConfig) (userprocess.SpawnResult, error) {
			cfg.AdmitResume = func(func() error) error { return nil }
			res, err := userprocess.SpawnAttachedJob(cfg)
			created = res.Process
			if err != nil {
				t.Errorf("could not create suspended fixture: %v", err)
			}
			return res, errors.New("failure after process creation")
		},
		wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
			waited = true
			status, err := windows.WaitForSingleObject(proc, timeout)
			if proc != created || timeout != windows.INFINITE || status != windows.WAIT_OBJECT_0 || err != nil {
				t.Errorf("missing kernel proof: status %d, error %v", status, err)
			}
			return status, err
		},
	})
	if Code(err) != "pdf_runtime_unavailable" || created == 0 || !waited {
		t.Fatalf("cleanup did not own the child handle: created=%t waited=%t err=%v", created != 0, waited, err)
	}
	if _, err := windows.WaitForSingleObject(created, 0); !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("process handle remained open: %v", err)
	}
}

func TestPDFJobExitProofHoldsSchedulerSlots(t *testing.T) {
	s, scope := testTurnService(t)
	runtime := pdfWorkerFixture(t, pdfReadStdin+"setInterval(() => {}, 1000);")
	launched, exiting, allowProof := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allowProof) })
	t.Cleanup(unblock)
	s.runPDF = func(ctx context.Context, _ pdfRuntime, options pdfOptions, input []byte) (json.RawMessage, error) {
		return runWindowsPDF(ctx, runtime, options, input, pdfProcessHooks{
			spawn: func(cfg userprocess.SpawnConfig) (userprocess.SpawnResult, error) {
				res, err := userprocess.SpawnAttachedJob(cfg)
				if err != nil {
					t.Errorf("spawn: %v", err)
				}
				close(launched)
				return res, err
			},
			wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
				status, err := windows.WaitForSingleObject(proc, timeout)
				if status != windows.WAIT_OBJECT_0 || err != nil {
					t.Errorf("wait: %d %v", status, err)
					return status, err
				}
				close(exiting)
				<-allowProof
				return status, err
			},
		})
	}
	writeMediaFixture(t, s, "document.pdf", []byte("%PDF-fixture"), 0)
	req := registerMediaFixture(t, s, scope, "active-pdf", readPDFTool, "document.pdf")
	second := registerMediaFixture(t, s, scope, "second-pdf", readPDFTool, "document.pdf")
	acquireWebFixture(t, s, req, req.Fingerprint)
	completed := make(chan error, 1)
	go func() {
		_, err := s.NativeReadPDF(t.Context(), req)
		completed <- err
	}()
	waitWebSignal(t, launched)
	wantWaitReason(t, s, second, "pdf_limit")
	s.CloseTurnAdmission(scope.Turn)
	released := make(chan error, 1)
	go func() { released <- s.ReleaseTurn(scope.Turn, true) }()
	waitWebSignal(t, exiting)
	s.sched.mu.Lock()
	pdfCalls, mediaCalls := s.sched.pdfCalls, s.sched.mediaCalls
	s.sched.mu.Unlock()
	if pdfCalls != 1 || mediaCalls != 1 {
		t.Fatalf("slots released before wait returned: pdf=%d media=%d", pdfCalls, mediaCalls)
	}
	select {
	case err := <-released:
		t.Fatalf("turn released before wait returned: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-completed:
		if Code(err) != "cancelled" {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PDF cancellation did not return")
	}
	select {
	case err := <-released:
		if err != nil || s.Status().Busy || !s.Status().Ready {
			t.Fatalf("turn release %v, status %+v", err, s.Status())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not release")
	}
}

func TestPDFJobTimeoutAndBoundedOutput(t *testing.T) {
	for _, fixture := range []struct {
		name, source, code string
		timeout            time.Duration
	}{
		{"timeout", "setInterval(() => {}, 1000);", "timeout", time.Second},
		{"stdout limit", "process.stdout.write('x'.repeat(17 * 1024 * 1024));", "pdf_parse_failed", 10 * time.Second},
		{"stderr drain", "process.stderr.write('x'.repeat(64 * 1024)); console.log('{}');", "", 10 * time.Second},
		{"stderr malloc failure", "console.error('PDFium malloc failed for 16777216 bytes'); process.exitCode = 1;", "pdf_memory_limit", 10 * time.Second},
		{"single JSON", "console.log('{}'); console.log('{}');", "pdf_parse_failed", 10 * time.Second},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			runtime := pdfWorkerFixture(t, pdfReadStdin+fixture.source)
			ctx, cancel := context.WithTimeout(t.Context(), fixture.timeout)
			defer cancel()
			_, err := runPDFWorker(ctx, runtime, pdfOptions{}, nil)
			if fixture.code == "" && err != nil || fixture.code != "" && Code(err) != fixture.code {
				t.Fatalf("worker error %v, expected %q", err, fixture.code)
			}
		})
	}
}

func TestPDFJobLargeInputPipeFailures(t *testing.T) {
	for _, fixture := range []struct {
		name, source string
		exitCode     uint32
	}{
		{"child exits early", "process.exit(23);", 23},
		{"child exceeds stdout cap", "process.stdout.write(Buffer.alloc(17 * 1024 * 1024, 0x78)); setInterval(() => {}, 1000);", 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			// Consume one byte before acting, leaving most of the frame in the
			// blocked pipe writer. Only the Go host terminates the second child.
			const partialStdin = "import {readSync} from 'node:fs'; if (readSync(0, Buffer.alloc(1), 0, 1, null) !== 1) process.exit(24);\n"
			runtime := pdfWorkerFixture(t, partialStdin+fixture.source)
			s, scope := testTurnService(t)
			const inputBytes = 4 << 20
			writeMediaFixture(t, s, "large.pdf", []byte("%PDF-fixture"), inputBytes)
			waited := false
			s.runPDF = func(ctx context.Context, _ pdfRuntime, options pdfOptions, input []byte) (json.RawMessage, error) {
				if len(input) != inputBytes {
					t.Fatalf("pipe test received %d bytes, want %d", len(input), inputBytes)
				}
				return runWindowsPDF(ctx, runtime, options, input, pdfProcessHooks{
					spawn: userprocess.SpawnAttachedJob,
					wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
						status, err := windows.WaitForSingleObject(proc, timeout)
						if err == nil && status == windows.WAIT_OBJECT_0 {
							waited = true
							var exitCode uint32
							if err := windows.GetExitCodeProcess(proc, &exitCode); err != nil || exitCode != fixture.exitCode {
								t.Errorf("worker exit code = %d, want %d: %v", exitCode, fixture.exitCode, err)
							}
						}
						return status, err
					},
				})
			}
			req := registerMediaFixture(t, s, scope, "blocked-stdin", readPDFTool, "large.pdf")
			acquireWebFixture(t, s, req, req.Fingerprint)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, err := s.NativeReadPDF(ctx, req); Code(err) != "pdf_parse_failed" || !waited {
				t.Fatalf("large-input worker failed to drain with kernel exit confirmation: waited=%t err=%v", waited, err)
			}
			if _, err := s.End(req.ID, "failed", "pdf_parse_failed"); err != nil {
				t.Fatal(err)
			}
			if err := s.ReleaseTurn(scope.Turn, true); err != nil {
				t.Fatal(err)
			}
			assertPDFSlotReusable(t, s, scope)
		})
	}
}

func assertPDFSlotReusable(t *testing.T, s *Service, scope Scope) {
	t.Helper()
	runtime := pdfWorkerFixture(t, pdfReadStdin+"process.stdout.write('{}');")
	s.runPDF = func(ctx context.Context, _ pdfRuntime, options pdfOptions, input []byte) (json.RawMessage, error) {
		return runPDFWorker(ctx, runtime, options, input)
	}
	scope.Turn = "turn-fixture-pdf-next"
	if err := s.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	req := registerMediaFixture(t, s, scope, "next-pdf", readPDFTool, "large.pdf")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	op, err := s.Acquire(ctx, req.ID, req.Fingerprint)
	if err != nil || op.Phase != PhaseRunning {
		t.Fatalf("next PDF could not acquire its slot: %+v %v", op, err)
	}
	if result, err := s.NativeReadPDF(ctx, req); err != nil || string(result) != "{}" {
		t.Fatalf("next PDF failed: %s %v", result, err)
	}
	if _, err := s.End(req.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseTurn(scope.Turn, true); err != nil || s.Status().Busy {
		t.Fatalf("next turn failed to release: %v", err)
	}
}

func TestMediaReadFailureAndRestartRecovery(t *testing.T) {
	for _, tool := range []string{readPDFTool, readImageTool} {
		t.Run(tool, func(t *testing.T) {
			s, scope := testTurnService(t)
			req := registerMediaFixture(t, s, scope, "orphan", tool, "invalid.pdf")
			acquireWebFixture(t, s, req, req.Fingerprint)
			reopened, err := Open(s.root, s.journal, s.id)
			if err != nil {
				t.Fatal(err)
			}
			op := reopened.records[req.ID]
			if op.State != "cancelled" || reopened.blocked {
				t.Fatalf("restart receipt %+v, blocked %t", op, reopened.blocked)
			}
			path := filepath.Join(s.journal, req.ID+".json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(path) })
			if _, err := s.End(req.ID, "completed", ""); err == nil {
				t.Fatal("expected journal write failure")
			}
			if _, err := s.End(req.ID, "completed", ""); err != nil {
				t.Fatalf("duplicate End: %v", err)
			}
			if err := s.ReleaseTurn(scope.Turn, true); err != nil || s.Status().Busy || !s.Status().Ready {
				t.Fatalf("read-only recovery: %v, %+v", err, s.Status())
			}
		})
	}
}

func TestPDFJobEnvironmentAndProcessCount(t *testing.T) {
	runtime := pdfWorkerFixture(t, "import {spawnSync} from 'node:child_process';\n"+pdfReadStdin+`
const child = spawnSync(process.execPath, ['-e', 'process.exit(0)'], {windowsHide: true, timeout: 1000});
console.log(JSON.stringify({keys: Object.keys(process.env).sort(), childRan: child.status === 0}));
`)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result, err := runPDFWorker(ctx, runtime, pdfOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Keys     []string
		ChildRan bool
	}
	if err := json.Unmarshal(result, &report); err != nil {
		t.Fatal(err)
	}
	want := []string{"ASTERHAND_CLAWPDF_URL", "SystemRoot", "TEMP", "TMP"}
	if report.ChildRan || !slices.Equal(report.Keys, want) {
		t.Fatalf("unexpected PDF child environment or process allowance: %+v", report)
	}
}
