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
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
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

	readDone := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(proc.Stdout())
		var lines []string
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}
		readDone <- strings.Join(lines, "|")
	}()
	errDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, proc.Stderr())
		close(errDone)
	}()

	time.Sleep(150 * time.Millisecond)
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
	activeCountD := len(svcD.activeProbes)
	stoppingCountD := len(svcD.stoppingProbes)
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

func TestModelCatalogRefreshDoesNotClobberNormalFlight(t *testing.T) {
	normalStarted := make(chan struct{})
	normalRelease := make(chan struct{})
	var normalSpawns atomic.Int32
	var hiddenRefreshSpawns atomic.Int32

	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64          `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					var p struct {
						IncludeHidden bool `json:"includeHidden"`
					}
					_ = json.Unmarshal(req.Params, &p)
					if !p.IncludeHidden {
						if normalSpawns.Add(1) == 1 {
							close(normalStarted)
							<-normalRelease
						}
					} else {
						hiddenRefreshSpawns.Add(1)
					}
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-shared\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
				}
			}
		}()
		return proc, nil
	}

	svc, hs, exePath, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	_ = hs
	normalKey := buildModelCacheKey(harnesses.HarnessCodex, exePath, false)

	// 1. Normal call A starts probing and holds codex per-harness slot.
	resA := make(chan error, 1)
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		resA <- err
	}()
	select {
	case <-normalStarted:
	case errA := <-resA:
		t.Fatalf("flight A failed before model/list started: %v", errA)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for flight A to start")
	}

	// 2. Refresh call B queues on the same key while A is still in-flight; wait deterministically until B is registered!
	ctxB, cancelB := context.WithCancel(context.Background())
	resB := make(chan error, 1)
	go func() {
		_, err := svc.ListHarnessModels(ctxB, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true})
		resB <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		svc.mu.Lock()
		rf := svc.modelFlights[modelFlightKey{cache: normalKey, isRefresh: true}]
		svc.mu.Unlock()
		if rf != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for refresh flight B to enqueue")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancelB()
	if errB := <-resB; !isAutomationCode(errB, "cancelled") {
		t.Fatalf("expected B cancelled, got %v", errB)
	}

	// 3. Normal call C must deterministically join running flight A (waiters == 2 BEFORE releasing A!).
	type resPair struct {
		cat HarnessModelCatalog
		err error
	}
	resC := make(chan resPair, 1)
	go func() {
		catC, errC := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		resC <- resPair{cat: catC, err: errC}
	}()
	deadline = time.Now().Add(2 * time.Second)
	for {
		svc.mu.Lock()
		nf := svc.modelFlights[modelFlightKey{cache: normalKey, isRefresh: false}]
		joined := nf != nil && nf.waiters >= 2
		svc.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for C to join A's singleflight while A was in-flight")
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(normalRelease)
	if errA := <-resA; errA != nil {
		t.Fatalf("flight A failed: %v", errA)
	}
	select {
	case outC := <-resC:
		if outC.err != nil {
			t.Fatalf("caller C failed: %v", outC.err)
		}
		if outC.cat.DefaultModel != "gpt-shared" || normalSpawns.Load() != 1 || hiddenRefreshSpawns.Load() != 0 {
			t.Fatalf("expected C to join A with 1 total spawn, spawns=%d cat=%+v", normalSpawns.Load(), outC.cat)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for C result")
	}
}

func TestModelCatalogManualPathSwapLastCallerCancelAndErrorPrecedence(t *testing.T) {
	// 1. Last caller cancels queued flight -> queued flight never cold-starts after blocker finishes.
	blockerStarted := make(chan struct{})
	blockerRelease := make(chan struct{})
	var hiddenSpawned atomic.Int32

	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
			for sc.Scan() {
				var req struct {
					ID     *int64          `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
				}
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					var p struct {
						IncludeHidden bool `json:"includeHidden"`
					}
					_ = json.Unmarshal(req.Params, &p)
					if !p.IncludeHidden {
						close(blockerStarted)
						<-blockerRelease
					} else {
						hiddenSpawned.Add(1)
					}
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-6.2-sol\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
				}
			}
		}()
		return proc, nil
	}

	svc, hs, exeA, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	visDone := make(chan error, 1)
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: false})
		visDone <- err
	}()
	<-blockerStarted

	hidCtx, hidCancel := context.WithCancel(context.Background())
	hidDone := make(chan error, 1)
	go func() {
		_, err := svc.ListHarnessModels(hidCtx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
		hidDone <- err
	}()
	time.Sleep(40 * time.Millisecond)
	hidCancel()
	if err := <-hidDone; !isAutomationCode(err, "cancelled") {
		t.Fatalf("expected cancelled for hidden request, got %v", err)
	}
	close(blockerRelease)
	if err := <-visDone; err != nil {
		t.Fatalf("blocker failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if hiddenSpawned.Load() != 0 {
		t.Fatalf("expected cancelled queued hidden flight NOT to cold-start, spawned=%d", hiddenSpawned.Load())
	}

	// 2. Stale ManualPath A blocked on epoch change across disable + path B + re-enable!
	exeB := filepath.Join(filepath.Dir(exeA), "codex-b.exe")
	_ = os.WriteFile(exeB, []byte("codex-b"), 0600)
	fl, tr := false, true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl}); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr, ManualPath: &exeB}); err != nil {
		t.Fatal(err)
	}
	var snapB harnesses.WorkerPolicySnapshot
	_ = hs.WithWorkerPolicySnapshot(harnesses.HarnessCodex, func(s harnesses.WorkerPolicySnapshot) error { snapB = s; return nil })
	oldFlight := &modelProbeFlight{startEpoch: snapB.Epoch - 1, manualPath: exeA, waiters: 1, flightCtx: context.Background()}
	ap := newActiveModelProbe(999, harnesses.HarnessCodex, oldFlight.startEpoch, func() {})
	var resumedB atomic.Bool
	if err := svc.admitModelProbeResume(harnesses.HarnessCodex, oldFlight, context.Background(), ap, newFakeProbeProc(nil), func() error {
		resumedB.Store(true)
		return nil
	}); err == nil || resumedB.Load() {
		t.Fatalf("expected stale ManualPath A + old epoch rejected in AdmitResume, err=%v resumed=%v", err, resumedB.Load())
	}

	// 3. Post-deadline result from ProbeModels must NOT publish/cache ready!
	slowSvc, slowHs, slowExe, _ := setupModelCatalogHarnessEnv(t, func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		p := newFakeProbeProc(nil)
		_ = admit(p, func() error { return nil })
		return p, nil
	}, nil)
	var slowSnap harnesses.WorkerPolicySnapshot
	_ = slowHs.WithWorkerPolicySnapshot(harnesses.HarnessCodex, func(s harnesses.WorkerPolicySnapshot) error { slowSnap = s; return nil })
	expiredCtx, expiredCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expiredCancel()
	cat, cErr := slowSvc.commitModelProbeOutcome(harnesses.HarnessCodex, buildModelCacheKey(harnesses.HarnessCodex, slowExe, false), &modelProbeFlight{startEpoch: slowSnap.Epoch, manualPath: slowSnap.ManualPath, waiters: 1}, expiredCtx, HarnessModelCatalog{Status: "ready", Models: []HarnessModelInfo{{ID: "m1"}}}, time.Now())
	if !isAutomationCode(cErr, "probe_timeout") || len(cat.Models) != 0 {
		t.Fatalf("expected post-deadline commit rejected as probe_timeout, got err=%v cat=%+v", cErr, cat)
	}

	// 4. Stopping node with already-cancelled ctx must prefer unavailable over cancelled.
	svc.BeginStop(true, nil)
	preCancelled, preCancelFn := context.WithCancel(context.Background())
	preCancelFn()
	_, err := svc.ListHarnessModels(preCancelled, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if !isAutomationCode(err, "unavailable") {
		t.Fatalf("expected unavailable on stopping node even with cancelled caller ctx, got %v", err)
	}
}

