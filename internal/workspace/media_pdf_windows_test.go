//go:build windows

package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/workspace/media"
	"golang.org/x/sys/windows"
)

const pdfReadStdin = "for await (const chunk of process.stdin) { /* drain the frame */ }\n"

func pdfWorkerFixture(t *testing.T, body string) media.PDFRuntime {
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
	return media.PDFRuntime{Node: node, Worker: worker, ClawpdfURL: "file:///fixture"}
}

func TestPDFJobExitProofHoldsSchedulerSlots(t *testing.T) {
	s, scope := testTurnService(t)
	runtime := pdfWorkerFixture(t, pdfReadStdin+"setInterval(() => {}, 1000);")
	launched, exiting, allowProof := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allowProof) })
	t.Cleanup(unblock)
	s.runPDF = func(ctx context.Context, _ pdfRuntime, options pdfOptions, input []byte) (json.RawMessage, error) {
		return media.RunWindowsPDF(ctx, runtime, options, input, media.PDFProcessHooks{
			Spawn: func(cfg userprocess.SpawnConfig) (userprocess.SpawnResult, error) {
				res, err := userprocess.SpawnAttachedJob(cfg)
				if err != nil {
					t.Errorf("spawn: %v", err)
				}
				close(launched)
				return res, err
			},
			Wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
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

func TestPDFJobLargeInputPipeFailures(t *testing.T) {
	for _, fixture := range []struct {
		name, source string
		exitCode     uint32
	}{
		{"child exits early", "process.exit(23);", 23},
		{"child exceeds stdout cap", "process.stdout.write(Buffer.alloc(17 * 1024 * 1024, 0x78)); setInterval(() => {}, 1000);", 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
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
				return media.RunWindowsPDF(ctx, runtime, options, input, media.PDFProcessHooks{
					Spawn: userprocess.SpawnAttachedJob,
					Wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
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
		return media.RunPDFWorker(ctx, runtime, options, input)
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
