//go:build windows

package contexts

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sqlitePendingByte = 0x40000000
	sqliteSharedFirst = 0x40000002
	sqliteSharedSize  = 510
	sqliteWinShmBase  = 120 // WAL_WRITE_LOCK(0), WAL_CKPT_LOCK(1), WAL_RECOVER_LOCK(2), WAL_READ_LOCK0(3)
	sqliteWinShmDMS   = 128 // Dead-Man Switch
	mirrorDirPrefix   = "asterhand-ctxmirror-"
)

type fileIdentity struct {
	volume uint32
	idxHi  uint32
	idxLo  uint32
	size   int64
}

func (a fileIdentity) sameFile(b fileIdentity) bool {
	return a.volume == b.volume && a.idxHi == b.idxHi && a.idxLo == b.idxLo
}

// pinnedReadFile holds a GENERIC_READ-only handle opened relative to pinned
// non-reparse parent directories, with an immutable byte ceiling captured at
// open time so post-open host appends never enter the snapshot.
type pinnedReadFile struct {
	file    *os.File
	parents []*os.File
	base    string
	id      fileIdentity
	limit   *io.LimitedReader
}

func (p *pinnedReadFile) Close() {
	if p == nil {
		return
	}
	if p.file != nil {
		_ = p.file.Close()
		p.file = nil
	}
	for i := len(p.parents) - 1; i >= 0; i-- {
		_ = p.parents[i].Close()
	}
	p.parents = nil
}

func (p *pinnedReadFile) Reader() io.Reader               { return p.limit }
func (p *pinnedReadFile) EndOffset() int64                { return p.id.size }
func (p *pinnedReadFile) Identity() fileIdentity          { return p.id }
func (p *pinnedReadFile) SameIdentity(o fileIdentity) bool { return p != nil && p.id.sameFile(o) }

// VerifyStable confirms the opened leaf handle was neither truncated below its
// frozen EndOffset nor unlinked/replaced in its pinned parent directory.
func (p *pinnedReadFile) VerifyStable() error {
	if p == nil || p.file == nil || len(p.parents) == 0 {
		return fail("source_lineage_incomplete", "Source handle is closed")
	}
	cur, err := inspectReadFileHandle(windows.Handle(p.file.Fd()))
	if err != nil || !cur.sameFile(p.id) || cur.size < p.id.size {
		return fail("source_lineage_incomplete", "Source session file was truncated or replaced during snapshot")
	}
	reopened, err := openChildReadOnly(p.parents[len(p.parents)-1], p.base, false)
	if err != nil {
		return fail("source_lineage_incomplete", "Source session file disappeared or changed during snapshot")
	}
	defer reopened.Close()
	reID, err := inspectReadFileHandle(windows.Handle(reopened.Fd()))
	if err != nil || !reID.sameFile(p.id) || reID.size < p.id.size {
		return fail("source_lineage_incomplete", "Source session file identity changed during snapshot")
	}
	return nil
}

// openPinnedReadOnly walks every directory component from the drive root with
// FILE_OPEN_REPARSE_POINT, rejecting symlinks/junctions and hard links, and
// opens the target regular file with GENERIC_READ + OPEN_EXISTING only.
func openPinnedReadOnly(rootDir, relPath string) (*pinnedReadFile, error) {
	parents, base, err := pinParentChain(rootDir, relPath)
	if err != nil {
		return nil, err
	}
	f, err := openChildReadOnly(parents[len(parents)-1], base, false)
	if err != nil {
		closeFiles(parents)
		return nil, err
	}
	id, err := inspectReadFileHandle(windows.Handle(f.Fd()))
	if err != nil {
		_ = f.Close()
		closeFiles(parents)
		return nil, err
	}
	return &pinnedReadFile{
		file:    f,
		parents: parents,
		base:    base,
		id:      id,
		limit:   &io.LimitedReader{R: f, N: id.size},
	}, nil
}

// readPinnedDirEntries enumerates directory entries directly from the pinned,
// non-reparse directory handle via GetFileInformationByHandleEx (zero path
// re-opening TOCTOU) and filters out '.', '..', and reparse points.
func readPinnedDirEntries(dirPath string) ([]pinnedDirEntry, error) {
	parents, err := openPinnedDir(dirPath)
	if err != nil {
		return nil, err
	}
	defer closeFiles(parents)
	return readPinnedDirEntriesHandle(windows.Handle(parents[len(parents)-1].Fd()))
}

