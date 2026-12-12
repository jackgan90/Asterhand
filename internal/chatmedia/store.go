package chatmedia

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

type File struct {
	Image wire.Image
	Hash  string
	Path  string
}

type upload struct {
	owner, name string
	offset      int
	pinned      bool
	inspecting  bool
	expires     time.Time
	file        File
}

type Store struct {
	root      string
	once      sync.Once
	mu        sync.Mutex
	drafts    map[string]*upload
	live      map[string]bool
	jobs      chan struct{}
	previewMu sync.Mutex
}

func Open(root string) *Store {
	s := &Store{root: root, drafts: map[string]*upload{}, jobs: make(chan struct{}, 2)}
	if _, err := os.Stat(root); err == nil {
		s.once.Do(s.initDirs)
	}
	return s
}
func (s *Store) initDirs() {
	root := s.root
	// Temporary files never have durable owners. Sent originals have their own
	// content-addressed links before the runtime sees a submission.
	for _, dir := range []string{"pending", "objects", "refs", "turns", "cache"} {
		if os.MkdirAll(filepath.Join(root, dir), 0700) != nil {
			continue
		}
		if dir == "pending" || dir == "cache" {
			entries, _ := os.ReadDir(filepath.Join(root, dir))
			for _, entry := range entries {
				if !entry.IsDir() {
					_ = os.Remove(filepath.Join(root, dir, entry.Name()))
				}
			}
		}
	}
}

func (s *Store) acquire(ctx context.Context) error {
	select {
	case s.jobs <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Store) release() { <-s.jobs }

func (s *Store) pending(id string) string { return filepath.Join(s.root, "pending", id+".part") }
func (s *Store) drop(id string) {
	_ = os.Remove(s.pending(id))
	delete(s.drafts, id)
}
func (s *Store) clean() {
	now := time.Now()
	for id, u := range s.drafts {
		if !s.live[id] && !u.inspecting && now.After(u.expires) {
			s.drop(id)
		}
	}
}

// UpdateReferences receives a snapshot of the editor, queue and dispatching turn.
// Only the desktop editor can abandon its own temporary files. Automation uploads
// and reusable IDs backed by the archive keep their normal lifetime.
func (s *Store) UpdateReferences(live map[string]bool, discard []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = live
	for _, id := range discard {
		u := s.drafts[id]
		if u != nil && u.owner == "" && !u.pinned && !u.inspecting && !live[id] {
			s.drop(id)
		}
	}
}

func (s *Store) Upload(ctx context.Context, owner string, t wire.ImageTransfer) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	var r wire.ImageResult
	if !t.Valid(true) {
		return r, invalid()
	}
	data, err := base64.StdEncoding.DecodeString(t.Data)
	if err != nil || len(data) == 0 {
		return r, invalid()
	}
	return s.appendData(ctx, owner, t, data)
}

func (s *Store) StagePNG(ctx context.Context, owner string, data []byte) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	if len(data) == 0 || len(data) > MaxBytes {
		return wire.ImageResult{}, limit()
	}
	return s.appendData(ctx, owner, wire.ImageTransfer{Name: "generated.png", Final: true}, data)
}

func (s *Store) appendData(ctx context.Context, owner string, t wire.ImageTransfer, data []byte) (wire.ImageResult, error) {
	var r wire.ImageResult
	s.mu.Lock()
	s.clean()
	id := t.ID
	if id == "" {
		open := 0
		for _, d := range s.drafts {
			if !d.pinned {
				open++
			}
		}
		if open >= 64 {
			s.mu.Unlock()
			return r, limit()
		}
		id = model.ID()
		name := filepath.Base(strings.ReplaceAll(t.Name, "\\", "/"))
		name = strings.Map(func(c rune) rune {
			if c < 32 || c == 127 {
				return -1
			}
			return c
		}, name)
		if name == "" || len(name) > 144 {
			s.mu.Unlock()
			return r, invalid()
		}
		s.drafts[id] = &upload{owner: owner, name: name, expires: time.Now().Add(20 * time.Minute)}
	}
	u := s.drafts[id]
	if u == nil || u.owner != owner || u.offset != t.Offset || u.file.Hash != "" || u.inspecting {
		s.mu.Unlock()
		return r, invalid()
	}
	total := len(data)
	for _, d := range s.drafts {
		if !d.pinned {
			total += max(d.offset, d.file.Image.Size)
		}
	}
	if total > 1<<30 || t.Offset+len(data) > MaxBytes {
		s.drop(id)
		s.mu.Unlock()
		return r, limit()
	}
	path := s.pending(id)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		s.drop(id)
		s.mu.Unlock()
		return r, invalid()
	}
	u.offset += len(data)
	r = wire.ImageResult{ID: id, Next: u.offset, Done: t.Final}
	if !t.Final {
		s.mu.Unlock()
		return r, nil
	}
	u.inspecting = true
	s.mu.Unlock()
	file, err := s.inspect(ctx, id, u.name, path)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.drop(id)
		return wire.ImageResult{}, err
	}
	u.inspecting = false
	u.file = file
	u.expires = time.Now().Add(24 * time.Hour)
	r.Image = &file.Image
	return r, nil
}

