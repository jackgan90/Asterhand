package chatmedia

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

type File struct {
	Image wire.Image
	Hash  string
	Path  string
}

type upload struct {
	owner, name string
	roleID      string
	tempPath    string
	offset      int
	pinned      bool
	inspecting  bool
	revoked     bool
	expires     time.Time
	file        File
	original    *fileProgress
}

type Store struct {
	root                   string
	once                   sync.Once
	mu                     sync.Mutex
	drafts                 map[string]*upload
	live                   map[string]bool
	jobs                   chan struct{}
	largeFloat             chan struct{}
	removed                map[string]struct{}
	cacheMu                sync.Mutex
	trimMu                 sync.Mutex
	objectMu               sync.Mutex
	onPersist              func(conv, imageID, hash string) error
	previews               map[string]*mediaWork
	decoderMu              sync.RWMutex
	decoderBinary          string
	decoderDir             string
	onBeforeLargeFloatWait func()
}

// SetPersistRefHook registers a callback invoked under objectMu whenever a
// content-addressed image blob and conversation ref are durably written
// (covering user uploads, peer images, and runtime remote_ imports).
func (s *Store) SetPersistRefHook(fn func(conv, imageID, hash string) error) {
	if s == nil {
		return
	}
	s.objectMu.Lock()
	s.onPersist = fn
	s.objectMu.Unlock()
}

