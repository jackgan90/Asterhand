package chatmedia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Reserve the declared size on the first accepted chunk. Large pending files
// cannot consume the separate editor image budget, or vice versa.
const (
	maxOwnerFiles       = 16
	maxPendingFiles     = 64
	maxOwnerFileBytes   = 4 << 30
	maxPendingFileBytes = 8 << 30
)

type fileProgress struct {
	size   int
	digest string
	sum    hash.Hash
}

func invalidFile() error { return wire.FailKey("invalid_file", "err.chatfile.invalid") }
func fileLimit() error   { return wire.FailKey("file_too_large", "err.chatfile.limit") }
func fileOffset() error  { return wire.FailKey("file_offset", "err.chatfile.offset") }
func fileDigest() error  { return wire.FailKey("file_digest", "err.chatfile.digest") }

func validDigest(value string) bool {
	if len(value) != 2*sha256.Size || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *Store) reserveFileLocked(owner string, size int) error {
	var ownerCount, totalCount int
	var ownerBytes, totalBytes int64
	for _, u := range s.drafts {
		if u.pinned || u.original == nil {
			continue
		}
		totalCount++
		totalBytes += int64(u.original.size)
		if u.owner == owner {
			ownerCount++
			ownerBytes += int64(u.original.size)
		}
	}
	if totalCount >= maxPendingFiles || ownerCount >= maxOwnerFiles ||
		totalBytes+int64(size) > maxPendingFileBytes || ownerBytes+int64(size) > maxOwnerFileBytes {
		return wire.FailKey("file_quota", "err.chatfile.quota")
	}
	return nil
}

// UploadFile accepts one bounded desktop/automation chunk. A probe with only
// an ID recovers the offset and, after a lost final acknowledgement, metadata.
func (s *Store) UploadFile(ctx context.Context, owner, roleID string, t wire.ImageTransfer) (wire.ImageResult, error) {
	if t.Size < 0 || t.Size > wire.MaxFileSize {
		return wire.ImageResult{}, fileLimit()
	}
	if !t.ValidFile(true) {
		return wire.ImageResult{}, invalidFile()
	}
	var src io.Reader
	if t.Data != "" || t.Final {
		src = base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(t.Data))
	}
	return s.appendFile(ctx, owner, roleID, t, src, false)
}

// PeerFileID lets cancellation identify a transfer before its first receipt,
// including while the receiver is still reading the first request.
func PeerFileID(owner, roleID, sourceID, name, digest string) string {
	return "file_" + model.Hash([5]string{owner, roleID, sourceID, name, digest})
}

// ReceivePeerFile binds the recipient ID to one immutable source and owner.
// A nil reader only probes; an empty file needs an explicit zero-byte reader.
// Offsets advance only after an intact request body is closed on disk.
func (s *Store) ReceivePeerFile(ctx context.Context, owner, roleID, sourceID, name, digest string, size, offset int, src io.Reader) (wire.ImageResult, error) {
	if size < 0 || size > wire.MaxFileSize {
		return wire.ImageResult{}, fileLimit()
	}
	if !validDigest(digest) {
		return wire.ImageResult{}, fileDigest()
	}
	if owner == "" || !wire.ValidFileID(sourceID) || !wire.ValidFileName(name) || offset < 0 || offset > size {
		return wire.ImageResult{}, invalidFile()
	}
	id := PeerFileID(owner, roleID, sourceID, name, digest)
	t := wire.ImageTransfer{ID: id, Name: name, Size: size, Offset: offset, SHA256: digest}
	return s.appendFile(ctx, owner, roleID, t, src, true)
}

