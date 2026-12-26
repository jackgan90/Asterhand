package chatmedia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
)

func buildStubDecoder(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(srcPath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	name := "stub-decoder"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	outPath := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", outPath, srcPath)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stub decoder: %v\n%s", err, out)
	}
	return outPath
}

func TestMediaDecoderBundleVerification(t *testing.T) {
	realBin := os.Getenv(decoderBinaryEnv)
	if realBin == "" {
		t.Fatal("ASTERHAND_MEDIA_DECODER_BINARY not configured by TestMain")
	}
	rawBin, err := os.ReadFile(realBin)
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	exePath := filepath.Join(bundleDir, bundleverify.MediaDecoderExecutable)
	manifestPath := filepath.Join(bundleDir, bundleverify.MediaDecoderManifest)
	if err := os.WriteFile(exePath, rawBin, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawBin)
	manifestBytes, err := json.Marshal(bundleverify.Identity{
		Schema:  1,
		Version: buildinfo.Version,
		Source:  buildinfo.SourceDigest,
		SHA256:  hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0600); err != nil {
		t.Fatal(err)
	}

	st := Open(t.TempDir())
	st.SetDecoderDirectory(bundleDir)
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	res := uploadFixture(t, st, "verified.hdr", rgbe)
	if !res.Image.HDR || res.Image.Width != 1 {
		t.Fatalf("verified bundle upload failed: %+v", res)
	}

	// Tampering with the sibling executable must be rejected with decoder_bundle_invalid.
	if err := os.WriteFile(exePath, append(rawBin, 0), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = st.Upload(t.Context(), "", wire.ImageTransfer{
		Name: "tampered.hdr", Final: true, Data: base64.StdEncoding.EncodeToString(rgbe),
	})
	if key, _, _ := i18n.ErrorDetails(err); key != "err.chatimage.decoder_bundle_invalid" {
		t.Fatalf("tampered decoder error = %v (key=%q), want err.chatimage.decoder_bundle_invalid", err, key)
	}

	// Missing manifest must also fail with decoder_bundle_invalid.
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	_, err = st.Read(t.Context(), "", "", wire.ImageTransfer{ID: res.ID, Variant: "preview"}, nil)
	if key, _, _ := i18n.ErrorDetails(err); key != "err.chatimage.decoder_bundle_invalid" {
		t.Fatalf("missing manifest preview error = %v (key=%q), want err.chatimage.decoder_bundle_invalid", err, key)
	}
}

func TestMediaDecoderCrashAndCancellationIsolation(t *testing.T) {
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)

	// 1. Crashing helper returns invalid_image cleanly without disturbing parent.
	crashBin := buildStubDecoder(t, `package main
import "os"
func main() { os.Exit(42) }
`)
	st := Open(t.TempDir())
	st.SetDecoderBinary(crashBin)
	_, err := st.Upload(t.Context(), "", wire.ImageTransfer{
		Name: "crash.hdr", Final: true, Data: base64.StdEncoding.EncodeToString(rgbe),
	})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != "invalid_image" {
		t.Fatalf("crashing decoder error = %v, want invalid_image", err)
	}

	// 2. Hanging helper is terminated cleanly when context is canceled.
	hangBin := buildStubDecoder(t, `package main
import "time"
func main() { time.Sleep(30 * time.Second) }
`)
	st.SetDecoderBinary(hangBin)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = st.Upload(ctx, "", wire.ImageTransfer{
		Name: "hang.hdr", Final: true, Data: base64.StdEncoding.EncodeToString(rgbe),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hanging decoder error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("hanging decoder was not terminated promptly: %v", elapsed)
	}
}

func writeVerifiedDecoderBundle(t *testing.T, sourceDigest string) (string, string) {
	t.Helper()
	realBin := os.Getenv(decoderBinaryEnv)
	if realBin == "" {
		t.Fatal("ASTERHAND_MEDIA_DECODER_BINARY not configured by TestMain")
	}
	rawBin, err := os.ReadFile(realBin)
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	exePath := filepath.Join(bundleDir, bundleverify.MediaDecoderExecutable)
	manifestPath := filepath.Join(bundleDir, bundleverify.MediaDecoderManifest)
	if err := os.WriteFile(exePath, rawBin, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawBin)
	manifestBytes, err := json.Marshal(bundleverify.Identity{
		Schema:  1,
		Version: buildinfo.Version,
		Source:  sourceDigest,
		SHA256:  hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0600); err != nil {
		t.Fatal(err)
	}
	return bundleDir, exePath
}

func TestMediaDecoderEnvOverrideBlockedInReleaseBuild(t *testing.T) {
	releaseDigest := strings.Repeat("a", 64)
	if !allowEnvDecoderOverride("development", false) {
		t.Fatal("development build outside go test should allow env override")
	}
	if allowEnvDecoderOverride(releaseDigest, false) {
		t.Fatal("release build outside go test must NOT allow env override")
	}
	if !allowEnvDecoderOverride(releaseDigest, true) {
		t.Fatal("go test execution should allow env override")
	}

	bundleDir, expectedExe := writeVerifiedDecoderBundle(t, releaseDigest)
	t.Setenv(decoderBinaryEnv, filepath.Join(t.TempDir(), "unverified-bogus-decoder.exe"))

	st := Open(t.TempDir())
	gotPath, guard, err := st.resolveDecoderBinaryWith(releaseDigest, false, bundleDir)
	if err != nil {
		t.Fatalf("release resolveDecoderBinaryWith failed: %v", err)
	}
	defer func() {
		if guard != nil {
			_ = guard.Close()
		}
	}()
	if guard == nil {
		t.Fatal("release build must return bundleverify read-guard handle")
	}
	expectedReal, err := filepath.EvalSymlinks(expectedExe)
	if err != nil {
		t.Fatal(err)
	}
	gotReal, err := filepath.EvalSymlinks(gotPath)
	if err != nil {
		t.Fatal(err)
	}
	if gotReal != expectedReal {
		t.Fatalf("resolved path = %q, want verified sibling %q", gotReal, expectedReal)
	}
}

func TestMediaDecoderPendingDraftPinnedWhileWaitingLargeFloat(t *testing.T) {
	st := Open(t.TempDir())
	// Build a valid 1x1 RGBE whose header comments exceed 64 KiB so it triggers
	// largeFloat reservation while remaining fast to decode.
	longRGBE := makeLongHeaderRGBE()
	id := uploadBenchChunks(t, st, "long.hdr", longRGBE)

	st.mu.Lock()
	tempPath := st.drafts[id].tempPath
	st.mu.Unlock()
	if tempPath == "" {
		t.Fatal("expected pending tempPath for unpinned draft")
	}
	if _, err := os.Stat(tempPath); err != nil {
		t.Fatalf("pending draft missing before pin: %v", err)
	}

	files, err := st.Resolve("", []string{id})
	if err != nil {
		t.Fatal(err)
	}

	// Pre-occupy largeFloat so preview and pixel both stabilize the pending draft
	// in resolveVerifiedSource and then block waiting for largeFloat.
	st.largeFloat <- struct{}{}
	waiting := make(chan struct{}, 2)
	st.onBeforeLargeFloatWait = func() { waiting <- struct{}{} }

	type readResult struct {
		res wire.ImageResult
		err error
	}
	previewCh := make(chan readResult, 1)
	pixelCh := make(chan readResult, 1)

	go func() {
		r, rErr := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: id, Variant: "preview"}, nil)
		previewCh <- readResult{r, rErr}
	}()
	go func() {
		r, rErr := st.Read(t.Context(), "", "", wire.ImageTransfer{ID: id, Variant: "pixel", X: 0, Y: 0}, nil)
		pixelCh <- readResult{r, rErr}
	}()

	for range 2 {
		select {
		case <-waiting:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for preview and pixel to block on largeFloat")
		}
	}

	// Pin archives the object and retires the pending tempPath while both readers are queued.
	if err := st.Pin("conv_pin_race", "turn_1", files); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if _, err := os.Stat(tempPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending tempPath %q still exists after Pin: err=%v", tempPath, err)
	}

	// Release largeFloat and verify both queued operations complete cleanly.
	<-st.largeFloat
	pr := <-previewCh
	if pr.err != nil {
		t.Fatalf("preview failed after pending draft retired: %v", pr.err)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(pr.res.Data)
	if err != nil || !bytes.HasPrefix(pngBytes, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("preview did not return valid PNG after Pin race: err=%v len=%d", err, len(pngBytes))
	}

	px := <-pixelCh
	if px.err != nil {
		t.Fatalf("pixel failed after pending draft retired: %v", px.err)
	}
	if px.res.SampleFormat != "float" || len(px.res.RGBA) != 4 ||
		math.Abs(px.res.RGBA[0]-2.0) > 1e-3 || math.Abs(px.res.RGBA[1]-1.0) > 1e-3 ||
		math.Abs(px.res.RGBA[2]-0.5) > 1e-3 || math.Abs(px.res.RGBA[3]-1.0) > 1e-3 {
		t.Fatalf("unexpected pixel result after Pin race: %+v", px.res)
	}

	// Verify temporary decode hardlinks were cleaned up.
	entries, err := os.ReadDir(filepath.Join(st.root, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "decode-") && strings.HasSuffix(entry.Name(), ".part") {
			t.Fatalf("leaked temporary decode link: %s", entry.Name())
		}
	}
}

func TestMediaDecoderDeferredRetireTempLinkOnSharingViolation(t *testing.T) {
	st := Open(t.TempDir())
	rgbe := append([]byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 1 +X 1\n"), 128, 64, 32, 130)
	res := uploadFixture(t, st, "held.hdr", rgbe)
	files, err := st.Resolve("", []string{res.ID})
	if err != nil {
		t.Fatal(err)
	}
	f := files[0]

	tempLink, _, cleanup, err := st.resolveVerifiedSource(f)
	if err != nil {
		t.Fatalf("resolveVerifiedSource: %v", err)
	}
	if tempLink == f.Path {
		t.Fatalf("expected stabilized temp link distinct from pending draft %q", f.Path)
	}

	if draftInfo, err := os.Stat(f.Path); err == nil {
		if linkInfo, err := os.Stat(tempLink); err == nil && !os.SameFile(draftInfo, linkInfo) {
			cleanup()
			t.Fatalf("expected %q to be a hard link to pending draft %q", tempLink, f.Path)
		}
	}

	// Hold tempLink open with os.Open (Windows FILE_SHARE_READ|WRITE, no
	// FILE_SHARE_DELETE) so unlinking tempLink fails with a sharing violation
	// and must be tracked in st.removed for deferred sweep via Store.clean.
	held, err := os.Open(tempLink)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	cleanup()

	if runtime.GOOS == "windows" {
		st.mu.Lock()
		_, tracked := st.removed[tempLink]
		st.mu.Unlock()
		if !tracked {
			_ = held.Close()
			t.Fatalf("expected %q to be registered in st.removed while handle is open", tempLink)
		}
	}

	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.clean()
	_, stillTracked := st.removed[tempLink]
	st.mu.Unlock()
	if stillTracked {
		t.Fatalf("expected %q to be cleared from st.removed after clean()", tempLink)
	}
	if _, err := os.Stat(tempLink); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %q to be removed from disk after clean(), stat err=%v", tempLink, err)
	}
}