func Open(root string) *Store {
	s := &Store{root: root, drafts: map[string]*upload{}, jobs: make(chan struct{}, 2), largeFloat: make(chan struct{}, 1)}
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

type decodeJob struct {
	ctx   context.Context
	store *Store
	large bool
}

func (s *Store) acquire(ctx context.Context) (*decodeJob, error) {
	select {
	case s.jobs <- struct{}{}:
		return &decodeJob{ctx: ctx, store: s}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The codec knows the decoded dimensions only after validating the header.
// Bound simultaneous large RGBA32F buffers, including the caller's use of
// the pixels. Keep the ordinary slot while waiting to bound raw inputs too.
func (job *decodeJob) reserveLargeFloat() error {
	if job.large {
		return nil
	}
	if hook := job.store.onBeforeLargeFloatWait; hook != nil {
		hook()
	}
	select {
	case job.store.largeFloat <- struct{}{}:
		job.large = true
		return nil
	case <-job.ctx.Done():
		return job.ctx.Err()
	}
}

func (job *decodeJob) reserveFloat(width, height int) error {
	if int64(width)*int64(height)*16 < 128<<20 {
		return nil
	}
	return job.reserveLargeFloat()
}

func (job *decodeJob) release() {
	if job.large {
		<-job.store.largeFloat
	}
	<-job.store.jobs
}

func (s *Store) pending(id string) string { return filepath.Join(s.root, "pending", id+".part") }

// Windows can refuse to unlink an open file. Keep its *physical* name only,
// so a later retry can never delete a replacement with the same logical ID.
func (s *Store) retire(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		if s.removed == nil {
			s.removed = make(map[string]struct{})
		}
		s.removed[path] = struct{}{}
	} else {
		delete(s.removed, path)
	}
}
func (s *Store) drop(id string) {
	if u := s.drafts[id]; u != nil {
		s.retire(u.tempPath)
	}
	delete(s.drafts, id)
}
func (s *Store) clean() {
	for path := range s.removed {
		s.retire(path)
	}
	now := time.Now()
	for id, u := range s.drafts {
		if !s.live[id] && !u.inspecting && now.After(u.expires) {
			s.drop(id)
		}
	}
}

// UpdateReferences abandons files owned by the local desktop editor.
func (s *Store) UpdateReferences(live map[string]bool, discard []string) {
	s.UpdateOwnerReferences("", live, discard)
}

// A pairing may be revoked between files in a batch. An upload still being
// inspected is handled by the receiver's post-transfer authorization check.
func (s *Store) DiscardIncoming(ownerPrefix string) {
	if ownerPrefix == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, u := range s.drafts {
		if strings.HasPrefix(u.owner, ownerPrefix) && !u.pinned && !s.live[id] {
			s.abandon(id, u)
		}
	}
}

// TagDraftRole records the owning roleID on a staged draft (desktop,
// CLI/MCP automation, image generation, or incoming peer upload) so permanent
// role deletion can immediately reclaim its unpinned staging quota.
func (s *Store) TagDraftRole(id, roleID string) {
	if s == nil || id == "" || roleID == "" {
		return
	}
	s.mu.Lock()
	if u := s.drafts[id]; u != nil {
		u.roleID = roleID
	}
	s.mu.Unlock()
}

// PurgeRoleDrafts discards all unpinned temporary drafts tagged with roleID
// (or owned by local-role:<roleID>) that are not live elsewhere. Any upload or
// streaming peer transfer still being received/inspected is marked revoked so
// it is dropped immediately before publication.
func (s *Store) PurgeRoleDrafts(roleID string, live map[string]bool) {
	if s == nil || roleID == "" {
		return
	}
	localOwner := "local-role:" + roleID
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = live
	for id, u := range s.drafts {
		if (u.roleID == roleID || u.owner == localOwner) && !u.pinned && !live[id] {
			if u.inspecting {
				u.revoked = true
			} else {
				s.drop(id)
			}
		}
	}
}

// UpdateOwnerReferences receives a complete snapshot of references from all
// editors, the queue and dispatching turn. Only the specified owner's unclaimed
// temporary files can be discarded.
func (s *Store) UpdateOwnerReferences(owner string, live map[string]bool, discard []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = live
	for _, id := range discard {
		u := s.drafts[id]
		if u != nil && u.owner == owner && !u.pinned && !live[id] {
			s.abandon(id, u)
		}
	}
}

// The writer releases its reservation after finishing the current chunk.
// Never let a concurrent cancellation publish a partially received file.
func (s *Store) abandon(id string, u *upload) {
	if !u.inspecting {
		s.drop(id)
	} else if u.original != nil {
		u.revoked = true
	}
}

func (s *Store) Upload(ctx context.Context, owner string, t wire.ImageTransfer) (wire.ImageResult, error) {
	return s.UploadForRole(ctx, owner, "", t)
}

func (s *Store) UploadForRole(ctx context.Context, owner, roleID string, t wire.ImageTransfer) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	var r wire.ImageResult
	if !t.Valid(true) {
		return r, invalid()
	}
	data, err := base64.StdEncoding.DecodeString(t.Data)
	if err != nil || len(data) == 0 {
		return r, invalid()
	}
	return s.appendData(ctx, owner, roleID, t, data)
}

func (s *Store) StagePNG(ctx context.Context, owner string, data []byte) (wire.ImageResult, error) {
	return s.StagePNGForRole(ctx, owner, "", data)
}

func (s *Store) StagePNGForRole(ctx context.Context, owner, roleID string, data []byte) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	if len(data) == 0 || len(data) > MaxBytes {
		return wire.ImageResult{}, limit()
	}
	return s.appendData(ctx, owner, roleID, wire.ImageTransfer{Name: "generated.png", Final: true}, data)
}

const (
	maxPendingImages = 64
	maxPendingBytes  = 1 << 30
)

func (s *Store) pendingUsageLocked() (count, size int) {
	for _, d := range s.drafts {
		if !d.pinned && d.original == nil {
			count++
			size += max(d.offset, d.file.Image.Size)
		}
	}
	return count, size
}

func snapshotName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	return strings.Map(func(c rune) rune {
		if c < 32 || c == 127 {
			return -1
		}
		return c
	}, name)
}

