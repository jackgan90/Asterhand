//go:build windows

package contexts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestSQLiteHotJournalHeaderAndSafeMirrorCleanup(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=PERSIST; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-persist', '["file:///F:/Repo"]', '');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Write a zeroed 512-byte PERSIST rollback journal (inactive) -> MUST NOT block mirror!
	jPath := dbPath + "-journal"
	if err := os.WriteFile(jPath, make([]byte, 512), 0600); err != nil {
		t.Fatal(err)
	}
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-persist")
	if err != nil || !found || !strings.Contains(uris, "F:/Repo") {
		t.Fatalf("zeroed PERSIST journal should not block idle read: found=%v uris=%q err=%v", found, uris, err)
	}

	// Write a non-zero hot SQLite journal header magic -> MUST be treated as hot and fail source_index_unavailable!
	hotHdr := make([]byte, 512)
	copy(hotHdr[:8], []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7})
	if err := os.WriteFile(jPath, hotHdr, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = queryAntigravitySummaryRow(context.Background(), dir, "conv-persist")
	assertErrCode(t, err, "source_index_unavailable")

	// Safe mirror cleanup: live PID dir preserved, confirmed dead PID dir removed via pinned handle!
	root := t.TempDir()
	liveDir := filepath.Join(root, mirrorDirPrefix+strconv.Itoa(os.Getpid())+"-live")
	deadDir := filepath.Join(root, mirrorDirPrefix+"99999999-dead")
	_ = os.MkdirAll(liveDir, 0700)
	_ = os.MkdirAll(deadDir, 0700)
	_ = os.WriteFile(filepath.Join(deadDir, "db.sqlite"), []byte("stale"), 0600)
	parents, err := openPinnedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(parents)
	cleanupPinnedMirrorRootHandle(parents[len(parents)-1])
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("live PID mirror dir must NOT be deleted: %v", err)
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("dead PID mirror dir should be cleaned up, stat err=%v", err)
	}
}

func TestPrivateMirrorRootOwnerCheckedAndNeverSweepsSharedTemp(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	root, err := ensurePinnedMirrorRoot()
	if err != nil {
		t.Fatalf("ensurePinnedMirrorRoot failed: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(root.path), strings.ToLower(filepath.Join("Asterhand", "ctxmirrors"))) {
		root.Close()
		t.Fatalf("unexpected mirror root: %q", root.path)
	}
	// While pinnedMirrorRoot is open without FILE_SHARE_DELETE, renaming ctxmirrors MUST fail!
	if rErr := os.Rename(root.path, root.path+"_moved"); rErr == nil {
		_ = os.Rename(root.path+"_moved", root.path)
		root.Close()
		t.Fatal("expected Windows sharing violation preventing rename of pinned ctxmirrors")
	}
	root.Close()

	// Planting a Windows directory junction at <base>\Asterhand\ctxmirrors MUST be rejected before any write/cleanup!
	fakeBase := t.TempDir()
	junctionTarget := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeBase, "Asterhand"), 0700); err != nil {
		t.Fatal(err)
	}
	juncPath := filepath.Join(fakeBase, "Asterhand", "ctxmirrors")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", juncPath, junctionTarget).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	prevBase := testMirrorBaseDir
	testMirrorBaseDir = fakeBase
	defer func() { testMirrorBaseDir = prevBase }()
	if _, err := ensurePinnedMirrorRoot(); err == nil {
		t.Fatal("expected ensurePinnedMirrorRoot to reject directory junction at ctxmirrors")
	}
	testMirrorBaseDir = prevBase

	// Plant a matching directory name in shared os.TempDir() and verify CleanupStaleMirrorDirs NEVER touches it.
	sharedDir := filepath.Join(os.TempDir(), mirrorDirPrefix+"99999998-sharedkeep")
	if err := os.MkdirAll(sharedDir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sharedDir)
	CleanupStaleMirrorDirs()
	if _, err := os.Stat(sharedDir); err != nil {
		t.Fatalf("CleanupStaleMirrorDirs must NEVER delete directories from shared os.TempDir(): %v", err)
	}
}