func (s *Store) startFile(owner, roleID string, t wire.ImageTransfer, peer, probe bool) (*upload, wire.ImageResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clean()
	id := t.ID
	u := s.drafts[id]
	if u == nil {
		if (!peer && id != "") || !wire.ValidFileName(t.Name) {
			return nil, wire.ImageResult{}, invalidFile()
		}
		if probe {
			return nil, wire.ImageResult{ID: id}, nil
		}
		if t.Offset != 0 {
			return nil, wire.ImageResult{}, fileOffset()
		}
		if err := s.reserveFileLocked(owner, t.Size); err != nil {
			return nil, wire.ImageResult{}, err
		}
		if !peer {
			id = "file_" + model.ID()
		}
		u = &upload{owner: owner, roleID: roleID, name: t.Name, tempPath: s.pending(model.ID()),
			original: &fileProgress{size: t.Size, digest: t.SHA256, sum: sha256.New()}}
		s.drafts[id] = u
	}
	if u.original == nil || u.owner != owner || u.roleID != roleID || u.revoked ||
		(peer && (u.name != t.Name || u.original.size != t.Size || u.original.digest != t.SHA256)) {
		return nil, wire.ImageResult{}, invalidFile()
	}
	if u.inspecting {
		return nil, wire.ImageResult{}, wire.FailKey("busy", "err.quickinput.chat_busy_retry")
	}
	if probe {
		return nil, u.fileStatus(id), nil
	}
	if u.file.Hash != "" || u.offset != t.Offset {
		return nil, wire.ImageResult{}, fileOffset()
	}
	u.inspecting = true
	return u, wire.ImageResult{ID: id}, nil
}

func (u *upload) fileStatus(id string) wire.ImageResult {
	out := wire.ImageResult{ID: id, Next: u.offset}
	u.expires = time.Now().Add(20 * time.Minute)
	if u.file.Hash != "" {
		meta := u.file.Image
		out.Done, out.Image = true, &meta
		u.expires = time.Now().Add(24 * time.Hour)
	}
	return out
}

// Hold neither the store lock nor an open file across a network read. The
// active reservation excludes other writers; discard marks it revoked.
func (s *Store) appendFile(ctx context.Context, owner, roleID string, t wire.ImageTransfer, src io.Reader, peer bool) (wire.ImageResult, error) {
	if err := ctx.Err(); err != nil {
		return wire.ImageResult{}, err
	}
	s.once.Do(s.initDirs)
	u, out, err := s.startFile(owner, roleID, t, peer, src == nil)
	if err != nil || u == nil {
		return out, err
	}
	remaining := u.original.size - t.Offset
	limit := min(wire.FileChunk, remaining)
	if peer {
		limit = min(wire.PeerFileChunk, remaining)
	}
	buf, err := readFileChunk(ctx, src, limit)
	if err == nil && ((len(buf) == 0 && remaining != 0) || (!peer && t.Final != (len(buf) == remaining))) {
		err = invalidFile()
	}
	var writeErr error
	if err == nil {
		writeErr = u.writeFileChunk(buf)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	u.inspecting = false
	if u.revoked || writeErr != nil {
		s.drop(out.ID)
		return wire.ImageResult{}, invalidFile()
	}
	if err != nil {
		// No bytes were written. Keep any previously acknowledged prefix.
		if t.Offset == 0 {
			s.drop(out.ID)
		}
		return wire.ImageResult{}, err
	}
	u.offset += len(buf)
	if u.offset == u.original.size {
		sum := hex.EncodeToString(u.original.sum.Sum(nil))
		if u.original.digest != "" && sum != u.original.digest {
			s.drop(out.ID)
			return wire.ImageResult{}, fileDigest()
		}
		meta := wire.Image{ID: out.ID, Name: u.name, Size: u.offset, Kind: "file", Format: "file", SHA256: sum}
		u.file = File{Image: meta, Hash: sum, Path: u.tempPath}
		u.original.sum = nil
	}
	return u.fileStatus(out.ID), nil
}

func readFileChunk(ctx context.Context, src io.Reader, limit int) ([]byte, error) {
	// The extra byte detects bodies exceeding the declared file or chunk cap.
	var data bytes.Buffer
	data.Grow(limit + 1 + bytes.MinRead)
	n, err := io.Copy(&data, io.LimitReader(src, int64(limit)+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || n > int64(limit) {
		return nil, invalidFile()
	}
	return data.Bytes(), nil
}

func (u *upload) writeFileChunk(data []byte) error {
	flags := os.O_WRONLY
	if u.offset == 0 {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := os.OpenFile(u.tempPath, flags, 0600)
	if err != nil {
		return err
	}
	_, err = file.WriteAt(data, int64(u.offset))
	if e := file.Close(); err == nil {
		err = e
	}
	if err == nil {
		u.original.sum.Write(data)
	}
	return err
}
