package chatmedia

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

// Readers can resolve a draft just before Pin retires the staging link.
// Only its content-addressed object is a valid alternative.
func (s *Store) readFile(ctx context.Context, owner, conv string, t wire.ImageTransfer, size int) (wire.ImageResult, error) {
	if err := ctx.Err(); err != nil {
		return wire.ImageResult{}, err
	}
	s.once.Do(s.initDirs)
	if !t.ValidFile(false) {
		return wire.ImageResult{}, invalidFile()
	}
	im, file, err := s.openFile(owner, conv, t.ID)
	if err != nil {
		return wire.ImageResult{}, err
	}
	defer file.Close()
	if t.Offset > im.Size {
		return wire.ImageResult{}, fileOffset()
	}
	data := make([]byte, min(size, im.Size-t.Offset))
	if n, err := file.ReadAt(data, int64(t.Offset)); err != nil || n != len(data) {
		return wire.ImageResult{}, invalidFile()
	}
	next := t.Offset + len(data)
	return wire.ImageResult{ID: t.ID, Next: next, Done: next == im.Size, Image: &im, Data: base64.StdEncoding.EncodeToString(data)}, nil
}

// OpenArchivedFile never falls back to a draft. The caller verifies the digest
// while copying and closes the read handle, without receiving an object path.
func (s *Store) OpenArchivedFile(conv, id string) (wire.Image, io.ReadCloser, error) {
	if !wire.ValidID(conv) || !wire.ValidFileID(id) {
		return wire.Image{}, nil, invalidFile()
	}
	s.once.Do(s.initDirs)
	im, src, err := s.openFile("", conv, id)
	if err != nil {
		return wire.Image{}, nil, err
	}
	return im, src, nil
}

func (s *Store) openFile(owner, conv, id string) (wire.Image, *os.File, error) {
	f, err := s.file(owner, conv, id)
	if err != nil || f.Image.ID != id || f.Image.Kind != "file" || f.Image.SHA256 != f.Hash ||
		!validDigest(f.Hash) || f.Image.Size < 0 || f.Image.Size > wire.MaxFileSize {
		return wire.Image{}, nil, invalidFile()
	}
	file, err := os.Open(f.Path)
	if os.IsNotExist(err) && conv == "" {
		file, err = os.Open(s.object(f.Hash))
	}
	if err != nil {
		return wire.Image{}, nil, invalidFile()
	}
	info, err := file.Stat()
	if err != nil || info.Size() != int64(f.Image.Size) || !info.Mode().IsRegular() {
		file.Close()
		return wire.Image{}, nil, invalidFile()
	}
	return f.Image, file, nil
}

// archiveObject is serialized with GC. Hard links preserve the already
// hashed upload. On filesystems without hard links, copy and verify to a
// private temp file before atomically publishing the content-addressed name.
func (s *Store) archiveObject(f File, path string) error {
	if !validDigest(f.Hash) {
		return invalid()
	}
	if f.Image.Kind == "file" {
		// A draft can spend hours in a queue. Do not publish changed bytes,
		// even on the hard-link fast path or when reusing an existing object.
		if _, err := os.Stat(path); err == nil {
			return copyAndVerify(io.Discard, path, f)
		}
		if err := copyAndVerify(io.Discard, f.Path, f); err != nil {
			return err
		}
	}
	if err := os.Link(f.Path, path); err == nil || os.IsExist(err) {
		return nil
	}
	return s.publish(path, func(temp *os.File) error {
		return copyAndVerify(temp, f.Path, f)
	})
}

func copyAndVerify(dst io.Writer, path string, f File) error {
	src, err := os.Open(path)
	if err != nil {
		return invalid()
	}
	defer src.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(src, int64(f.Image.Size)+1))
	if err != nil || n != int64(f.Image.Size) || hex.EncodeToString(sum.Sum(nil)) != f.Hash {
		if f.Image.Kind == "file" {
			return fileDigest()
		}
		return invalid()
	}
	return nil
}

func (s *Store) publishMetadata(path string, data []byte) error {
	return s.publish(path, func(temp *os.File) error {
		_, err := temp.Write(data)
		return err
	})
}

func (s *Store) publish(path string, write func(*os.File) error) error {
	temp, err := os.CreateTemp(filepath.Join(s.root, "pending"), "archive-*.part")
	if err != nil {
		return invalid()
	}
	defer os.Remove(temp.Name())
	err = write(temp)
	if e := temp.Close(); err == nil {
		err = e
	}
	if err != nil || os.Rename(temp.Name(), path) != nil {
		return invalid()
	}
	return nil
}