// TestPF15HelperSubprocess is invoked by TestPF15CrossProcessLockProofAndSHMSwap
// as an independent OS process to prove cross-process SQLite lock behavior.
func TestPF15HelperSubprocess(t *testing.T) {
	mode := os.Getenv("ASTERHAND_PF15_HELPER_MODE")
	dbPath := os.Getenv("ASTERHAND_PF15_HELPER_DB")
	if mode == "" || dbPath == "" {
		return
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(50)")
	if err != nil {
		t.Fatalf("helper open: %v", err)
	}
	defer db.Close()
	switch mode {
	case "read":
		var uris string
		if err := db.QueryRow(`SELECT workspace_uris FROM conversation_summaries WHERE conversation_id='conv-pf15-xproc'`).Scan(&uris); err != nil {
			t.Fatalf("concurrent reader failed: %v", err)
		}
		if !strings.Contains(uris, "F:/PF15XProc") {
			t.Fatalf("unexpected uris: %q", uris)
		}
	case "write":
		_, err := db.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-writer', '["file:///F:/W"]', '')`)
		if err == nil {
			t.Fatal("expected independent subprocess writer to be blocked by PF-15 shared WAL lock, but write succeeded!")
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "sqlite_busy") && !strings.Contains(msg, "database is locked") {
			t.Fatalf("expected explicit SQLITE_BUSY / database is locked error, got: %v", err)
		}
	case "checkpoint":
		var busy, logPages, ckptPages int
		err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &ckptPages)
		if err != nil {
			msg := strings.ToLower(err.Error())
			if !strings.Contains(msg, "sqlite_busy") && !strings.Contains(msg, "database is locked") {
				t.Fatalf("expected SQLITE_BUSY or busy=1 on wal_checkpoint(TRUNCATE), got unexpected err: %v", err)
			}
		} else if busy != 1 {
			t.Fatalf("expected independent subprocess wal_checkpoint(TRUNCATE) blocked with busy=1, got busy=%d log=%d ckpt=%d", busy, logPages, ckptPages)
		}
	case "hold_write_tx":
		// Hold a real cross-process SQLite IMMEDIATE write transaction until stdin closes.
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-xproc-tx', '["file:///F:/Locked"]', '')`); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert in tx: %v", err)
		}
		_, _ = os.Stdout.WriteString("READY\n")
		_, _ = io.ReadAll(os.Stdin)
		_ = tx.Rollback()
	default:
		t.Fatalf("unknown helper mode: %s", mode)
	}
}

type helperExecErr struct {
	mode string
	out  string
	err  error
}

func (e *helperExecErr) Error() string {
	return "helper(" + e.mode + "): " + e.err.Error() + "\n" + e.out
}

func hashPF15HostFiles(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range paths {
		b, rErr := os.ReadFile(p)
		if rErr != nil {
			t.Fatalf("hashFiles failed reading %s: %v", p, rErr)
		}
		fi, sErr := os.Stat(p)
		if sErr != nil {
			t.Fatalf("hashFiles failed stat %s: %v", p, sErr)
		}
		sum := sha256.Sum256(b)
		out[filepath.Base(p)] = hex.EncodeToString(sum[:]) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	}
	return out
}

func runPF15Helper(dbPath, mode string) error {
	cmd := exec.Command(os.Args[0], "-test.run=^TestPF15HelperSubprocess$", "-test.v")
	cmd.Env = append(os.Environ(),
		"ASTERHAND_PF15_HELPER_MODE="+mode,
		"ASTERHAND_PF15_HELPER_DB="+dbPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &helperExecErr{mode: mode, out: string(out), err: err}
	}
	return nil
}

func TestPF15CrossProcessLockProofAndSHMSwap(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-pf15-xproc', '["file:///F:/PF15XProc"]', '');`); err != nil {
		t.Fatal(err)
	}

	allHostPaths := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	dataHostPaths := []string{dbPath, dbPath + "-wal"}

	// 1. Pure PF-15 mirror with zero external SQLite clients: .db, -wal, AND -shm must be 100% SHA-256 + mtime invariant.
	beforePure := hashPF15HostFiles(t, allHostPaths...)
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("pure PF-15 mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	afterPure := hashPF15HostFiles(t, allHostPaths...)
	if len(afterPure) != len(beforePure) {
		t.Fatalf("host file set mutated during pure PF-15 mirror: before=%v after=%v", beforePure, afterPure)
	}
	for k, v := range beforePure {
		if afterPure[k] != v {
			t.Fatalf("host file %s mutated during pure PF-15 mirror: before=%s after=%s", k, v, afterPure[k])
		}
	}

	verifyPF15ActiveWALLocks(t, dir, dbPath, dataHostPaths)
	verifyPF15WriteTxContention(t, dir, dbPath)
	verifyPF15SHMSwapRecovery(t, dbPath)
}

