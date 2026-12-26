//go:build windows

package media

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
	"golang.org/x/sys/windows"
)

const pdfReadStdin = "for await (const chunk of process.stdin) { /* drain the frame */ }\n"

func pdfWorkerFixture(t *testing.T, body string) PDFRuntime {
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
	return PDFRuntime{Node: node, Worker: worker, ClawpdfURL: "file:///fixture"}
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
	if output, err := RunPDFWorker(ctx, runtime, contract.PDFOptions{}, []byte("%PDF-fixture")); contract.Code(err) != "pdf_memory_limit" {
		t.Fatalf("process memory limit: %s %v", output, err)
	}
}

func TestPDFJobWaitOnSpawnFailure(t *testing.T) {
	runtime := pdfWorkerFixture(t, "throw new Error('must remain suspended');")
	var created windows.Handle
	var waited bool
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := RunWindowsPDF(ctx, runtime, contract.PDFOptions{}, nil, PDFProcessHooks{
		Spawn: func(cfg userprocess.SpawnConfig) (userprocess.SpawnResult, error) {
			cfg.AdmitResume = func(func() error) error { return nil }
			res, err := userprocess.SpawnAttachedJob(cfg)
			created = res.Process
			if err != nil {
				t.Errorf("could not create suspended fixture: %v", err)
			}
			return res, errors.New("failure after process creation")
		},
		Wait: func(proc windows.Handle, timeout uint32) (uint32, error) {
			waited = true
			status, err := windows.WaitForSingleObject(proc, timeout)
			if proc != created || timeout != windows.INFINITE || status != windows.WAIT_OBJECT_0 || err != nil {
				t.Errorf("missing kernel proof: status %d, error %v", status, err)
			}
			return status, err
		},
	})
	if contract.Code(err) != "pdf_runtime_unavailable" || created == 0 || !waited {
		t.Fatalf("cleanup did not own the child handle: created=%t waited=%t err=%v", created != 0, waited, err)
	}
	if _, err := windows.WaitForSingleObject(created, 0); !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("process handle remained open: %v", err)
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
			_, err := RunPDFWorker(ctx, runtime, contract.PDFOptions{}, nil)
			if fixture.code == "" && err != nil || fixture.code != "" && contract.Code(err) != fixture.code {
				t.Fatalf("worker error %v, expected %q", err, fixture.code)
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
	result, err := RunPDFWorker(ctx, runtime, contract.PDFOptions{}, nil)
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
