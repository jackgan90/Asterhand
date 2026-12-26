package chatmedia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
)

func isLimitErr(err error) bool {
	var we *wire.Error
	return errors.As(err, &we) && we.Code == "image_too_large"
}

const decoderBinaryEnv = "ASTERHAND_MEDIA_DECODER_BINARY"

// SetDecoderBinary overrides the isolated media decoder executable path (for
// tests and development). Passing an empty string restores default resolution.
func (s *Store) SetDecoderBinary(path string) {
	if s == nil {
		return
	}
	s.decoderMu.Lock()
	s.decoderBinary = strings.TrimSpace(path)
	s.decoderMu.Unlock()
}

// SetDecoderDirectory overrides the directory containing AsterhandMediaDecoder.exe
// and media-decoder.json verified via bundleverify.
func (s *Store) SetDecoderDirectory(dir string) {
	if s == nil {
		return
	}
	s.decoderMu.Lock()
	s.decoderDir = strings.TrimSpace(dir)
	s.decoderMu.Unlock()
}

func allowEnvDecoderOverride(sourceDigest string, inGoTest bool) bool {
	return sourceDigest == "development" || inGoTest
}

func (s *Store) resolveDecoderBinary() (string, *os.File, error) {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return s.resolveDecoderBinaryWith(buildinfo.SourceDigest, testing.Testing(), exeDir)
}

func (s *Store) resolveDecoderBinaryWith(sourceDigest string, inGoTest bool, exeDir string) (string, *os.File, error) {
	s.decoderMu.RLock()
	overrideBin := s.decoderBinary
	overrideDir := s.decoderDir
	s.decoderMu.RUnlock()

	if overrideBin != "" {
		return overrideBin, nil, nil
	}
	keys := bundleverify.ErrorKeys{Wrap: "err.chatimage.decoder_bundle_invalid"}
	if overrideDir != "" {
		guard, err := bundleverify.VerifyHelper(
			overrideDir,
			buildinfo.Version,
			sourceDigest,
			bundleverify.MediaDecoderManifest,
			bundleverify.MediaDecoderExecutable,
			keys,
		)
		if err != nil {
			return "", nil, err
		}
		return guard.Name(), guard, nil
	}
	if allowEnvDecoderOverride(sourceDigest, inGoTest) {
		if env := strings.TrimSpace(os.Getenv(decoderBinaryEnv)); env != "" {
			return env, nil, nil
		}
	}
	if exeDir == "" {
		return "", nil, i18n.Err("err.chatimage.decoder_bundle_invalid")
	}
	guard, err := bundleverify.VerifyHelper(
		exeDir,
		buildinfo.Version,
		sourceDigest,
		bundleverify.MediaDecoderManifest,
		bundleverify.MediaDecoderExecutable,
		keys,
	)
	if err != nil {
		return "", nil, err
	}
	return guard.Name(), guard, nil
}

func (s *Store) runDecoder(ctx context.Context, req decoderRequest) (decoderResponse, error) {
	if err := ctx.Err(); err != nil {
		return decoderResponse{}, err
	}
	binPath, guard, err := s.resolveDecoderBinary()
	if err != nil {
		return decoderResponse{}, err
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		if guard != nil {
			_ = guard.Close()
		}
		return decoderResponse{}, invalid()
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, defaultDecoderTimeout)
		defer cancel()
	} else {
		// Enforce an upper bound even if the caller supplied a very long deadline.
		runCtx, cancel = context.WithTimeout(ctx, defaultDecoderTimeout)
		defer cancel()
	}

	rawOut, procErr := invokeDecoderProcess(runCtx, binPath, guard, reqBytes)
	if ctx.Err() != nil {
		return decoderResponse{}, ctx.Err()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return decoderResponse{}, runCtx.Err()
	}
	resp, ok := decodeDecoderResponse(rawOut)
	if !ok {
		return decoderResponse{}, invalid()
	}
	if !resp.OK {
		return decoderResponse{}, mapDecoderError(resp)
	}
	if procErr != nil {
		return decoderResponse{}, invalid()
	}
	return resp, nil
}

func decodeDecoderResponse(raw []byte) (decoderResponse, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > decoderMaxResponseBytes {
		return decoderResponse{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var resp decoderResponse
	if err := dec.Decode(&resp); err != nil || dec.Decode(new(any)) != io.EOF {
		return decoderResponse{}, false
	}
	return resp, true
}

// readFileDigestAndHeader streams a file in bounded chunks so the parent never
// loads large multi-megabyte textures into heap just to verify SHA-256 or scan
// float headers.
func readFileDigestAndHeader(path string) (header []byte, digest string, size int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", 0, invalid()
	}
	if info.Size() > MaxBytes {
		return nil, "", 0, limit()
	}
	sum := sha256.New()
	buf := make([]byte, 32<<10)
	header = make([]byte, 0, min(headerScanLimit, int(info.Size())))
	var total int64
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > MaxBytes {
				return nil, "", 0, limit()
			}
			_, _ = sum.Write(buf[:n])
			if rem := headerScanLimit - len(header); rem > 0 {
				header = append(header, buf[:min(n, rem)]...)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, "", 0, invalid()
		}
	}
	return header, hex.EncodeToString(sum.Sum(nil)), int(total), nil
}

func copyBoundedFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return invalid()
	}
	if info.Size() > MaxBytes {
		return limit()
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(in, MaxBytes+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	if n > MaxBytes {
		_ = os.Remove(dst)
		return limit()
	}
	return nil
}

func stabilizeDraftSource(src, dst string) error {
	err := os.Link(src, dst)
	if err == nil || os.IsNotExist(err) {
		return err
	}
	return copyBoundedFile(src, dst)
}

func verifySourceDigest(path, expectedHash string) ([]byte, error) {
	header, digest, _, err := readFileDigestAndHeader(path)
	if err != nil {
		if isLimitErr(err) {
			return nil, err
		}
		return nil, invalid()
	}
	if digest != expectedHash {
		return nil, invalid()
	}
	return header, nil
}

func (s *Store) retirePath(path string) {
	if path == "" {
		return
	}
	s.mu.Lock()
	s.retire(path)
	s.mu.Unlock()
}

func (s *Store) resolveVerifiedSource(f File) (string, []byte, func(), error) {
	s.once.Do(s.initDirs)
	objPath := s.object(f.Hash)
	if filepath.Clean(f.Path) == filepath.Clean(objPath) {
		header, err := verifySourceDigest(objPath, f.Hash)
		if err != nil {
			return "", nil, nil, err
		}
		return objPath, header, func() {}, nil
	}

	tempLink := filepath.Join(s.root, "cache", "decode-"+model.ID()+".part")
	if err := stabilizeDraftSource(f.Path, tempLink); err != nil {
		if os.IsNotExist(err) {
			header, objErr := verifySourceDigest(objPath, f.Hash)
			if objErr != nil {
				return "", nil, nil, objErr
			}
			return objPath, header, func() {}, nil
		}
		if isLimitErr(err) {
			return "", nil, nil, err
		}
		return "", nil, nil, invalid()
	}
	header, err := verifySourceDigest(tempLink, f.Hash)
	if err != nil {
		s.retirePath(tempLink)
		return "", nil, nil, err
	}
	return tempLink, header, func() { s.retirePath(tempLink) }, nil
}
