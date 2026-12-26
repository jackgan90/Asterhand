//go:build windows

package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
	"golang.org/x/sys/windows"
)

type PDFProcessHooks struct {
	Spawn func(userprocess.SpawnConfig) (userprocess.SpawnResult, error)
	Wait  func(windows.Handle, uint32) (uint32, error)
}

func RunPDFWorker(ctx context.Context, runtime PDFRuntime, options contract.PDFOptions, input []byte) (json.RawMessage, error) {
	return RunWindowsPDF(ctx, runtime, options, input, PDFProcessHooks{
		Spawn: userprocess.SpawnAttachedJob,
		Wait:  windows.WaitForSingleObject,
	})
}

func newPDFJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
		windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = 1
	limits.ProcessMemoryLimit = contract.MaxPDFProcessMemoryBytes
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func RunWindowsPDF(ctx context.Context, runtime PDFRuntime, options contract.PDFOptions, input []byte, hooks PDFProcessHooks) (json.RawMessage, error) {
	job, err := newPDFJob()
	if err != nil {
		return nil, contract.Fail("pdf_runtime_unavailable")
	}
	defer windows.CloseHandle(job)

	var pipes [3][2]*os.File
	for i := range pipes {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, contract.Fail("pdf_runtime_unavailable")
		}
		pipes[i] = [2]*os.File{r, w}
		defer r.Close()
		defer w.Close()
	}

	terminate := func() { _ = userprocess.TerminateAndWaitJob(job, 1, 0, 0) }
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		terminate()
	})
	defer func() {
		if !stop() {
			<-cancelled
		}
	}()

	temp := os.TempDir()
	if ctx.Err() != nil {
		return nil, ContextError(ctx)
	}
	res, spawnErr := hooks.Spawn(userprocess.SpawnConfig{
		Job: job, Executable: runtime.Node, WorkingDir: temp,
		CommandLine: windows.ComposeCommandLine([]string{runtime.Node, "--max-old-space-size=256", runtime.Worker}),
		Environment: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + temp, "TMP=" + temp,
			"ASTERHAND_CLAWPDF_URL=" + runtime.ClawpdfURL},
		Stdin: windows.Handle(pipes[0][0].Fd()), Stdout: windows.Handle(pipes[1][1].Fd()), Stderr: windows.Handle(pipes[2][1].Fd()),
		AdmitResume: func(resume func() error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return resume()
		},
	})
	if res.Process != 0 {
		defer windows.CloseHandle(res.Process)
	}
	if spawnErr != nil || res.Process == 0 || ctx.Err() != nil {
		terminate()
		if res.Process != 0 {
			waitPDFExit(hooks.Wait, res.Process, terminate)
		}
		if err := ContextError(ctx); err != nil {
			return nil, err
		}
		return nil, contract.Fail("pdf_runtime_unavailable")
	}

	// Drop the parent's copies of the child ends so exit closes every pipe.
	_ = pipes[0][0].Close()
	_ = pipes[1][1].Close()
	_ = pipes[2][1].Close()
	return exchangePDF(ctx, options, input, pipes[0][1], pipes[1][0], pipes[2][0], res.Process, hooks.Wait, terminate)
}

func waitPDFExit(wait func(windows.Handle, uint32) (uint32, error), process windows.Handle, terminate func()) {
	for {
		status, err := wait(process, windows.INFINITE)
		if err == nil && status == windows.WAIT_OBJECT_0 {
			return
		}
		// The process handle is owned here. Keep the slot if the kernel
		// cannot confirm exit, and retry without spinning on a wait error.
		terminate()
		time.Sleep(10 * time.Millisecond)
	}
}

func exchangePDF(ctx context.Context, options contract.PDFOptions, input []byte, stdin, stdout, stderr *os.File,
	process windows.Handle, wait func(windows.Handle, uint32) (uint32, error), terminate func()) (json.RawMessage, error) {
	header, _ := json.Marshal(options)
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(header)))
	inputDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(stdin, io.MultiReader(bytes.NewReader(size[:]), bytes.NewReader(header), bytes.NewReader(input)))
		_ = stdin.Close()
		if err != nil {
			terminate()
		}
		inputDone <- err
	}()
	diagnosticDone := make(chan []byte, 1)
	go func() {
		diagnostic, err := io.ReadAll(io.LimitReader(stderr, maxPDFDiagnosticBytes))
		if err == nil {
			_, err = io.Copy(io.Discard, stderr)
		}
		if err != nil {
			terminate()
		}
		diagnosticDone <- diagnostic
	}()

	output, err := io.ReadAll(io.LimitReader(stdout, maxPDFOutputBytes+1))
	if err != nil || len(output) > maxPDFOutputBytes {
		terminate()
	}
	waitPDFExit(wait, process, terminate)
	inputErr, diagnostic := <-inputDone, <-diagnosticDone
	if ctxErr := ContextError(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	var exitCode uint32
	exitErr := windows.GetExitCodeProcess(process, &exitCode)
	if pdfMemoryFailure(exitCode, diagnostic) {
		return nil, contract.Fail("pdf_memory_limit")
	}
	if err != nil || inputErr != nil || exitErr != nil || exitCode != 0 || len(output) > maxPDFOutputBytes {
		return nil, contract.Fail("pdf_parse_failed")
	}
	return decodePDFOutput(output)
}

func pdfMemoryFailure(exitCode uint32, diagnostic []byte) bool {
	switch exitCode {
	case 0xc0000017, 0xc000012d: // STATUS_NO_MEMORY and STATUS_COMMITMENT_LIMIT
		return true
	}
	message := strings.ToLower(string(diagnostic))
	return strings.Contains(message, "out of memory") || strings.Contains(message, "allocation failed") ||
		strings.Contains(message, "malloc failed") || strings.Contains(message, "commitment limit")
}

func decodePDFOutput(output []byte) (json.RawMessage, error) {
	output = bytes.TrimSpace(output)
	var status struct {
		Error string `json:"error"`
	}
	if len(output) == 0 || output[0] != '{' || !utf8.Valid(output) || json.Unmarshal(output, &status) != nil {
		return nil, contract.Fail("pdf_parse_failed")
	}
	switch status.Error {
	case "":
		return json.RawMessage(output), nil
	case "pdf_password_required", "pdf_memory_limit", "pdf_runtime_unavailable":
		return nil, contract.Fail(status.Error)
	default:
		return nil, contract.Fail("pdf_parse_failed")
	}
}