func (s *Store) inspect(ctx context.Context, id, name, path string) (File, error) {
	if err := s.acquire(ctx); err != nil {
		return File{}, err
	}
	defer s.release()
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, invalid()
	}
	var im image.Image
	var kind string
	if isFloatFormat(data) || bytes.HasPrefix(data, []byte("DDS ")) {
		im, kind, err = rawTexture(data, wire.ImageTransfer{})
	} else {
		im, kind, err = decode(data, name)
	}
	if err != nil {
		return File{}, err
	}
	meta := wire.Image{ID: id, Name: name, Format: kind, Width: im.Bounds().Dx(), Height: im.Bounds().Dy(), Size: len(data)}
	describeTexture(&meta, data)
	return File{Image: meta, Hash: model.Digest(data), Path: path}, nil
}

func (s *Store) Resolve(owner string, ids []string) ([]File, error) {
	if len(ids) > wire.MaxImages {
		return nil, limit()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []File
	total := 0
	for _, id := range ids {
		d := s.drafts[id]
		if d == nil || d.owner != owner || d.file.Hash == "" {
			return nil, invalid()
		}
		total += d.file.Image.Size
		if total > MaxTotal {
			return nil, limit()
		}
		d.expires = time.Now().Add(24 * time.Hour)
		result = append(result, d.file)
	}
	return result, nil
}

func (s *Store) ref(conv, id string) string {
	return filepath.Join(s.root, "refs", model.Hash([2]string{conv, id}))
}
func (s *Store) manifest(conv, turn string) string {
	return filepath.Join(s.root, "turns", model.Hash([2]string{conv, turn}))
}
func (s *Store) object(hash string) string { return filepath.Join(s.root, "objects", hash) }

type stored struct {
	Image wire.Image
	Hash  string
}

func (s *Store) persist(conv string, f *File) error {
	path := s.object(f.Hash)
	if err := os.Link(f.Path, path); err != nil && !os.IsExist(err) {
		data, e := os.ReadFile(f.Path)
		if e != nil || model.Digest(data) != f.Hash || os.WriteFile(path, data, 0600) != nil {
			return invalid()
		}
	}
	f.Path = path
	b, _ := json.Marshal(stored{f.Image, f.Hash})
	if err := os.WriteFile(s.ref(conv, f.Image.ID), b, 0600); err != nil {
		return invalid()
	}
	return nil
}
func (s *Store) Pin(conv, turn string, files []File) error {
	refs := make([]wire.Image, 0, len(files))
	for i, f := range files {
		if err := s.persist(conv, &files[i]); err != nil {
			return err
		}
		refs = append(refs, f.Image)
	}
	b, _ := json.Marshal(refs)
	if os.WriteFile(s.manifest(conv, turn), b, 0600) != nil {
		return invalid()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, file := range files {
		if d := s.drafts[file.Image.ID]; d != nil && !d.pinned {
			d.file, d.pinned = file, true
			_ = os.Remove(s.pending(file.Image.ID))
		}
	}
	return nil
}

func (s *Store) History(conv, turn string) []wire.Image {
	var refs []wire.Image
	if data, err := os.ReadFile(s.manifest(conv, turn)); err == nil {
		_ = json.Unmarshal(data, &refs)
	}
	return refs
}

func (s *Store) file(owner, conv, id string) (File, error) {
	if conv != "" {
		b, err := os.ReadFile(s.ref(conv, id))
		var v stored
		if err == nil && json.Unmarshal(b, &v) == nil && len(v.Hash) == 64 && wire.ValidID(v.Hash) {
			return File{v.Image, v.Hash, s.object(v.Hash)}, nil
		}
	}
	files, err := s.Resolve(owner, []string{id})
	if err != nil {
		return File{}, err
	}
	return files[0], nil
}

func (s *Store) Decode(ctx context.Context, f File, fn func(image.Image) error) error {
	return s.decodeView(ctx, f, wire.ImageTransfer{}, func(src image.Image) error { return fn(render(src, 0)) })
}
func (s *Store) decodeView(ctx context.Context, f File, t wire.ImageTransfer, fn func(image.Image) error) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	data, err := os.ReadFile(f.Path)
	// Pin can retire the pending link after a reader resolved this ID.
	if os.IsNotExist(err) {
		data, err = os.ReadFile(s.object(f.Hash))
	}
	if err != nil || model.Digest(data) != f.Hash {
		return invalid()
	}
	var im image.Image
	if f.Image.Format == "dds" || f.Image.HDR {
		im, _, err = rawTexture(data, t)
	} else {
		if t.Mip != 0 || t.Layer != 0 || t.Slice != 0 || t.Face != "" {
			return invalid()
		}
		im, _, err = decode(data, f.Image.Name)
	}
	if err != nil {
		return err
	}
	return fn(im)
}

// Import resolves a runtime-owned snapshot only when the user opens or scrolls to it.
type Import func(context.Context, string) ([]byte, error)

func (s *Store) remote(ctx context.Context, conv, id string, fetch Import) (File, error) {
	key := model.Hash([2]string{conv, id})
	path := filepath.Join(s.root, "cache", key+".raw")
	defer os.Remove(path)
	data, err := fetch(ctx, id)
	if err != nil || len(data) > MaxBytes || os.WriteFile(path, data, 0600) != nil {
		return File{}, invalid()
	}
	f, err := s.inspect(ctx, id, "image", path)
	if err != nil {
		_ = os.Remove(path)
		return File{}, err
	}
	f.Image.Name = "image." + f.Image.Format
	if err = s.persist(conv, &f); err != nil {
		return File{}, err
	}
	return f, nil
}

func (s *Store) Read(ctx context.Context, owner, conv string, t wire.ImageTransfer, fetch Import) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	var out wire.ImageResult
	if !t.Valid(false) {
		return out, invalid()
	}
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	f, err := s.file(owner, conv, t.ID)
	if err != nil && strings.HasPrefix(t.ID, "remote_") && conv != "" && fetch != nil {
		f, err = s.remote(ctx, conv, t.ID, fetch)
	}
	if err != nil {
		return out, err
	}
	if t.Variant == "pixel" {
		err = s.decodeView(ctx, f, t, func(src image.Image) error {
			values, err := pixel(src, t.X, t.Y)
			out = wire.ImageResult{ID: t.ID, Image: &f.Image, RGBA: values, SampleFormat: sampleFormat(src), Done: true}
			return err
		})
		return out, err
	}
	if t.Exposure != 0 && !f.Image.HDR {
		return out, invalid()
	}
	path := f.Path
	if t.Variant != "original" {
		view := t
		view.Offset = 0
		path = filepath.Join(s.root, "cache", model.Hash([]any{f.Hash, view})+".png")
		if _, err = os.Stat(path); err != nil {
			s.trimCache()
			err = s.decodeView(ctx, f, t, func(im image.Image) error {
				im = render(im, t.Exposure)
				if t.Variant == "thumbnail" {
					im = Resize(im, 320)
				}
				data, err := PNG(isolate(im, t.Channel))
				if err != nil {
					return err
				}
				return os.WriteFile(path, data, 0600)
			})
			if err != nil {
				_ = os.Remove(path)
				return out, invalid()
			}
		}
	}
	file, err := os.Open(path)
	if os.IsNotExist(err) && t.Variant == "original" {
		file, err = os.Open(s.object(f.Hash))
	}
	if err != nil {
		return out, invalid()
	}
	defer file.Close()
	b := make([]byte, wire.ImageChunk+1)
	n, err := file.ReadAt(b, int64(t.Offset))
	if n == 0 || err != nil && err != io.EOF {
		return out, invalid()
	}
	end := min(n, wire.ImageChunk)
	return wire.ImageResult{ID: t.ID, Next: t.Offset + end, Done: n <= wire.ImageChunk, Data: base64.StdEncoding.EncodeToString(b[:end]), Image: &f.Image}, nil
}
