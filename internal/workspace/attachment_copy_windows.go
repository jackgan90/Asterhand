//go:build windows

package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"golang.org/x/sys/windows"
)

// The caller holds the workspace-wide exclusive claim and the modifying-call
// barrier against background scripts. No other managed writer can reserve space
// between the disk measurement and publication.
func (s *Service) publishAttachment(ctx context.Context, id, name, digest string, size int64, src io.Reader, beforePublish func() error) (string, error) {
	if !wire.ValidFileID(id) || !wire.ValidFileName(name) || size < 0 || len(digest) != sha256.Size*2 || src == nil {
		return "", fail("invalid_attachment")
	}
	if size > MaxWorkspaceBytes {
		return "", fail("workspace_limit")
	}
	rel, err := relative("attachments/"+id+"/"+name, false)
	if err != nil {
		return "", fail("invalid_attachment")
	}
	if err = mediaContextError(ctx); err != nil {
		return "", err
	}
	h, err := hold(s.root, rel, false, true)
	if err != nil {
		return "", err
	}
	defer h.close()
	if h.file != nil {
		// A retry can only reuse a pinned regular file matching the archive.
		st, err := h.file.Stat()
		if err != nil {
			return "", err
		}
		if !st.Mode().IsRegular() || st.Size() != size {
			return "", fail("revision_conflict")
		}
		if err = streamAttachment(ctx, io.Discard, h.file, digest, size, "revision_conflict"); err != nil {
			return "", err
		}
		if err = checkAttachmentPublish(ctx, h.file, beforePublish); err != nil {
			return "", err
		}
		return rel, nil
	}

	s.mu.Lock()
	over := s.overQuota
	s.mu.Unlock()
	if over {
		return "", fail("workspace_limit")
	}
	if _, _, err = s.measureWorkspaceDisk(size, len(h.missing)+1); err != nil {
		return "", err
	}
	if err = s.stageAttachment(ctx, h, src, digest, size, beforePublish); err != nil {
		return "", err
	}
	return rel, nil
}

// Create relative to the pinned private directory. A junction substituted for
// staging must not redirect streamed archive data. Open cleans up orphan .new
// files if the process stops before the final rename.
func (s *Service) newAttachmentStage() (*os.File, error) {
	dir, err := directory(s.journal, "staging")
	if err != nil {
		return nil, err
	}
	defer dir.close()
	parent := dir.parents[len(dir.parents)-1]
	name := rand.Text() + ".new"
	un, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: un, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	const access = windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.SYNCHRONIZE
	const options = windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_NON_DIRECTORY_FILE
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&h, access, &oa, &status, nil, windows.FILE_ATTRIBUTE_NORMAL, 0, windows.FILE_CREATE, options, 0, 0); err != nil {
		return nil, err
	}
	return checkedHandle(h, filepath.Join(parent.Name(), name))
}

func (s *Service) stageAttachment(ctx context.Context, target *heldFile, src io.Reader, digest string, size int64, beforePublish func() error) error {
	f, err := s.newAttachmentStage()
	if err != nil {
		return err
	}
	staged := heldFile{file: f}
	defer func() {
		if staged.file != nil {
			// Delete by handle even after a rename if ACL inheritance failed.
			_ = staged.remove()
			staged.close()
		}
	}()
	if err = streamAttachment(ctx, f, src, digest, size, "attachment_corrupt"); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = checkAttachmentPublish(ctx, f, beforePublish); err != nil {
		return err
	}
	defer s.bumpPublishGen()
	if err = target.createParents(); err != nil {
		return err
	}
	if err = renameHandleIn(f, filepath.Base(target.name), target.parents[len(target.parents)-1]); err != nil {
		if os.IsExist(err) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return fail("revision_conflict")
		}
		return err
	}
	if err = reinheritHandleDACL(f); err != nil {
		return fail("acl_reinherit_failed")
	}
	target.file, staged.file = f, nil
	return nil
}

func checkAttachmentPublish(ctx context.Context, f *os.File, beforePublish func() error) error {
	if err := mediaContextError(ctx); err != nil {
		return err
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	// Windows permits adding hard links while a file handle is exclusive.
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.NumberOfLinks != 1 {
		return fail("unsafe_link")
	}
	return mediaContextError(ctx)
}

func streamAttachment(ctx context.Context, dst io.Writer, src io.Reader, digest string, size int64, mismatch string) error {
	sum := sha256.New()
	buf := make([]byte, 128<<10)
	remaining := size
	for {
		if err := mediaContextError(ctx); err != nil {
			return err
		}
		n, err := src.Read(buf[:min(int64(len(buf)), remaining+1)])
		if int64(n) > remaining {
			return fail(mismatch)
		}
		if n > 0 {
			if written, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			} else if written != n {
				return io.ErrShortWrite
			}
			sum.Write(buf[:n])
			remaining -= int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if remaining != 0 || hex.EncodeToString(sum.Sum(nil)) != digest {
		return fail(mismatch)
	}
	return mediaContextError(ctx)
}
