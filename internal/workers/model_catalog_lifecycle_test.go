package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestModelCatalogUnconfirmedStopNotCached(t *testing.T) {
	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		proc.killErr = ErrProcessStopUnconfirmed
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				return nil, err
			}
		}
		go func() {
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
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-6.2-sol\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
					return
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err == nil {
		t.Fatal("expected error when Kill returns ErrProcessStopUnconfirmed")
	}
	svc.mu.Lock()
	cacheLen := len(svc.modelCatalog.cache)
	svc.mu.Unlock()
	if cacheLen != 0 {
		t.Fatalf("unconfirmed stop must not cache result, cacheLen=%d", cacheLen)
	}
}

func TestModelCatalogUpdatePolicyThreeWindows(t *testing.T) {
	// Window 1: Revocation while child is suspended in AdmitResume -> child never resumes!
	t.Run("suspended_revocation_blocks_resume", func(t *testing.T) {
		enteredAdmit := make(chan struct{})
		releaseAdmit := make(chan struct{})
		var resumed atomic.Bool
		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			proc := newFakeProbeProc(nil)
			close(enteredAdmit)
			<-releaseAdmit
			if err := admit(proc, func() error {
				resumed.Store(true)
				return nil
			}); err != nil {
				_ = proc.Kill()
				return nil, err
			}
			return proc, nil
		}
		svc, hs, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			errCh <- err
		}()
		<-enteredAdmit
		fl := false
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl}); err != nil {
			t.Fatal(err)
		}
		close(releaseAdmit)
		if err := <-errCh; err == nil {
			t.Fatal("expected error when revoked while suspended")
		}
		if resumed.Load() {
			t.Fatal("process resumed despite revocation in AdmitResume")
		}
	})

	// Window 2: Hung stdin write unblocked quickly by BeginStop/Close async Kill!
	t.Run("blocked_stdin_unblocked_by_shutdown", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("managed process kill-on-close check runs on Windows")
		}
		writingStarted := make(chan struct{})
		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			proc := newFakeProbeProc(nil)
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
			// Never read proc.inR so proc.inW.Write blocks synchronously until Kill closes it!
			close(writingStarted)
			return proc, nil
		}
		svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			errCh <- err
		}()
		<-writingStarted
		time.Sleep(20 * time.Millisecond)

		start := time.Now()
		if !svc.BeginStop(true, nil) {
			t.Fatal("BeginStop should succeed")
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := svc.Close(closeCtx); err != nil {
			t.Fatalf("Close timed out or failed: %v", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("shutdown took too long unblocking stdin write: %v", time.Since(start))
		}
		if err := <-errCh; err == nil {
			t.Fatal("expected aborted probe error on shutdown")
		}
	})

	// Window 3: Held OnRevokeWorker callback + rapid disable/re-enable while new-epoch probe IS actively running ->
	// old-epoch probe discarded, and releasing the held revoke callback must NOT kill the actively running new-epoch probe or evict its cache!
	t.Run("held_revoke_callback_and_rapid_reenable", func(t *testing.T) {
		oldProbeStarted := make(chan struct{})
		oldProbeCanReply := make(chan struct{})
		newProbeInFlight := make(chan struct{})
		newProbeCanReply := make(chan struct{})
		var probeSeq atomic.Int32

		codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
			seq := probeSeq.Add(1)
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
						if seq == 1 {
							close(oldProbeStarted)
							<-oldProbeCanReply
						} else if seq == 2 {
							close(newProbeInFlight)
							<-newProbeCanReply
						}
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
					case "account/read":
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
					case "model/list":
						modelName := fmt.Sprintf("model-seq-%d", seq)
						_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":%q,\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID, modelName)
					}
				}
			}()
			return proc, nil
		}

		svc, hs, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
		revokeEntered := make(chan struct{})
		revokeRelease := make(chan struct{})
		origRevoke := hs.OnRevokeWorker
		hs.OnRevokeWorker = func(id string) {
			close(revokeEntered)
			<-revokeRelease
			origRevoke(id)
		}

		oldErrCh := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			oldErrCh <- err
		}()
		<-oldProbeStarted

		// Disable (blocks inside held OnRevokeWorker callback), then rapidly re-enable from another goroutine.
		fl := false
		tr := true
		disableDone := make(chan error, 1)
		go func() {
			_, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &fl})
			disableDone <- err
		}()
		<-revokeEntered
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, CollabWorkerEnabled: &tr}); err != nil {
			t.Fatalf("re-enable failed: %v", err)
		}
		// Let old probe finish & attempt publish BEFORE revoke callback releases.
		close(oldProbeCanReply)
		if err := <-oldErrCh; err == nil {
			t.Fatal("expected late old-epoch probe to be rejected instead of publishing")
		}

		// Launch new-epoch probe AND pause it mid-flight, THEN release the delayed revoke callback!
		newResCh := make(chan struct {
			cat HarnessModelCatalog
			err error
		}, 1)
		go func() {
			c, e := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
			newResCh <- struct {
				cat HarnessModelCatalog
				err error
			}{cat: c, err: e}
		}()
		<-newProbeInFlight
		close(revokeRelease)
		if dErr := <-disableDone; dErr != nil {
			t.Fatal(dErr)
		}
		close(newProbeCanReply)
		res := <-newResCh
		if res.err != nil {
			t.Fatalf("actively running new-epoch probe was wrongly killed by delayed revoke: %v", res.err)
		}
		if res.cat.DefaultModel != "model-seq-2" {
			t.Fatalf("expected new-epoch model-seq-2, got %q", res.cat.DefaultModel)
		}
		// Calling RevokeWorkerHarness directly while enabled at current epoch must also keep new-epoch cache intact.
		svc.RevokeWorkerHarness(harnesses.HarnessCodex)
		cachedCat, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		if err != nil || !cachedCat.Cached || cachedCat.DefaultModel != "model-seq-2" {
			t.Fatalf("expected re-enabled epoch cache preserved across stale RevokeWorkerHarness, got cat=%+v err=%v", cachedCat, err)
		}
	})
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