func TestCodexAndClaudeStrictSchemaAndStderrOrdering(t *testing.T) {
	var acctPayload atomic.Value
	acctPayload.Store(`{"requiresOpenaiAuth":false}`)
	var initPayload atomic.Value
	initPayload.Store(`{"userAgent":"probe/0.171.0"}`)
	var listPayload atomic.Value
	listPayload.Store(`{"data":[{"model":"gpt-6.2-sol","isDefault":true}],"nextCursor":null}`)

	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			defer proc.Kill()
			sc := bufio.NewScanner(proc.inR)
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
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, initPayload.Load().(string))
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, acctPayload.Load().(string))
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":%s}\n", *req.ID, listPayload.Load().(string))
				}
			}
		}()
		return proc, nil
	}

	var claudeMode atomic.Value
	claudeMode.Store("missing_req_id")
	claudeAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			sc := bufio.NewScanner(proc.inR)
			if sc.Scan() {
				switch claudeMode.Load().(string) {
				case "missing_req_id":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"sonnet"}]}}}`+"\n")
					_ = proc.outW.Close()
				case "unknown_subtype":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"weird","request_id":"ctrl_probe_1","response":{"models":[{"value":"sonnet"}]}}}`+"\n")
					_ = proc.outW.Close()
				case "missing_models":
					_, _ = io.WriteString(proc.outW, `{"type":"control_response","response":{"subtype":"success","request_id":"ctrl_probe_1","response":{"claude_code_version":"2.1.330"}}}`+"\n")
					_ = proc.outW.Close()
				case "delayed_stderr_login":
					_ = proc.outW.Close()
					time.Sleep(40 * time.Millisecond)
					_, _ = io.WriteString(proc.errW, "Please run /login\n")
					_ = proc.errW.Close()
				}
			}
			_ = proc.Kill()
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, claudeAdmit)

	// Populate valid Codex cache first.
	cat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil || cat.DefaultModel != "gpt-6.2-sol" {
		t.Fatalf("seed codex cache failed: %v", err)
	}
	// Missing account key in refresh -> must fail with probe_failed AND preserve existing cache!
	acctPayload.Store(`{"requiresOpenaiAuth":true}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for missing account field, got %v", err)
	}
	cached, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil || !cached.Cached || cached.DefaultModel != "gpt-6.2-sol" {
		t.Fatalf("missing account parse error wrongly evicted valid cache: cat=%+v err=%v", cached, err)
	}
	// account:false -> probe_failed
	acctPayload.Store(`{"requiresOpenaiAuth":true,"account":false}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for non-object account, got %v", err)
	}
	// Legacy id-only without confirmed dispatchable model field -> probe_failed.
	acctPayload.Store(`{"requiresOpenaiAuth":false}`)
	listPayload.Store(`{"data":[{"id":"native-only"}],"nextCursor":null}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed when only id is present without model, got %v", err)
	}
	// Empty model ID -> probe_failed
	listPayload.Store(`{"data":[{}],"nextCursor":null}`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for empty model ID, got %v", err)
	}
	// Null initialize result -> probe_failed
	initPayload.Store(`null`)
	if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true}); !isAutomationCode(err, "probe_failed") {
		t.Fatalf("expected probe_failed for null initialize result, got %v", err)
	}

	// Claude checks
	for _, badMode := range []string{"missing_req_id", "unknown_subtype", "missing_models"} {
		claudeMode.Store(badMode)
		if _, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true}); !isAutomationCode(err, "probe_failed") {
			t.Fatalf("claude mode %s expected probe_failed, got %v", badMode, err)
		}
	}
	claudeMode.Store("delayed_stderr_login")
	claudeLogin, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode, Refresh: true})
	if err != nil || claudeLogin.Status != "login_required" {
		t.Fatalf("expected login_required even when stderr flushes after stdout EOF, got cat=%+v err=%v", claudeLogin, err)
	}

	// Early stdin close before Write completes after stderr /login -> login_required.
	claudePreWriteAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		go func() {
			_, _ = io.WriteString(proc.errW, "Please run /login\n")
			_ = proc.errW.Close()
			_ = proc.inR.Close()
			_ = proc.outW.Close()
		}()
		return proc, nil
	}
	svcPreWrite, _, _, _ := setupModelCatalogHarnessEnv(t, nil, claudePreWriteAdmit)
	preWriteCat, err := svcPreWrite.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode})
	if err != nil || preWriteCat.Status != "login_required" {
		t.Fatalf("expected login_required on early stdin close with stderr auth marker, got cat=%+v err=%v", preWriteCat, err)
	}
}

func TestFitModelCatalogBudgetExactBoundsAndOversizedDefault(t *testing.T) {
	// 1. Oversized top-level DefaultModel string + oversized default item must NOT wipe normal models.
	models := []HarnessModelInfo{
		{ID: "huge-default-id-" + strings.Repeat("d", 46000), IsDefault: true},
		{ID: "gpt-visible-ok", DisplayName: "Visible OK"},
		{ID: "gpt-hidden-ok", Hidden: true},
	}
	fitted := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           "huge-default-id-" + strings.Repeat("d", 46000),
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Use listed ids.",
		Models:                 models,
	})
	if b, _ := json.Marshal(fitted); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("fitted oversized catalog exceeded 44 KiB: %d", len(b))
	}
	if fitted.DefaultModel != "" || !fitted.Truncated {
		t.Fatalf("expected oversized default cleared cleanly, got %+v", fitted)
	}
	if len(fitted.Models) != 2 || fitted.Models[0].ID != "gpt-visible-ok" {
		t.Fatalf("expected normal non-default models preserved, got %+v", fitted.Models)
	}

	// 1b. 24,000-byte default ID appearing in both DefaultModel and item.ID (sum > 44 KiB) must drop BOTH cleanly
	//     for three-way consistency (DefaultModel=="", no item with IsDefault:true, and DefaultModelDropped warning).
	def24K := "def-24k-" + strings.Repeat("d", 24000)
	consCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           def24K,
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: def24K, IsDefault: true},
			{ID: "small-visible-model"},
		},
	})
	if b, _ := json.Marshal(consCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("24K catalog exceeded 44 KiB: %d", len(b))
	}
	if consCat.DefaultModel != "" {
		t.Fatalf("expected DefaultModel cleared, got len=%d", len(consCat.DefaultModel))
	}
	for _, m := range consCat.Models {
		if m.IsDefault {
			t.Fatalf("expected NO item with is_default=true when top-level default_model was omitted, got %+v", m)
		}
	}
	if len(consCat.Models) != 1 || consCat.Models[0].ID != "small-visible-model" {
		t.Fatalf("expected small-visible-model kept cleanly, got %+v", consCat.Models)
	}

	// 1d. 50,000-byte unrelated Version string with short DefaultModel ("gpt-6.2-sol") must trim Version
	//     and KEEP both DefaultModel and the IsDefault item intact.
	verCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		Version:                strings.Repeat("v", 50000),
		DefaultModel:           "gpt-6.2-sol",
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: "gpt-6.2-sol", IsDefault: true},
			{ID: "gpt-other"},
		},
	})
	if b, _ := json.Marshal(verCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("50K version catalog exceeded 44 KiB: %d", len(b))
	}
	if verCat.DefaultModel != "gpt-6.2-sol" || len(verCat.Models) != 2 || !verCat.Models[0].IsDefault {
		t.Fatalf("oversized version wrongly wiped valid default_model/default item: %+v", verCat)
	}

	// 1e. 44,500-byte Version (shell fits under 45,056) + 1,024-byte default display_name must trim Version first
	//     and preserve BOTH default_model and the default item!
	ver44K := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		Version:                strings.Repeat("v", 44500),
		DefaultModel:           "gpt-6.2-sol",
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: "gpt-6.2-sol", DisplayName: strings.Repeat("N", 1024), IsDefault: true},
			{ID: "gpt-other"},
		},
	})
	if b, _ := json.Marshal(ver44K); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("44.5K version catalog exceeded 44 KiB: %d", len(b))
	}
	if ver44K.DefaultModel != "gpt-6.2-sol" || len(ver44K.Models) != 2 || !ver44K.Models[0].IsDefault {
		t.Fatalf("44.5K version wrongly wiped valid default_model/default item: %+v", ver44K)
	}

	// 1c. truncateModelCatalogText must strictly stay <= max bytes for both ASCII and multi-byte UTF-8.
	ascii241 := strings.Repeat("a", 241)
	if out := truncateModelCatalogText(ascii241, maxModelDescBytes); len(out) > maxModelDescBytes || !strings.HasSuffix(out, "...") {
		t.Fatalf("ASCII truncateModelCatalogText exceeded %d bytes: len=%d out=%q", maxModelDescBytes, len(out), out)
	}
	utf8Over := strings.Repeat("你", 100)
	if out := truncateModelCatalogText(utf8Over, maxModelDescBytes); len(out) > maxModelDescBytes || !strings.HasSuffix(out, "...") {
		t.Fatalf("UTF-8 truncateModelCatalogText exceeded %d bytes: len=%d", maxModelDescBytes, len(out))
	}

	// 2. Many normal models pushing right against 44 KiB boundary must never exceed 44 KiB even with NextStep suffix.
	many := make([]HarnessModelInfo, 0, 1200)
	for i := 0; i < 1200; i++ {
		many = append(many, HarnessModelInfo{ID: fmt.Sprintf("model-%04d-%s", i, strings.Repeat("x", 30)), IsDefault: i == 0})
	}
	exact := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:    harnesses.HarnessCodex,
		Status:       "ready",
		DefaultModel: many[0].ID,
		NextStep:     "Choose model id.",
		Models:       many,
	})
	if b, _ := json.Marshal(exact); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("expected hard <= 44 KiB ceiling, got %d", len(b))
	}
	if !exact.Truncated || len(exact.Models) == 0 {
		t.Fatalf("expected truncated non-empty fit, got truncated=%v len=%d", exact.Truncated, len(exact.Models))
	}

	// 3. Huge login_required message must also be bounded within 44 KiB.
	loginCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID: harnesses.HarnessClaudeCode,
		Status:    "login_required",
		Message:   strings.Repeat("auth-error-", 6000),
	})
	if b, _ := json.Marshal(loginCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("login_required exceeded 44 KiB ceiling: %d", len(b))
	}
}

func isAutomationCode(err error, code string) bool {
	var ae *automation.Error
	return errors.As(err, &ae) && ae.Code == code
}