func verifyPF15ActiveWALLocks(t *testing.T, dir, dbPath string, dataHostPaths []string) {
	t.Helper()
	// 2. While PF-15 holds DB SHARED + SHM DMS + WAL locks, spawn independent OS processes:
	//    - independent SQLite reader succeeds concurrently
	//    - independent SQLite writer is blocked (SQLITE_BUSY)
	//    - independent wal_checkpoint(TRUNCATE) is blocked (busy=1 or SQLITE_BUSY)
	//    - .db and -wal remain 100% SHA-256 + mtime invariant
	beforeData := hashPF15HostFiles(t, dataHostPaths...)
	hookRan := false
	var helperErrs []error
	testOnMirrorCopyLocked = func() {
		hookRan = true
		for _, mode := range []string{"read", "write", "checkpoint"} {
			if err := runPF15Helper(dbPath, mode); err != nil {
				helperErrs = append(helperErrs, err)
			}
		}
	}
	t.Cleanup(func() { testOnMirrorCopyLocked = nil })

	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	testOnMirrorCopyLocked = nil
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("cross-process PF-15 mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	if !hookRan {
		t.Fatal("expected active-WAL lock hook to run inside mirrorActiveWALLocked")
	}
	for _, hErr := range helperErrs {
		t.Fatalf("cross-process lock verification failed: %v", hErr)
	}
	afterData := hashPF15HostFiles(t, dataHostPaths...)
	for k, v := range beforeData {
		if afterData[k] != v {
			t.Fatalf("host file %s mutated during cross-process PF-15 mirror: before=%s after=%s", k, v, afterData[k])
		}
	}
}

func verifyPF15WriteTxContention(t *testing.T, dir, dbPath string) {
	t.Helper()
	// 3. Independent OS subprocess holding an active SQLite write transaction (exclusive WAL_WRITE_LOCK):
	//    PF-15 must NEVER copy an uncommitted/in-flight WAL; it retries and degrades cleanly to source_index_unavailable.
	holdCmd := exec.Command(os.Args[0], "-test.run=^TestPF15HelperSubprocess$")
	holdCmd.Env = append(os.Environ(),
		"ASTERHAND_PF15_HELPER_MODE=hold_write_tx",
		"ASTERHAND_PF15_HELPER_DB="+dbPath,
	)
	stdinPipe, err := holdCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := holdCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holdCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdinPipe.Close()
		_ = holdCmd.Wait()
	})
	readyCh := make(chan bool, 1)
	go func() {
		buf := make([]byte, 256)
		var acc strings.Builder
		for {
			n, rErr := stdoutPipe.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				if strings.Contains(acc.String(), "READY") {
					readyCh <- true
					return
				}
			}
			if rErr != nil {
				readyCh <- false
				return
			}
		}
	}()
	select {
	case ok := <-readyCh:
		if !ok {
			t.Fatal("hold_write_tx helper exited before READY")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hold_write_tx helper")
	}
	_, _, _, busyErr := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	assertErrCode(t, busyErr, "source_index_unavailable")
	_ = stdinPipe.Close()
	_ = holdCmd.Wait()

	// Once the external write transaction rolls back, PF-15 immediately succeeds again.
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15-xproc")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("PF-15 mirror failed after external write tx released: found=%v uris=%q err=%v", found, uris, err)
	}
}

