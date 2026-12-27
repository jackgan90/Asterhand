//go:build windows

package contexts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/winacl"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"golang.org/x/sys/windows"
	_ "modernc.org/sqlite"
)

const (
	fileAddFile         = 0x0002 // Win32 FILE_ADD_FILE
	fileAddSubdirectory = 0x0004 // Win32 FILE_ADD_SUBDIRECTORY
)

var (
	mirrorDirSeq      atomic.Uint64
	testMirrorBaseDir string
)

// pinnedMirrorRoot holds the verified non-reparse parent chain and the
// owner-checked, DACL-protected ctxmirrors leaf directory open without
// FILE_SHARE_DELETE so neither Asterhand nor ctxmirrors can be renamed or
// replaced with a reparse point while mirror copy, query, or cleanup runs.
type pinnedMirrorRoot struct {
	parents []*os.File
	leaf    *os.File
	path    string
}

func (r *pinnedMirrorRoot) Close() {
	if r == nil {
		return
	}
	if r.leaf != nil {
		_ = r.leaf.Close()
		r.leaf = nil
	}
	closeFiles(r.parents)
	r.parents = nil
}

// pinnedMirrorSession owns a single handle-pinned scratch mirror directory
// created relative to pinnedMirrorRoot, keeping parent and child directory
// handles open without FILE_SHARE_DELETE across copy, SQLite query, and cleanup.
type pinnedMirrorSession struct {
	root     *pinnedMirrorRoot
	childDir *os.File
	dirName  string
	dbPath   string
	dbID     fileIdentity
}

func (m *pinnedMirrorSession) QuerySummaries(ctx context.Context, convID string) (string, string, bool, error) {
	if m == nil || m.root == nil || m.childDir == nil {
		return "", "", false, errors.New("mirror session closed")
	}
	if err := verifySameChild(m.childDir, "db.sqlite", m.dbID); err != nil {
		return "", "", false, err
	}
	return queryMirroredSummaries(ctx, m.dbPath, convID)
}

func (m *pinnedMirrorSession) Cleanup() {
	if m == nil {
		return
	}
	if m.childDir != nil {
		deleteAllPinnedChildFiles(m.childDir)
		_ = m.childDir.Close()
		m.childDir = nil
	}
	if m.root != nil {
		if m.root.leaf != nil && m.dirName != "" {
			_ = deletePinnedChild(m.root.leaf, m.dirName, true)
		}
		m.root.Close()
		m.root = nil
	}
}