func (s *Store) appendData(ctx context.Context, owner, roleID string, t wire.ImageTransfer, data []byte) (wire.ImageResult, error) {
	var r wire.ImageResult
	s.mu.Lock()
	s.clean()
	open, total := s.pendingUsageLocked()
	id := t.ID
	if id == "" {
		if open >= maxPendingImages {
			s.mu.Unlock()
			return r, limit()
		}
		id = model.ID()
		name := snapshotName(t.Name)
		if name == "" || len(name) > 144 {
			s.mu.Unlock()
			return r, invalid()
		}
		s.drafts[id] = &upload{owner: owner, roleID: roleID, name: name, tempPath: s.pending(id), expires: time.Now().Add(20 * time.Minute)}
	}
	u := s.drafts[id]
	if u == nil || u.original != nil || u.owner != owner || u.offset != t.Offset || u.file.Hash != "" || u.inspecting || u.revoked {
		s.mu.Unlock()
		return r, invalid()
	}
	if roleID != "" && u.roleID == "" {
		u.roleID = roleID
	}
	if total+len(data) > maxPendingBytes || t.Offset+len(data) > MaxBytes {
		s.drop(id)
		s.mu.Unlock()
		return r, limit()
	}
	path := u.tempPath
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
	if u.revoked {
		s.drop(id)
		return wire.ImageResult{}, wire.FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	u.inspecting = false
	u.file = file
	u.expires = time.Now().Add(24 * time.Hour)
	r.Image = &file.Image
	return r, nil
}

func (s *Store) inspect(ctx context.Context, id, name, path string) (File, error) {
	job, err := s.acquire(ctx)
	if err != nil {
		return File{}, err
	}
	defer job.release()
	header, digest, size, err := readFileDigestAndHeader(path)
	if err != nil {
		if isLimitErr(err) {
			return File{}, err
		}
		return File{}, invalid()
	}
	if isExternalTextureHeader(header, name) {
		return s.inspectExternal(job, id, name, path, header, digest, size)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, invalid()
	}
	im, kind, err := job.decode(data, name)
	if err != nil {
		return File{}, err
	}
	meta := wire.Image{
		ID: id, Name: name, Format: kind, Size: len(data),
		Width: im.Bounds().Dx(), Height: im.Bounds().Dy(),
	}
	return File{Image: meta, Hash: digest, Path: path}, nil
}

func (s *Store) inspectExternal(job *decodeJob, id, name, path string, header []byte, digest string, size int) (File, error) {
	if err := job.reserveFloatForHeader(header, 0); err != nil {
		return File{}, err
	}
	resp, err := s.runDecoder(job.ctx, decoderRequest{
		Op:        decoderOpInspect,
		InputPath: path,
		Name:      name,
	})
	if err != nil {
		return File{}, err
	}
	meta := wire.Image{
		ID: id, Name: name, Format: resp.Format, Size: size,
		Width: resp.Width, Height: resp.Height,
		HDR: resp.HDR, Texture: resp.Texture,
		Mips: resp.Mips, Layers: resp.Layers, Faces: resp.Faces, Depth: resp.Depth,
	}
	return File{Image: meta, Hash: digest, Path: path}, nil
}

func (s *Store) Resolve(owner string, ids []string) ([]File, error) {
	if len(ids) > wire.MaxImages {
		return nil, limit()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []File
	var imageBytes, fileBytes int64
	for _, id := range ids {
		d := s.drafts[id]
		if d == nil || d.owner != owner || d.file.Hash == "" || d.revoked || (!s.live[id] && time.Now().After(d.expires)) {
			if strings.HasPrefix(id, "file_") {
				return nil, invalidFile()
			}
			return nil, invalid()
		}
		if d.original != nil {
			fileBytes += int64(d.file.Image.Size)
		} else {
			imageBytes += int64(d.file.Image.Size)
		}
		if fileBytes > wire.MaxFileTotal {
			return nil, fileLimit()
		}
		if imageBytes > MaxTotal {
			return nil, limit()
		}
		d.expires = time.Now().Add(24 * time.Hour)
		result = append(result, d.file)
	}
	return result, nil
}

func (s *Store) ref(conv, id string) string {
	return filepath.Join(s.root, "refs", model.ConversationMediaRefKey(conv, id))
}
func (s *Store) manifest(conv, turn string) string {
	return filepath.Join(s.root, "turns", model.ConversationMediaRefKey(conv, turn))
}
func (s *Store) object(hash string) string { return filepath.Join(s.root, "objects", hash) }

type stored struct {
	Image wire.Image
	Hash  string
}

func (s *Store) persist(conv string, f *File) error {
	path := s.object(f.Hash)
	s.objectMu.Lock()
	defer s.objectMu.Unlock()
	if err := s.archiveObject(*f, path); err != nil {
		return err
	}
	f.Path = path
	b, _ := json.Marshal(stored{f.Image, f.Hash})
	refPath := s.ref(conv, f.Image.ID)
	if err := s.publishMetadata(refPath, b); err != nil {
		return invalid()
	}
	if s.onPersist != nil && conv != "" {
		if err := s.onPersist(conv, f.Image.ID, f.Hash); err != nil {
			_ = os.Remove(refPath)
			return invalid()
		}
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
	if s.publishMetadata(s.manifest(conv, turn), b) != nil {
		return invalid()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, file := range files {
		if d := s.drafts[file.Image.ID]; d != nil && !d.pinned {
			d.file, d.pinned = file, true
			s.retire(d.tempPath)
			d.tempPath = ""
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
		if strings.HasPrefix(id, "file_") {
			return File{}, invalidFile()
		}
	}
	files, err := s.Resolve(owner, []string{id})
	if err != nil {
		return File{}, err
	}
	return files[0], nil
}

func (s *Store) Decode(ctx context.Context, f File, fn func(image.Image) error) error {
	if f.Image.Kind == "file" {
		return invalidFile()
	}
	if isExternalTextureFile(f) {
		return s.decodeExternalModelInput(ctx, f, fn)
	}
	return s.decodeWebView(ctx, f, wire.ImageTransfer{}, fn)
}

func (s *Store) decodeExternalModelInput(ctx context.Context, f File, fn func(image.Image) error) error {
	s.once.Do(s.initDirs)
	job, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer job.release()
	srcPath, header, cleanup, err := s.resolveVerifiedSource(f)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := job.reserveFloatForHeader(header, 0); err != nil {
		return err
	}
	temp := filepath.Join(s.root, "cache", "model-"+model.ID()+".png.part")
	defer os.Remove(temp)
	if _, err := s.runDecoder(ctx, decoderRequest{
		Op:         decoderOpModelInput,
		InputPath:  srcPath,
		Name:       f.Image.Name,
		OutputPath: temp,
	}); err != nil {
		return err
	}
	outFile, err := os.Open(temp)
	if err != nil {
		return invalid()
	}
	im, decErr := png.Decode(outFile)
	_ = outFile.Close()
	if decErr != nil {
		return invalid()
	}
	return fn(im)
}

func (s *Store) decodeWebView(ctx context.Context, f File, t wire.ImageTransfer, fn func(image.Image) error) error {
	if f.Image.Kind == "file" {
		return invalidFile()
	}
	if t.Mip != 0 || t.Layer != 0 || t.Slice != 0 || t.Face != "" {
		return invalid()
	}
	job, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer job.release()
	data, err := os.ReadFile(f.Path)
	// Pin can retire the pending link after a reader resolved this ID.
	if os.IsNotExist(err) {
		data, err = os.ReadFile(s.object(f.Hash))
	}
	if err != nil || model.Digest(data) != f.Hash {
		return invalid()
	}
	im, _, err := job.decode(data, f.Image.Name)
	if err != nil {
		return err
	}
	return fn(im)
}

func (s *Store) readExternalPixel(ctx context.Context, f File, t wire.ImageTransfer) (wire.ImageResult, error) {
	if f.Image.Format != "dds" && (t.Mip != 0 || t.Layer != 0 || t.Slice != 0 || t.Face != "") {
		return wire.ImageResult{}, invalid()
	}
	job, err := s.acquire(ctx)
	if err != nil {
		return wire.ImageResult{}, err
	}
	defer job.release()
	srcPath, header, cleanup, err := s.resolveVerifiedSource(f)
	if err != nil {
		return wire.ImageResult{}, err
	}
	defer cleanup()
	if err := job.reserveFloatForHeader(header, t.Mip); err != nil {
		return wire.ImageResult{}, err
	}
	resp, err := s.runDecoder(ctx, decoderRequest{
		Op:        decoderOpPixel,
		InputPath: srcPath,
		Name:      f.Image.Name,
		X:         t.X,
		Y:         t.Y,
		Mip:       t.Mip,
		Layer:     t.Layer,
		Face:      t.Face,
		Slice:     t.Slice,
	})
	if err != nil {
		return wire.ImageResult{}, err
	}
	return wire.ImageResult{ID: t.ID, Image: &f.Image, RGBA: resp.RGBA, SampleFormat: resp.SampleFormat, Done: true}, nil
}

// Import resolves a runtime-owned snapshot only when the user opens or scrolls to it.
type Import func(context.Context, string) ([]byte, error)

func (s *Store) remote(ctx context.Context, conv, id string, fetch Import) (File, error) {
	key := model.ConversationMediaRefKey(conv, id)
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
	if t.Variant == "file" {
		return s.readFile(ctx, owner, conv, t, wire.FileChunk)
	}
	return s.read(ctx, owner, conv, t, fetch, wire.ImageChunk)
}

// ReadPeerRange is used after the receiver has verified ownership. The
// sender splits the result into ordinary desktop or automation frames.
func (s *Store) ReadPeerRange(ctx context.Context, owner, conv string, t wire.ImageTransfer, fetch Import) (wire.ImageResult, error) {
	if t.Variant == "file" {
		return s.readFile(ctx, owner, conv, t, wire.PeerImageRange)
	}
	return s.read(ctx, owner, conv, t, fetch, wire.PeerImageRange)
}

func (s *Store) read(ctx context.Context, owner, conv string, t wire.ImageTransfer, fetch Import, size int) (wire.ImageResult, error) {
	s.once.Do(s.initDirs)
	var out wire.ImageResult
	if !t.Valid(false) || strings.HasPrefix(t.ID, "file_") {
		return out, invalid()
	}
	f, err := s.file(owner, conv, t.ID)
	if err != nil && strings.HasPrefix(t.ID, "remote_") && conv != "" && fetch != nil {
		err = s.generateOnce(ctx, s.ref(conv, t.ID), func() error {
			if _, exists := s.file(owner, conv, t.ID); exists == nil {
				return nil
			}
			_, importErr := s.remote(ctx, conv, t.ID, fetch)
			return importErr
		})
		if err == nil {
			f, err = s.file(owner, conv, t.ID)
		}
	}
	if err != nil {
		return out, err
	}
	if f.Image.Kind == "file" {
		return out, invalidFile()
	}
	if t.Variant == "pixel" {
		if isExternalTextureFile(f) {
			return s.readExternalPixel(ctx, f, t)
		}
		err = s.decodeWebView(ctx, f, t, func(src image.Image) error {
			values, err := pixel(src, t.X, t.Y)
			out = wire.ImageResult{ID: t.ID, Image: &f.Image, RGBA: values, SampleFormat: sampleFormat(src), Done: true}
			return err
		})
		return out, err
	}
	if t.Exposure != 0 && !f.Image.HDR {
		return out, invalid()
	}
	var file *os.File
	if t.Variant != "original" {
		file, err = s.preview(ctx, f, t)
	} else {
		file, err = os.Open(f.Path)
		if os.IsNotExist(err) {
			file, err = os.Open(s.object(f.Hash))
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return out, err
		}
		if key, _, ok := i18n.ErrorDetails(err); ok && key == "err.chatimage.decoder_bundle_invalid" {
			return out, err
		}
		return out, invalid()
	}
	defer file.Close()
	b := make([]byte, size+1)
	n, err := file.ReadAt(b, int64(t.Offset))
	if n == 0 || err != nil && err != io.EOF {
		return out, invalid()
	}
	end := min(n, size)
	return wire.ImageResult{ID: t.ID, Next: t.Offset + end, Done: n <= size, Data: base64.StdEncoding.EncodeToString(b[:end]), Image: &f.Image}, nil
}