func verifyPF15SHMSwapRecovery(t *testing.T, dbPath string) {
	t.Helper()
	// 4. Explicit SHM replacement (NTFS file-ID swap) between open and verifySameChild:
	//    Copy the active WAL files into a standalone directory (no SQLite mmap blocking rename),
	//    swap -shm to a new FileID inside testBeforeVerifySHM, and prove verifySameChild rejects
	//    attempt 1 and queryAntigravitySummaryRow retries cleanly on attempt 2.
	swapDir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, rErr := os.ReadFile(dbPath + suffix)
		if rErr != nil {
			t.Fatalf("read %s for SHM swap fixture: %v", suffix, rErr)
		}
		if wErr := os.WriteFile(filepath.Join(swapDir, "conversation_summaries.db"+suffix), b, 0600); wErr != nil {
			t.Fatalf("write %s for SHM swap fixture: %v", suffix, wErr)
		}
	}
	shmPath := filepath.Join(swapDir, "conversation_summaries.db-shm")
	swapCalls := 0
	var swapErr error
	testBeforeVerifySHM = func() {
		swapCalls++
		if swapCalls == 1 {
			oldBytes, rErr := os.ReadFile(shmPath)
			if rErr != nil {
				swapErr = rErr
				return
			}
			if rnErr := os.Rename(shmPath, shmPath+".swapped"); rnErr != nil {
				swapErr = rnErr
				return
			}
			if wErr := os.WriteFile(shmPath, oldBytes, 0600); wErr != nil {
				swapErr = wErr
				return
			}
		}
	}
	t.Cleanup(func() {
		testBeforeVerifySHM = nil
		_ = os.Remove(shmPath + ".swapped")
	})
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), swapDir, "conv-pf15-xproc")
	if swapErr != nil {
		t.Fatalf("SHM swap hook failed: %v", swapErr)
	}
	if err != nil || !found || !strings.Contains(uris, "F:/PF15XProc") {
		t.Fatalf("expected queryAntigravitySummaryRow to retry and recover after first-attempt SHM swap: found=%v uris=%q err=%v", found, uris, err)
	}
	if swapCalls < 2 {
		t.Fatalf("expected first attempt rejected by verifySameChild after SHM swap and retried (>=2 calls), got %d", swapCalls)
	}
}

func TestPF15ControlledConcurrentWriterAndCheckpointZeroHostMutation(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT); INSERT INTO conversation_summaries VALUES('conv-pf15', '["file:///F:/PF15"]', '');`); err != nil {
		t.Fatal(err)
	}

	hashState := func() map[string]string {
		out := map[string]string{}
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				continue
			}
			fi, sErr := os.Stat(p)
			if sErr != nil {
				continue
			}
			sum := sha256.Sum256(b)
			out[filepath.Base(p)] = hex.EncodeToString(sum[:]) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
		}
		return out
	}

	// 1. Quiescent active-WAL check: exact SHA-256 + mtime + path-set invariance.
	before := hashState()
	if _, ok := before["conversation_summaries.db"]; !ok {
		t.Fatal("baseline conversation_summaries.db missing")
	}
	uris, _, found, err := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15")
	if err != nil || !found || !strings.Contains(uris, "F:/PF15") {
		t.Fatalf("quiescent active WAL mirror failed: found=%v uris=%q err=%v", found, uris, err)
	}
	after := hashState()
	if len(after) != len(before) {
		t.Fatalf("host file set changed: before=%v after=%v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("host file %s mutated during read-only mirror: before=%s after=%s", k, v, after[k])
		}
	}

	// 2. Concurrent writer + wal_checkpoint(TRUNCATE) contention: mirror either
	// succeeds cleanly with valid data or retries/degrades honestly to source_index_unavailable, never corrupting DB!
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stopCh:
				return
			default:
				i++
				_, _ = db.Exec(`INSERT OR REPLACE INTO conversation_summaries VALUES('conv-other', ?, '')`, `["file:///F:/Other/`+strconv.Itoa(i)+`"]`)
				if i%5 == 0 {
					_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
				}
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()
	succeeded := 0
	for k := 0; k < 10; k++ {
		u, _, ok, qErr := queryAntigravitySummaryRow(context.Background(), dir, "conv-pf15")
		if qErr == nil && ok && strings.Contains(u, "F:/PF15") {
			succeeded++
		}
	}
	close(stopCh)
	wg.Wait()
	if succeeded == 0 {
		t.Fatal("expected at least one successful mirror read under concurrent writer/checkpoint activity")
	}
}
