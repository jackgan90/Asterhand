package chatmedia

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

func peerImageID(owner, sourceID, name, digest string) string {
	return model.Hash([4]string{owner, sourceID, name, digest})
}

func (s *Store) StagedPeerImage(owner, sourceID, name, digest string, size int) wire.Image {
	files, err := s.Resolve(owner, []string{peerImageID(owner, sourceID, name, digest)})
	if err != nil || len(files) != 1 || files[0].Hash != digest || files[0].Image.Size != size {
		return wire.Image{}
	}
	if st, err := os.Stat(files[0].Path); err != nil || st.Size() != int64(size) {
		return wire.Image{}
	}
	return files[0].Image
}

// ReceivePeerImage stages a complete original for an authenticated peer. The
// caller binds owner to a pairing and conversation. A retry must use the same
// recipient ID, including after the original has been pinned to a turn.
func (s *Store) ReceivePeerImage(ctx context.Context, owner, sourceID, name, digest string, size int, src io.Reader) (wire.Image, error) {
	return s.ReceivePeerImageForRole(ctx, owner, "", sourceID, name, digest, size, src)
}

// ReceivePeerImageForRole binds roleID from the moment streaming starts so
// permanent role deletion marks any in-flight transfer revoked and drops its
// temporary file before publication.
func (s *Store) ReceivePeerImageForRole(ctx context.Context, owner, roleID, sourceID, name, digest string, size int, src io.Reader) (wire.Image, error) {
	if owner == "" || !wire.ValidID(sourceID) || name == "" || len(name) > 144 || !utf8.ValidString(name) ||
		name == "." || name == ".." || snapshotName(name) != name || len(digest) != 2*sha256.Size || src == nil {
		return wire.Image{}, invalid()
	}
	if size <= 0 || size > MaxBytes {
		return wire.Image{}, limit()
	}
	if err := ctx.Err(); err != nil {
		return wire.Image{}, err
	}
	s.once.Do(s.initDirs)
	id := peerImageID(owner, sourceID, name, digest)
	s.mu.Lock()
	s.clean()
	if prior := s.drafts[id]; prior != nil {
		if prior.revoked {
			if !prior.inspecting {
				s.drop(id)
			}
			s.mu.Unlock()
			return wire.Image{}, wire.FailKey("role_deleted", "err.conv.wrong_node_target")
		}
		if prior.inspecting {
			s.mu.Unlock()
			return wire.Image{}, wire.FailKey("busy", "err.quickinput.chat_busy_retry")
		}
		image := prior.file.Image
		if prior.owner != owner || prior.file.Hash != digest || image.Size != size {
			s.mu.Unlock()
			return wire.Image{}, invalid()
		}
		prior.expires = time.Now().Add(24 * time.Hour)
		s.mu.Unlock()
		if err := copyPeerImage(ctx, io.Discard, src, size, digest); err != nil {
			return wire.Image{}, err
		}
		return image, nil
	}
	count, total := s.pendingUsageLocked()
	if count >= maxPendingImages || total+size > maxPendingBytes {
		s.mu.Unlock()
		return wire.Image{}, limit()
	}
	// Reserve the full size while the stream is in flight. Neither local
	// uploads nor retries may consume these bytes or see an unfinished file.
	u := &upload{owner: owner, roleID: roleID, name: name, offset: size, inspecting: true, tempPath: s.pending(model.ID())}
	s.drafts[id] = u
	s.mu.Unlock()

	path := u.tempPath
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		s.mu.Lock()
		delete(s.drafts, id)
		s.mu.Unlock()
		return wire.Image{}, invalid()
	}
	err = copyPeerImage(ctx, f, src, size, digest)
	if closeErr := f.Close(); closeErr != nil && err == nil {
		err = invalid()
	}
	var file File
	if err == nil {
		file, err = s.inspect(ctx, id, name, path)
	}
	if err == nil && (file.Hash != digest || file.Image.Size != size) {
		err = invalid()
	}
	if err == nil {
		err = ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.drop(id)
		return wire.Image{}, err
	}
	if u.revoked {
		s.drop(id)
		return wire.Image{}, wire.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	u.file, u.inspecting, u.expires = file, false, time.Now().Add(24*time.Hour)
	return file.Image, nil
}

func copyPeerImage(ctx context.Context, dst io.Writer, src io.Reader, size int, digest string) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, int64(size)+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || n != int64(size) || hex.EncodeToString(h.Sum(nil)) != digest {
		return invalid()
	}
	return nil
}
