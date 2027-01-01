package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// TestHelperModelCatalogProcess acts as a real child OS subprocess when invoked
// with GO_WANT_MODEL_CATALOG_HELPER=1 on Windows.
func TestHelperModelCatalogProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MODEL_CATALOG_HELPER") != "1" {
		return
	}
	mode := os.Getenv("ASTERHAND_HELPER_MODE")
	if marker := os.Getenv("ASTERHAND_HELPER_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("resumed:"+mode), 0600)
	}
	switch mode {
	case "sleep":
		_, _ = fmt.Fprintln(os.Stdout, "HELPER_RESUMED")
		time.Sleep(15 * time.Second)
	default:
		_, _ = fmt.Fprintln(os.Stdout, "HELPER_RESUMED")
	}
	os.Exit(0)
}

func TestWindowsManagedProbeAdmitDenyAndBlockedPipeKill(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows managed process test")
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	marker := filepath.Join(workDir, "resumed.txt")
	helperEnv := append(sanitizedWorkerEnv(),
		"GO_WANT_MODEL_CATALOG_HELPER=1",
		"ASTERHAND_HELPER_MODE=sleep",
		"ASTERHAND_HELPER_MARKER="+marker,
	)

	// Subcase A: AdmitResume rejects before resume -> child must NEVER resume/write marker.
	_, err = spawnManagedProcessWithAdmit(
		selfExe,
		[]string{"-test.run=^TestHelperModelCatalogProcess$"},
		workDir,
		helperEnv,
		func(proc workerProcess, resume func() error) error {
			return errors.New("denied before resume")
		},
	)
	if err == nil {
		t.Fatal("expected admit error")
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("denied child process resumed and wrote marker file %s", marker)
	}

	// Subcase B: AdmitResume allows -> child runs, stdout/stderr pipe readers block until Kill() kills Job & unblocks them.
	proc, err := spawnManagedProcessWithAdmit(
		selfExe,
		[]string{"-test.run=^TestHelperModelCatalogProcess$"},
		workDir,
		helperEnv,
		func(proc workerProcess, resume func() error) error {
			return resume()
		},
	)
	if err != nil {
		t.Fatalf("spawnManagedProcessWithAdmit resume failed: %v", err)
	}

	verifyResumedProbeKill(t, proc)

	// Subcase C: Service.Close propagates ErrProcessStopUnconfirmed from async shutdown probe Kill,
	// and a completed clean Kill still returns nil even if awaitKill's ctx is already expired!
	cleanProbe := newActiveModelProbe(1, harnesses.HarnessCodex, 1, nil)
	cleanProbe.setProc(newFakeProbeProc(nil))
	cleanProbe.killAsync()
	_ = cleanProbe.awaitKill(context.Background())
	expiredCloseCtx, cancelExpired := context.WithCancel(context.Background())
	cancelExpired()
	if got := cleanProbe.awaitKill(expiredCloseCtx); got != nil {
		t.Fatalf("expected already-completed clean stop to return nil even with expired ctx, got %v", got)
	}

	unconfirmedKillStarted := make(chan struct{})
	svc, _, _, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		p := newFakeProbeProc(nil)
		p.killErr = ErrProcessStopUnconfirmed
		if err := admit(p, func() error { return nil }); err != nil {
			return nil, err
		}
		close(unconfirmedKillStarted)
		return p, nil
	}, nil)
	errChC := make(chan error, 1)
	go func() {
		_, cErr := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errChC <- cErr
	}()
	select {
	case <-unconfirmedKillStarted:
	case cErr := <-errChC:
		t.Fatalf("Subcase C failed before probe started: %v", cErr)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Subcase C probe start")
	}
	svc.BeginStop(true, nil)
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	closeErr := svc.Close(closeCtx)
	if !errors.Is(closeErr, ErrProcessStopUnconfirmed) {
		t.Fatalf("expected Service.Close to return ErrProcessStopUnconfirmed when shutdown probe stop fails, got %v", closeErr)
	}

	// Subcase D: Service.Close propagates ErrProcessStopUnconfirmed even if the probe was previously revoked.
	revokedKillStarted := make(chan struct{})
	svcD, hsD, _, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		p := newFakeProbeProc(nil)
		p.killErr = ErrProcessStopUnconfirmed
		if err := admit(p, func() error { return nil }); err != nil {
			return nil, err
		}
		close(revokedKillStarted)
		return p, nil
	}, nil)
	errChD := make(chan error, 1)
	go func() {
		_, dErr := svcD.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errChD <- dErr
	}()
	select {
	case <-revokedKillStarted:
	case dErr := <-errChD:
		t.Fatalf("Subcase D failed before probe started: %v", dErr)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Subcase D probe start")
	}
	flD := false
	if _, uErr := hsD.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &flD}); uErr != nil {
		t.Fatalf("Subcase D UpdatePolicy(false) failed: %v", uErr)
	}
	svcD.mu.Lock()
	activeCountD := len(svcD.modelCatalog.activeProbes)
	stoppingCountD := len(svcD.modelCatalog.stoppingProbes)
	svcD.mu.Unlock()
	if activeCountD != 0 || stoppingCountD < 1 {
		t.Fatalf("expected UpdatePolicy revoke to detach probe into stoppingProbes before BeginStop, active=%d stopping=%d", activeCountD, stoppingCountD)
	}
	svcD.BeginStop(true, nil)
	closeCtxD, cancelD := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelD()
	if errD := svcD.Close(closeCtxD); !errors.Is(errD, ErrProcessStopUnconfirmed) {
		t.Fatalf("expected Service.Close to preserve ErrProcessStopUnconfirmed from previously revoked probe, got %v", errD)
	}

	// Subcase E: Real Windows subprocess with blocked >64KB stdin write inside ProbeModels,
	// cancelled/killed cleanly by BeginStop/Close; verify Write stays blocked until shutdown and unblocks afterward!
	realProcWriteStarted := make(chan struct{})
	realProcWriteDone := make(chan error, 1)
	svcE, _, _, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		rp, sErr := spawnManagedProcessWithAdmit(
			selfExe,
			[]string{"-test.run=^TestHelperModelCatalogProcess$"},
			workDir,
			helperEnv,
			admit,
		)
		if sErr != nil {
			return nil, sErr
		}
		// Fill the Windows anonymous stdin pipe (>64KB against a sleeping child that ignores stdin) so Write blocks in the kernel until Kill closes stdin!
		go func() {
			close(realProcWriteStarted)
			_, wErr := rp.Stdin().Write(make([]byte, 256<<10))
			realProcWriteDone <- wErr
		}()
		return rp, nil
	}, nil)
	realErrCh := make(chan error, 1)
	go func() {
		_, lErr := svcE.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		realErrCh <- lErr
	}()
	select {
	case <-realProcWriteStarted:
	case earlyErr := <-realErrCh:
		t.Fatalf("Subcase E probe exited prematurely before write started: %v", earlyErr)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Subcase E real child process stdin write start")
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case wErr := <-realProcWriteDone:
		t.Fatalf("expected 256KB stdin Write to block before shutdown, completed early with %v", wErr)
	default:
	}
	svcE.BeginStop(true, nil)
	closeCtxE, cancelE := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelE()
	if closeErrE := svcE.Close(closeCtxE); closeErrE != nil {
		t.Fatalf("expected clean Close after killing real Windows probe subprocess with blocked stdin, got %v", closeErrE)
	}
	select {
	case wErr := <-realProcWriteDone:
		if wErr == nil {
			t.Fatal("expected unblocked stdin Write after Kill to return pipe error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked stdin Write did not unblock after Service.Close")
	}
	if realErr := <-realErrCh; !isAutomationCode(realErr, "unavailable") {
		t.Fatalf("expected unavailable after shutdown stopped real Windows subprocess, got %v", realErr)
	}

	// Subcase F: Last waiter cancels -> unconfirmed async Kill after flight exits must STILL be reported by Service.Close!
	lastWaiterProbeStarted := make(chan struct{})
	svcF, _, _, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		p := newFakeProbeProc(nil)
		p.killErr = ErrProcessStopUnconfirmed
		if err := admit(p, func() error { return nil }); err != nil {
			return nil, err
		}
		close(lastWaiterProbeStarted)
		return p, nil
	}, nil)
	ctxF, cancelF := context.WithCancel(context.Background())
	errChF := make(chan error, 1)
	go func() {
		_, fErr := svcF.ListHarnessModels(ctxF, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errChF <- fErr
	}()
	select {
	case <-lastWaiterProbeStarted:
	case fErr := <-errChF:
		t.Fatalf("Subcase F probe failed before start: %v", fErr)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Subcase F probe start")
	}
	cancelF()
	if !isAutomationCode(<-errChF, "cancelled") {
		t.Fatalf("expected cancelled for caller F")
	}
	time.Sleep(60 * time.Millisecond)
	closeCtxF, cancelCloseF := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelCloseF()
	if closeErrF := svcF.Close(closeCtxF); !errors.Is(closeErrF, ErrProcessStopUnconfirmed) {
		t.Fatalf("expected Service.Close to catch ErrProcessStopUnconfirmed from last-waiter-cancelled probe, got %v", closeErrF)
	}

	// Subcase G: Synchronous adapter return of ErrProcessStopUnconfirmed (normal protocol end Kill failing)
	// must also be recorded on probe and reported by Service.Close!
	svcG, _, _, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		p := newFakeProbeProc(nil)
		p.killErr = ErrProcessStopUnconfirmed
		if err := admit(p, func() error { return nil }); err != nil {
			return nil, err
		}
		go func() {
			sc := bufio.NewScanner(p.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64 `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(p.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(p.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					_, _ = fmt.Fprintf(p.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"m1\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
				}
			}
		}()
		return p, nil
	}, nil)
	if _, gErr := svcG.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex}); !isAutomationCode(gErr, "probe_failed") {
		t.Fatalf("expected probe_failed on synchronous unconfirmed Kill, got %v", gErr)
	}
	closeCtxG, cancelCloseG := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelCloseG()
	if closeErrG := svcG.Close(closeCtxG); !errors.Is(closeErrG, ErrProcessStopUnconfirmed) {
		t.Fatalf("expected Service.Close to preserve adapter synchronous ErrProcessStopUnconfirmed, got %v", closeErrG)
	}
}

func verifyResumedProbeKill(t *testing.T, proc workerProcess) {
	t.Helper()
	t.Cleanup(func() { _ = proc.Kill() })
	resumed := make(chan struct{})
	readDone := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(proc.Stdout())
		var lines []string
		for sc.Scan() {
			lines = append(lines, sc.Text())
			if sc.Text() == "HELPER_RESUMED" {
				close(resumed)
			}
		}
		readDone <- strings.Join(lines, "|")
	}()
	errDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, proc.Stderr())
		close(errDone)
	}()

	// Wait for the actual child, not a guess about Windows process startup.
	select {
	case <-resumed:
	case out := <-readDone:
		t.Fatalf("child exited before Kill: %q", out)
	case <-time.After(3 * time.Second):
		t.Fatal("child did not report HELPER_RESUMED")
	}
	if kErr := proc.Kill(); kErr != nil {
		t.Fatalf("Kill failed on managed child process: %v", kErr)
	}
	select {
	case out := <-readDone:
		if !strings.Contains(out, "HELPER_RESUMED") {
			t.Fatalf("expected HELPER_RESUMED output from real child before Kill, got %q", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stdout reader did not unblock after Kill")
	}
	select {
	case <-errDone:
	case <-time.After(3 * time.Second):
		t.Fatal("stderr reader did not unblock after Kill")
	}
}