func readPinnedDirEntriesHandle(h windows.Handle) ([]pinnedDirEntry, error) {
	aligned := make([]uint64, 4096)
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&aligned[0])), len(aligned)*8)
	var out []pinnedDirEntry
	class := uint32(windows.FileFullDirectoryRestartInfo)
	for {
		err := windows.GetFileInformationByHandleEx(h, class, &buf[0], uint32(len(buf)))
		class = windows.FileFullDirectoryInfo
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, err
		}
		offset := 0
		for offset+68 <= len(buf) {
			nextOff := int(binary.LittleEndian.Uint32(buf[offset : offset+4]))
			attrs := binary.LittleEndian.Uint32(buf[offset+56 : offset+60])
			nameBytes := int(binary.LittleEndian.Uint32(buf[offset+60 : offset+64]))
			nameStart := offset + 68
			if nameBytes > 0 && nameBytes%2 == 0 && nameStart+nameBytes <= len(buf) {
				u16 := make([]uint16, nameBytes/2)
				for i := range u16 {
					u16[i] = binary.LittleEndian.Uint16(buf[nameStart+i*2 : nameStart+i*2+2])
				}
				name := string(utf16.Decode(u16))
				if name != "." && name != ".." && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
					out = append(out, pinnedDirEntry{
						name:  name,
						isDir: attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
					})
				}
			}
			if nextOff == 0 {
				break
			}
			offset += nextOff
		}
	}
	return out, nil
}

