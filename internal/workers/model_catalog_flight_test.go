package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestModelCatalogOrdinaryWaiterKeepsRefreshAlive(t *testing.T) {
	started := make(chan *fakeProbeProc, 1)
	spawn := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		proc := newFakeProbeProc(nil)
		if err := admit(proc, func() error { return nil }); err != nil {
			_ = proc.Kill()
			return nil, err
		}
		// Leave stdin blocked so only cancellation can end this probe.
		started <- proc
		return proc, nil
	}
	svc, _, exe, _ := setupModelCatalogHarnessEnv(t, spawn, nil)
	key := modelFlightKey{cache: buildModelCacheKey(harnesses.HarnessCodex, exe, false), isRefresh: true}
	query := func(refresh bool) (context.CancelFunc, <-chan error) {
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() {
			_, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: refresh})
			result <- err
		}()
		return cancel, result
	}
	stopCaller := func(cancel context.CancelFunc, result <-chan error) {
		t.Helper()
		cancel()
		select {
		case err := <-result:
			if !isAutomationCode(err, "cancelled") {
				t.Fatalf("caller cancellation returned %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("caller did not return after cancellation")
		}
	}
	cancelRefresh, refresh := query(true)
	defer cancelRefresh()
	var proc *fakeProbeProc
	select {
	case proc = <-started:
	case err := <-refresh:
		t.Fatalf("refresh failed before launch: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not launch")
	}

	cancelRead, read := query(false)
	defer cancelRead()
	deadline := time.Now().Add(3 * time.Second)
	for {
		svc.mu.Lock()
		f := svc.modelCatalog.flights[key]
		joined := f != nil && f.waiters == 2 && len(svc.modelCatalog.flights) == 1
		svc.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ordinary cache miss did not join the active refresh")
		}
		time.Sleep(time.Millisecond)
	}
	stopCaller(cancelRefresh, refresh)
	svc.mu.Lock()
	f := svc.modelCatalog.flights[key]
	alive := f != nil && f.waiters == 1 && f.flightCtx.Err() == nil
	svc.mu.Unlock()
	if !alive || proc.killCount.Load() != 0 {
		t.Fatal("cancelling the refresh caller stopped a probe still in use")
	}

	stopCaller(cancelRead, read)
	select {
	case <-proc.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("last waiter did not stop the probe")
	}
	select {
	case <-f.done:
	case <-time.After(3 * time.Second):
		t.Fatal("shared probe did not finish")
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.modelCatalog.flights) != 0 || len(svc.modelCatalog.cache) != 0 {
		t.Fatal("cancelled probe left a pending query or cached a result")
	}
}

func TestModelCatalogSingleflightAndCrossViewFIFO(t *testing.T) {
	var launches atomic.Int32
	gate := make(chan struct{})
	codexAdmit := func(exe string, args []string, workdir string, env []string, admit func(workerProcess, func() error) error) (workerProcess, error) {
		launches.Add(1)
		proc := newFakeProbeProc(nil)
		if admit != nil {
			if err := admit(proc, func() error { return nil }); err != nil {
				_ = proc.Kill()
				return nil, err
			}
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
					<-gate
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"userAgent\":\"probe/0.171.0\"}}\n", *req.ID)
				case "account/read":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"requiresOpenaiAuth\":false}}\n", *req.ID)
				case "model/list":
					_, _ = fmt.Fprintf(proc.outW, "{\"id\":%d,\"result\":{\"data\":[{\"model\":\"gpt-6.2-sol\",\"isDefault\":true}],\"nextCursor\":null}}\n", *req.ID)
				}
			}
		}()
		return proc, nil
	}

	svc, _, _, _ := setupModelCatalogHarnessEnv(t, codexAdmit, nil)
	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	errChHidden := make(chan error, 1)

	go func() {
		_, err := svc.ListHarnessModels(ctx1, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errCh1 <- err
	}()
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
		errCh2 <- err
	}()
	// Cross-view request (include_hidden=true) must queue on per-harness FIFO slot rather than failing capacity!
	go func() {
		_, err := svc.ListHarnessModels(context.Background(), HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
		errChHidden <- err
	}()

	time.Sleep(40 * time.Millisecond)
	cancel1() // Cancelling caller 1 must not abort shared probe for caller 2 or queued hidden view!
	if err := <-errCh1; err == nil {
		t.Fatal("expected cancelled caller 1 to fail")
	}
	close(gate)
	if err := <-errCh2; err != nil {
		t.Fatalf("caller 2 failed after caller 1 cancel: %v", err)
	}
	if err := <-errChHidden; err != nil {
		t.Fatalf("cross-view include_hidden failed instead of FIFO queuing: %v", err)
	}
	if got := launches.Load(); got != 2 {
		t.Fatalf("expected 1 singleflight probe for visible + 1 queued probe for hidden = 2 launches, got %d", got)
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
		rf := svc.modelCatalog.flights[modelFlightKey{cache: normalKey, isRefresh: true}]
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
		nf := svc.modelCatalog.flights[modelFlightKey{cache: normalKey, isRefresh: false}]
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