func ensurePinnedMirrorRoot() (*pinnedMirrorRoot, error) {
	base := strings.TrimSpace(testMirrorBaseDir)
	if base == "" {
		var err error
		base, err = os.UserCacheDir()
		if err != nil || strings.TrimSpace(base) == "" {
			return nil, errors.New("unable to resolve per-user cache directory for private mirror root")
		}
	}
	cleanBase := filepath.Clean(base)
	// Pin and verify the entire existing ancestor chain BEFORE creating any child dir.
	parents, err := openPinnedDir(cleanBase)
	if err != nil {
		return nil, err
	}
	noDeleteShare := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	asterAccess := uint32(windows.FILE_LIST_DIRECTORY | fileAddSubdirectory | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	asterDir, err := openOrCreatePinnedChildDir(parents[len(parents)-1], "Asterhand", asterAccess, noDeleteShare, windows.FILE_OPEN_IF)
	if err != nil {
		closeFiles(parents)
		return nil, err
	}
	parents = append(parents, asterDir)

	// Open/create ctxmirrors with owner-safe rights first (READ_CONTROL|WRITE_DAC|FILE_READ_ATTRIBUTES)
	// so we can verify ownership and enforce the current-user protected DACL even if a prior ACL restricted listing.
	aclAccess := uint32(windows.READ_CONTROL | windows.WRITE_DAC | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	// Supply an owner and protected DACL at creation. FILE_OPEN_IF leaves an
	// existing directory untouched until its actual owner has been verified.
	security, err := winacl.CurrentUserDirectorySecurity(true)
	if err != nil {
		closeFiles(parents)
		return nil, err
	}
	aclLeaf, err := openPinnedChildWithSecurity(asterDir, "ctxmirrors", aclAccess, noDeleteShare, windows.FILE_OPEN_IF, security)
	if err != nil {
		closeFiles(parents)
		return nil, err
	}
	ownerSID, err := verifyDirOwnedByCurrentUser(windows.Handle(aclLeaf.Fd()))
	if err != nil {
		_ = aclLeaf.Close()
		closeFiles(parents)
		return nil, err
	}
	if err := applyOwnerOnlyDirACLHandle(windows.Handle(aclLeaf.Fd()), ownerSID); err != nil {
		_ = aclLeaf.Close()
		closeFiles(parents)
		return nil, err
	}
	// Open the operational pinned handle relative to the still-pinned asterDir
	// before closing aclLeaf so ctxmirrors remains continuously pinned without FILE_SHARE_DELETE.
	opAccess := uint32(windows.FILE_LIST_DIRECTORY | fileAddSubdirectory | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	opLeaf, err := openOrCreatePinnedChildDir(asterDir, "ctxmirrors", opAccess, noDeleteShare, windows.FILE_OPEN)
	_ = aclLeaf.Close()
	if err != nil {
		closeFiles(parents)
		return nil, err
	}
	return &pinnedMirrorRoot{
		parents: parents,
		leaf:    opLeaf,
		path:    filepath.Join(cleanBase, "Asterhand", "ctxmirrors"),
	}, nil
}

func openOrCreatePinnedChildDir(parent *os.File, name string, access, share, createDisposition uint32) (*os.File, error) {
	return openPinnedChildWithSecurity(parent, name, access, share, createDisposition, nil)
}

func openPinnedChildWithSecurity(parent *os.File, name string, access, share, createDisposition uint32, security *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	handle, err := winfs.OpenRelative(windows.Handle(parent.Fd()), name, winfs.RelativeOpenSpec{
		CreateSecurity: security,
		Access:         access,
		Share:          share,
		Disposition:    createDisposition,
		Options:        windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_FOR_BACKUP_INTENT | windows.FILE_DIRECTORY_FILE,
	})
	if err != nil {
		return nil, err
	}
	if err := checkDirHandle(handle); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return os.NewFile(uintptr(handle), filepath.Join(parent.Name(), name)), nil
}

func createPinnedChildFile(parent *os.File, name string) (*os.File, error) {
	handle, err := winfs.OpenRelative(windows.Handle(parent.Fd()), name, winfs.RelativeOpenSpec{
		Access:      windows.GENERIC_WRITE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE,
		Share:       windows.FILE_SHARE_READ,
		Disposition: windows.FILE_CREATE,
		Options:     windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_NON_DIRECTORY_FILE,
	})
	if err != nil {
		return nil, err
	}
	if _, err := inspectReadFileHandle(handle); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return os.NewFile(uintptr(handle), filepath.Join(parent.Name(), name)), nil
}

func deletePinnedChild(parent *os.File, name string, expectDir bool) error {
	options := uint32(windows.FILE_OPEN_FOR_BACKUP_INTENT)
	if expectDir {
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	handle, err := winfs.OpenRelative(windows.Handle(parent.Fd()), name, winfs.RelativeOpenSpec{
		Access:      windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE,
		Share:       windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE,
		Disposition: windows.FILE_OPEN,
		Options:     options,
	})
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if expectDir {
		if err := checkDirHandle(handle); err != nil {
			return err
		}
	} else {
		if _, err := inspectReadFileHandle(handle); err != nil {
			return err
		}
	}
	return winfs.MarkDeleteByHandle(handle)
}

func deleteAllPinnedChildFiles(dir *os.File) {
	entries, err := readPinnedDirEntriesHandle(windows.Handle(dir.Fd()))
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.isDir {
			continue
		}
		_ = deletePinnedChild(dir, e.name, false)
	}
}

func verifyDirOwnedByCurrentUser(h windows.Handle) (*windows.SID, error) {
	sid, err := winacl.VerifyHandleOwnedByCurrentUser(h)
	if errors.Is(err, winacl.ErrOwnerMismatch) {
		return nil, errors.New("private mirror root is not owned by current user")
	}
	return sid, err
}

func applyOwnerOnlyDirACLHandle(h windows.Handle, ownerSID *windows.SID) error {
	if err := winacl.ApplyOwnerOnlyDirDACLHandle(h, ownerSID, true); err != nil {
		return fmt.Errorf("apply owner-only DACL on mirror root: %w", err)
	}
	return nil
}

func copyMirrorFiles(ctx context.Context, dbFile, walFile *os.File) (*pinnedMirrorSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dbID, err := inspectReadFileHandle(windows.Handle(dbFile.Fd()))
	if err != nil {
		return nil, err
	}
	total := dbID.size
	var walSize int64
	if walFile != nil {
		wID, err := inspectReadFileHandle(windows.Handle(walFile.Fd()))
		if err != nil {
			return nil, err
		}
		walSize = wID.size
		total += walSize
	}
	if total > MaxMirrorDBBytes {
		return nil, fmt.Errorf("index mirror exceeds %d bytes", MaxMirrorDBBytes)
	}
	root, err := ensurePinnedMirrorRoot()
	if err != nil {
		return nil, err
	}
	seq := mirrorDirSeq.Add(1)
	dirName := fmt.Sprintf("%s%d-%x-%d", mirrorDirPrefix, os.Getpid(), time.Now().UnixNano(), seq)
	noDeleteShare := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	childAccess := uint32(windows.FILE_LIST_DIRECTORY | fileAddFile | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	childDir, err := openOrCreatePinnedChildDir(root.leaf, dirName, childAccess, noDeleteShare, windows.FILE_CREATE)
	if err != nil {
		root.Close()
		return nil, err
	}
	sess := &pinnedMirrorSession{
		root:     root,
		childDir: childDir,
		dirName:  dirName,
		dbPath:   filepath.Join(root.path, dirName, "db.sqlite"),
	}
	copiedDBID, err := copyHandleExactPinned(ctx, dbFile, dbID.size, childDir, "db.sqlite")
	if err != nil {
		sess.Cleanup()
		return nil, err
	}
	sess.dbID = copiedDBID
	if walFile != nil && walSize > 0 {
		if _, err := copyHandleExactPinned(ctx, walFile, walSize, childDir, "db.sqlite-wal"); err != nil {
			sess.Cleanup()
			return nil, err
		}
	}
	return sess, nil
}

// copyHandleExactPinned creates dstName relative to the pinned childDir handle
// (zero path re-open TOCTOU) and copies expectedSize bytes while honoring ctx.
func copyHandleExactPinned(ctx context.Context, src *os.File, expectedSize int64, childDir *os.File, dstName string) (fileIdentity, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return fileIdentity{}, err
	}
	dst, err := createPinnedChildFile(childDir, dstName)
	if err != nil {
		return fileIdentity{}, err
	}
	buf := make([]byte, 64*1024)
	var written int64
	lr := io.LimitReader(src, expectedSize+1)
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rErr := lr.Read(buf)
		if n > 0 {
			wn, wErr := dst.Write(buf[:n])
			written += int64(wn)
			if wErr != nil {
				copyErr = wErr
				break
			}
			if wn != n {
				copyErr = io.ErrShortWrite
				break
			}
		}
		if rErr != nil {
			if !errors.Is(rErr, io.EOF) {
				copyErr = rErr
			}
			break
		}
	}
	dstID, idErr := inspectReadFileHandle(windows.Handle(dst.Fd()))
	closeErr := dst.Close()
	if copyErr != nil {
		return fileIdentity{}, copyErr
	}
	if closeErr != nil {
		return fileIdentity{}, closeErr
	}
	if idErr != nil {
		return fileIdentity{}, idErr
	}
	if written != expectedSize {
		return fileIdentity{}, fmt.Errorf("size changed during copy: got %d want %d", written, expectedSize)
	}
	return dstID, nil
}

func queryMirroredSummaries(ctx context.Context, dbPath, convID string) (string, string, bool, error) {
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(1000)")
	if err != nil {
		return "", "", false, err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return "", "", false, err
	}
	var uris, parent sql.NullString
	err = db.QueryRowContext(ctx, `SELECT workspace_uris, parent_conversation_id FROM conversation_summaries WHERE conversation_id = ?`, convID).Scan(&uris, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return strings.TrimSpace(uris.String), strings.TrimSpace(parent.String), true, nil
}

// CleanupStaleMirrorDirs sweeps leftover private mirror directories from dead
// Asterhand processes strictly via the handle-pinned, owner-checked root
// (zero path re-resolution, zero shared OS temp sweeping).
func CleanupStaleMirrorDirs() {
	root, err := ensurePinnedMirrorRoot()
	if err != nil {
		return
	}
	defer root.Close()
	cleanupPinnedMirrorRootHandle(root.leaf)
}

func cleanupPinnedMirrorRootHandle(rootLeaf *os.File) {
	entries, err := readPinnedDirEntriesHandle(windows.Handle(rootLeaf.Fd()))
	if err != nil {
		return
	}
	selfPID := os.Getpid()
	noDeleteShare := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	childAccess := uint32(windows.FILE_LIST_DIRECTORY | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	for _, e := range entries {
		if !e.isDir || !strings.HasPrefix(e.name, mirrorDirPrefix) {
			continue
		}
		rest := strings.TrimPrefix(e.name, mirrorDirPrefix)
		idx := strings.IndexByte(rest, '-')
		if idx <= 0 {
			continue
		}
		pid, pErr := strconv.Atoi(rest[:idx])
		if pErr != nil || pid <= 0 || pid == selfPID || isWindowsPIDAlive(pid) {
			continue
		}
		child, cErr := openOrCreatePinnedChildDir(rootLeaf, e.name, childAccess, noDeleteShare, windows.FILE_OPEN)
		if cErr != nil {
			continue
		}
		deleteAllPinnedChildFiles(child)
		_ = child.Close()
		_ = deletePinnedChild(rootLeaf, e.name, true)
	}
}

func isWindowsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return true
		}
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}