// openPinnedDir pins an existing directory chain without following reparse points.
func openPinnedDir(fullDir string) ([]*os.File, error) {
	clean := filepath.Clean(fullDir)
	vol := filepath.VolumeName(clean)
	if len(vol) != 2 || vol[1] != ':' {
		return nil, fail("source_session_unverified", "Unsupported path volume")
	}
	root := vol + `\`
	rel := strings.TrimPrefix(clean, root)
	var parts []string
	if rel != "" && rel != "." {
		for _, seg := range strings.Split(rel, string(filepath.Separator)) {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." {
				return nil, fail("source_session_unverified", "Parent traversal is forbidden")
			}
			parts = append(parts, seg)
		}
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	rootFile, err := openRootDirHandle(root, share)
	if err != nil {
		return nil, err
	}
	parents := []*os.File{rootFile}
	for _, seg := range parts {
		child, err := openChildReadOnly(parents[len(parents)-1], seg, true)
		if err != nil {
			closeFiles(parents)
			return nil, err
		}
		parents = append(parents, child)
	}
	return parents, nil
}

func pinParentChain(rootDir, relPath string) ([]*os.File, string, error) {
	cleanedRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanedRel == "." || cleanedRel == "" || filepath.IsAbs(cleanedRel) || strings.HasPrefix(cleanedRel, "..") {
		return nil, "", fail("source_session_unverified", "Invalid relative context path")
	}
	dirRel := filepath.Dir(cleanedRel)
	base := filepath.Base(cleanedRel)
	if base == "" || base == "." || base == ".." {
		return nil, "", fail("source_session_unverified", "Invalid context file name")
	}
	targetDir := filepath.Clean(rootDir)
	if dirRel != "." && dirRel != "" {
		targetDir = filepath.Join(targetDir, dirRel)
	}
	parents, err := openPinnedDir(targetDir)
	if err != nil {
		return nil, "", err
	}
	return parents, base, nil
}

func openRootDirHandle(root string, share uint32) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(`\\?\` + root)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES|windows.GENERIC_READ,
		share,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, err
	}
	if err := checkDirHandle(h); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), root), nil
}

var (
	testOnMirrorCopyLocked func()
	testBeforeVerifySHM    func()
)

func openChildReadOnly(parent *os.File, name string, expectDir bool) (*os.File, error) {
	un, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()),
		ObjectName:    un,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	oa.Length = uint32(unsafe.Sizeof(oa))
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_FOR_BACKUP_INTENT)
	access := uint32(windows.GENERIC_READ | windows.SYNCHRONIZE)
	if expectDir {
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&handle, access, &oa, &status, nil, windows.FILE_ATTRIBUTE_NORMAL, share, windows.FILE_OPEN, options, 0, 0); err != nil {
		if st, ok := err.(windows.NTStatus); ok {
			return nil, st.Errno()
		}
		return nil, err
	}
	if expectDir {
		if err := checkDirHandle(handle); err != nil {
			_ = windows.CloseHandle(handle)
			return nil, err
		}
	} else {
		if _, err := inspectReadFileHandle(handle); err != nil {
			_ = windows.CloseHandle(handle)
			return nil, err
		}
	}
	return os.NewFile(uintptr(handle), filepath.Join(parent.Name(), name)), nil
}

func checkDirHandle(h windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fail("source_session_unverified", "Reparse point directory rejected")
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fail("source_session_unverified", "Expected directory")
	}
	return nil
}

func inspectReadFileHandle(h windows.Handle) (fileIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fileIdentity{}, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fileIdentity{}, fail("source_session_unverified", "Reparse point file rejected")
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return fileIdentity{}, fail("source_session_unverified", "Expected regular file")
	}
	if info.NumberOfLinks != 1 {
		return fileIdentity{}, fail("source_session_unverified", "Hard-linked file rejected")
	}
	size := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	return fileIdentity{
		volume: info.VolumeSerialNumber,
		idxHi:  info.FileIndexHigh,
		idxLo:  info.FileIndexLow,
		size:   size,
	}, nil
}

func closeFiles(files []*os.File) {
	for i := len(files) - 1; i >= 0; i-- {
		if files[i] != nil {
			_ = files[i].Close()
		}
	}
}

func isWinNotExist(err error) bool {
	if err == nil {
		return false
	}
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOENT) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func lockSharedRange(h windows.Handle, offset, length uint32) error {
	var ov windows.Overlapped
	ov.Offset = offset
	return windows.LockFileEx(h, windows.LOCKFILE_FAIL_IMMEDIATELY, 0, length, 0, &ov)
}

func unlockRange(h windows.Handle, offset, length uint32) {
	var ov windows.Overlapped
	ov.Offset = offset
	_ = windows.UnlockFileEx(h, 0, length, 0, &ov)
}

func acquireDBSharedLock(h windows.Handle) error {
	if err := lockSharedRange(h, sqlitePendingByte, 1); err != nil {
		return err
	}
	if err := lockSharedRange(h, sqliteSharedFirst, sqliteSharedSize); err != nil {
		unlockRange(h, sqlitePendingByte, 1)
		return err
	}
	unlockRange(h, sqlitePendingByte, 1)
	return nil
}

// queryAntigravitySummaryRow executes a zero-write, transactionally consistent
// read against <hostDir>/conversation_summaries.db using GENERIC_READ handles +
// Win32 SQLite DB/SHM shared byte locks copied into a handle-pinned private mirror.
func queryAntigravitySummaryRow(ctx context.Context, hostDir, convID string) (workspaceURIs string, parentID string, found bool, err error) {
	backoffs := []time.Duration{30 * time.Millisecond, 60 * time.Millisecond, 100 * time.Millisecond}
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if err := ctx.Err(); err != nil {
			return "", "", false, err
		}
		sess, copyErr := mirrorSQLiteLocked(ctx, hostDir, "conversation_summaries.db")
		if copyErr != nil {
			if ctx.Err() != nil {
				return "", "", false, ctx.Err()
			}
			lastErr = copyErr
		} else {
			w, p, ok, qErr := sess.QuerySummaries(ctx, convID)
			sess.Cleanup()
			if qErr == nil {
				return w, p, ok, nil
			}
			if ctx.Err() != nil {
				return "", "", false, ctx.Err()
			}
			lastErr = qErr
		}
		if attempt < len(backoffs) {
			select {
			case <-ctx.Done():
				return "", "", false, ctx.Err()
			case <-time.After(backoffs[attempt]):
			}
		}
	}
	_ = lastErr
	return "", "", false, fail("source_index_unavailable", "Unable to acquire a consistent read-only snapshot of Antigravity conversation index")
}

func mirrorSQLiteLocked(ctx context.Context, hostDir, dbName string) (*pinnedMirrorSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parents, err := openPinnedDir(hostDir)
	if err != nil {
		return nil, err
	}
	defer closeFiles(parents)
	dirHandle := parents[len(parents)-1]

	dbFile, err := openChildReadOnly(dirHandle, dbName, false)
	if err != nil {
		return nil, err
	}
	defer dbFile.Close()
	hDB := windows.Handle(dbFile.Fd())
	dbID, err := inspectReadFileHandle(hDB)
	if err != nil {
		return nil, err
	}
	if err := acquireDBSharedLock(hDB); err != nil {
		return nil, err
	}
	defer unlockRange(hDB, sqliteSharedFirst, sqliteSharedSize)

	shmFile, shmErr := openChildReadOnly(dirHandle, dbName+"-shm", false)
	if shmErr != nil && !isWinNotExist(shmErr) {
		return nil, shmErr
	}
	if shmFile != nil {
		defer shmFile.Close()
		return mirrorActiveWALLocked(ctx, dirHandle, dbName, dbFile, dbID, shmFile)
	}
	return mirrorIdleDBLocked(ctx, dirHandle, dbName, dbFile, dbID)
}

func mirrorActiveWALLocked(ctx context.Context, dirHandle *os.File, dbName string, dbFile *os.File, dbID fileIdentity, shmFile *os.File) (*pinnedMirrorSession, error) {
	hSHM := windows.Handle(shmFile.Fd())
	shmID, err := inspectReadFileHandle(hSHM)
	if err != nil {
		return nil, err
	}
	if err := lockSharedRange(hSHM, sqliteWinShmDMS, 1); err != nil {
		return nil, err
	}
	defer unlockRange(hSHM, sqliteWinShmDMS, 1)
	if err := lockSharedRange(hSHM, sqliteWinShmBase, 4); err != nil {
		return nil, err
	}
	defer unlockRange(hSHM, sqliteWinShmBase, 4)

	if hook := testBeforeVerifySHM; hook != nil {
		hook()
	}
	if err := verifySameChild(dirHandle, dbName, dbID); err != nil {
		return nil, err
	}
	if err := verifySameChild(dirHandle, dbName+"-shm", shmID); err != nil {
		return nil, err
	}
	if hot, err := hasHotJournal(dirHandle, dbName+"-journal"); err != nil || hot {
		return nil, errors.New("hot rollback journal active")
	}
	walFile, walErr := openChildReadOnly(dirHandle, dbName+"-wal", false)
	if walErr != nil && !isWinNotExist(walErr) {
		return nil, walErr
	}
	if walFile != nil {
		defer walFile.Close()
	}
	if hook := testOnMirrorCopyLocked; hook != nil {
		hook()
	}
	return copyMirrorFiles(ctx, dbFile, walFile)
}

func mirrorIdleDBLocked(ctx context.Context, dirHandle *os.File, dbName string, dbFile *os.File, dbID fileIdentity) (*pinnedMirrorSession, error) {
	if hot, err := hasHotJournal(dirHandle, dbName+"-journal"); err != nil || hot {
		return nil, errors.New("hot rollback journal active")
	}
	walFile, walErr := openChildReadOnly(dirHandle, dbName+"-wal", false)
	if walErr != nil && !isWinNotExist(walErr) {
		return nil, walErr
	}
	var walID fileIdentity
	hasWAL := walFile != nil
	if walFile != nil {
		defer walFile.Close()
		var err error
		walID, err = inspectReadFileHandle(windows.Handle(walFile.Fd()))
		if err != nil {
			return nil, err
		}
	}
	sess, err := copyMirrorFiles(ctx, dbFile, walFile)
	if err != nil {
		return nil, err
	}
	// Re-verify before releasing DB SHARED_LOCK that no writer created -shm or
	// modified/replaced .db or -wal while we copied.
	if probeShm, err := openChildReadOnly(dirHandle, dbName+"-shm", false); err == nil {
		_ = probeShm.Close()
		sess.Cleanup()
		return nil, errors.New("shm appeared during idle copy")
	} else if !isWinNotExist(err) {
		sess.Cleanup()
		return nil, err
	}
	if hot, err := hasHotJournal(dirHandle, dbName+"-journal"); err != nil || hot {
		sess.Cleanup()
		return nil, errors.New("journal appeared during idle copy")
	}
	if err := verifySameChildExactSize(dirHandle, dbName, dbID); err != nil {
		sess.Cleanup()
		return nil, err
	}
	if hasWAL {
		if err := verifySameChildExactSize(dirHandle, dbName+"-wal", walID); err != nil {
			sess.Cleanup()
			return nil, err
		}
	}
	return sess, nil
}

func verifySameChild(dirHandle *os.File, name string, want fileIdentity) error {
	f, err := openChildReadOnly(dirHandle, name, false)
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := inspectReadFileHandle(windows.Handle(f.Fd()))
	if err != nil || !got.sameFile(want) {
		return errors.New("file identity changed before lock took effect")
	}
	return nil
}

func verifySameChildExactSize(dirHandle *os.File, name string, want fileIdentity) error {
	f, err := openChildReadOnly(dirHandle, name, false)
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := inspectReadFileHandle(windows.Handle(f.Fd()))
	if err != nil || !got.sameFile(want) || got.size != want.size {
		return errors.New("file identity or size changed during copy")
	}
	return nil
}

// hasHotJournal inspects an existing SQLite rollback journal under the DB
// shared lock. Per SQLite file format §3.1, an inactive PERSIST journal has a
// zeroed 28-byte header while a hot journal starts with a non-zero header
// (normally the 8-byte magic d9 d5 05 f9 20 a1 63 d7).
func hasHotJournal(dirHandle *os.File, name string) (bool, error) {
	f, err := openChildReadOnly(dirHandle, name, false)
	if err != nil {
		if isWinNotExist(err) {
			return false, nil
		}
		return true, err
	}
	defer f.Close()
	id, err := inspectReadFileHandle(windows.Handle(f.Fd()))
	if err != nil {
		return true, err
	}
	if id.size == 0 {
		return false, nil
	}
	if id.size < 28 {
		return true, nil
	}
	var hdr [28]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return true, err
	}
	for _, b := range hdr {
		if b != 0 {
			return true, nil
		}
	}
	return false, nil
}

func platformSupportsContextSource() bool { return true }
