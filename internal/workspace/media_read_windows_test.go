//go:build windows

package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/media"
	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

var pngMagic = []byte{137, 'P', 'N', 'G', 13, 10, 26, 10}

func registerMediaFixture(t *testing.T, s *Service, scope Scope, id, tool string, paths ...string) bridgeRequest {
	t.Helper()
	req := bridgeRequest{ID: id, Run: scope.Turn, Conversation: scope.Conversation, Fingerprint: id, Path: paths[0]}
	if _, err := s.Register(Register{ID: id, Batch: id, Scope: scope, Tool: tool, InputFingerprint: id}); err != nil {
		t.Fatal(err)
	}
	item := SealItem{ID: id, Tool: tool, Fingerprint: id}
	if tool == readPDFTool {
		item.Path = req.Path
		req.Action = "media/read_pdf"
		req.PDFOptions = pdfOptions{MaxPages: 10, MaxChars: 24000, Mode: "auto"}
	} else {
		for _, path := range paths {
			item.Targets = append(item.Targets, Target{Path: path})
		}
		req.Action, req.Kind = "media/read", "image"
	}
	if err := s.SealBatch(SealBatch{Batch: id, Scope: scope, Items: []SealItem{item}}); err != nil {
		t.Fatal(err)
	}
	return req
}

func writeMediaFixture(t *testing.T, s *Service, name string, content []byte, size int64) {
	t.Helper()
	path := filepath.Join(s.root, name)
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	if size > int64(len(content)) {
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMediaReadAuthorizationAndMagic(t *testing.T) {
	s, scope := testTurnService(t)
	writeMediaFixture(t, s, "valid.png", pngMagic, 0)
	writeMediaFixture(t, s, "hidden.png", []byte("<svg></svg>"), 0)
	if err := os.Mkdir(filepath.Join(s.root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	req := registerMediaFixture(t, s, scope, "images", readImageTool, "valid.png", "hidden.png", "absent/a.png", "dir")
	tr := transport.NewDirectTransport(bridgeServiceAdapter{s: s})
	read := func(mut func(*bridgeRequest), want string) {
		t.Helper()
		copy := req
		mut(&copy)
		_, err := tr.Call(t.Context(), copy)
		if Code(err) != want {
			t.Fatalf("%s %s: got %v, want %s", copy.Action, copy.Path, err, want)
		}
	}
	read(func(*bridgeRequest) {}, "invalid_call")
	acquireWebFixture(t, s, req, req.Fingerprint)
	read(func(r *bridgeRequest) { r.Run = "different-turn" }, "invalid_turn")
	read(func(r *bridgeRequest) { r.Conversation = "different-conversation" }, "invalid_turn")
	read(func(r *bridgeRequest) { r.ID = "different-call" }, "invalid_call")
	read(func(r *bridgeRequest) { r.Kind = "pdf" }, "invalid_request")
	read(func(r *bridgeRequest) {
		r.Action, r.Kind, r.PDFOptions = "media/read_pdf", "pdf", pdfOptions{MaxPages: 10, MaxChars: 24000, Mode: "auto"}
	}, "invalid_call")
	read(func(r *bridgeRequest) { r.Action = "read" }, "invalid_call")
	read(func(r *bridgeRequest) { r.Path = "other.png" }, "undeclared_target")
	read(func(r *bridgeRequest) { r.Path = "../other.png" }, "undeclared_target")
	read(func(r *bridgeRequest) { r.Path = "valid.png:secret" }, "invalid_path")
	read(func(r *bridgeRequest) { r.Path = "dir" }, "not_file")
	read(func(r *bridgeRequest) { r.Path = "absent/a.png" }, "not_found")
	read(func(r *bridgeRequest) { r.Path = "hidden.png" }, "unsupported_media_type")
	read(func(r *bridgeRequest) { r.Path = "hidden.png" }, "unsupported_media_type")

	value, err := tr.Call(t.Context(), req)
	result, ok := value.(mediaReadResult)
	if !ok || err != nil || result.MIMEType != "image/png" || !bytes.Equal(result.Data, pngMagic) {
		t.Fatalf("read: %+v, %v", value, err)
	}
	read(func(r *bridgeRequest) { r.Path = "VALID.PNG" }, "duplicate_read")
	s.CloseTurnAdmission(scope.Turn)
	read(func(*bridgeRequest) {}, "cancelled")
	if err := s.ReleaseTurn(scope.Turn, true); err != nil || s.Status().Busy || !s.Status().Ready {
		t.Fatalf("release: %v, %+v", err, s.Status())
	}
}

func TestMediaReadBatchReservations(t *testing.T) {
	s, scope := testTurnService(t)
	writeMediaFixture(t, s, "bad.png", []byte("not an image"), MaxImageBytes)
	writeMediaFixture(t, s, "huge.png", pngMagic, MaxImageBytes+1)
	for _, name := range []string{"one.png", "two.png", "three.png"} {
		writeMediaFixture(t, s, name, pngMagic, MaxImageBytes)
	}
	rejected := registerMediaFixture(t, s, scope, "invalid-media", readImageTool, "bad.png", "huge.png")
	acquireWebFixture(t, s, rejected, rejected.Fingerprint)
	for _, test := range []struct{ path, code string }{{"huge.png", "file_too_large"}, {"bad.png", "unsupported_media_type"}, {"bad.png", "unsupported_media_type"}} {
		rejected.Path = test.path
		if _, err := s.NativeReadMedia(t.Context(), rejected); Code(err) != test.code {
			t.Fatalf("%s: %v", test.path, err)
		}
	}
	c := s.callsByID[rejected.ID]
	if c.mediaReadBytes != 0 || len(c.mediaReadSeen) != 0 {
		t.Fatal("failed reads retained the reservation")
	}
	if _, err := s.End(rejected.ID, "failed", "unsupported_media_type"); err != nil {
		t.Fatal(err)
	}
	req := registerMediaFixture(t, s, scope, "budget", readImageTool, "one.png", "two.png", "three.png")
	acquireWebFixture(t, s, req, req.Fingerprint)
	results := make(chan error, 3)
	var start sync.WaitGroup
	start.Add(1)
	for _, name := range []string{"one.png", "two.png", "three.png"} {
		go func() {
			start.Wait()
			copy := req
			copy.Path = name
			_, err := s.NativeReadMedia(t.Context(), copy)
			results <- err
		}()
	}
	start.Done()
	passed, limited := 0, 0
	for range 3 {
		err := <-results
		switch {
		case err == nil:
			passed++
		case Code(err) == "batch_limit":
			limited++
		default:
			t.Fatal(err)
		}
	}
	if passed != 2 || limited != 1 {
		t.Fatalf("passed=%d limited=%d", passed, limited)
	}
	if _, err := media.ReadReserved(bytes.NewReader(make([]byte, 17)), 16); Code(err) != "file_too_large" {
		t.Fatalf("growth over reservation: %v", err)
	}
}

func TestMediaReadSignaturesAndDescriptorLimits(t *testing.T) {
	for _, fixture := range []struct{ data, mime string }{
		{"\x89PNG\r\n\x1a\n", "image/png"}, {"\xff\xd8\xff", "image/jpeg"}, {"GIF89a", "image/gif"},
		{"RIFF1234WEBPVP8 ", "image/webp"}, {"BM", "image/bmp"},
		{"<svg></svg>", ""}, {"<html>", ""}, {"\x00\x00\x01\x00", ""}, {"II\x2a\x00", ""},
	} {
		if got := media.DetectMIME([]byte(fixture.data), false); got != fixture.mime {
			t.Fatalf("%q: %q != %q", fixture.data, got, fixture.mime)
		}
	}
	prefix := bytes.Repeat([]byte(" "), 1019)
	if media.DetectMIME(append(prefix, "%PDF-"...), true) != "application/pdf" ||
		media.DetectMIME(append(append(prefix, ' '), "%PDF-"...), true) != "" {
		t.Fatal("incorrect PDF signature boundary")
	}
	for _, targets := range [][]Target{
		nil, {{Path: "a"}, {Path: "A"}}, {{Path: "a", Remove: true}}, {{Path: ""}}, {{Path: "../outside"}},
		{{Path: "a"}, {Path: "b"}, {Path: "c"}, {Path: "d"}, {Path: "e"}},
	} {
		if _, err := PrepareTool(readImageTool, DescriptorInput{Targets: targets}); err == nil {
			t.Errorf("invalid targets accepted: %+v", targets)
		}
	}
	s, _ := testService(t)
	status := s.Status()
	for _, capability := range []string{SemanticPDFRead, SemanticImageRead} {
		if !slices.Contains(status.Capabilities, capability) {
			t.Errorf("missing %s", capability)
		}
	}
	for key, want := range map[string]int64{
		"pdf_bytes": 20 << 20, "image_bytes": 10 << 20, "images_per_call": 4,
		"media_batch_bytes": 20 << 20, "media_calls": 2, "pdf_calls": 1, "pdf_memory_bytes": 512 << 20,
	} {
		if status.Limits[key] != want {
			t.Errorf("limit %q = %d, want %d", key, status.Limits[key], want)
		}
	}
}

func TestMediaRuntimeScheduling(t *testing.T) {
	s, scope := testTurnService(t)
	s.runPDF = func(context.Context, pdfRuntime, pdfOptions, []byte) (json.RawMessage, error) {
		return json.RawMessage("{}"), nil
	}
	writeMediaFixture(t, s, "document.pdf", []byte("%PDF-fixture"), 0)
	writeMediaFixture(t, s, "one.png", pngMagic, 0)
	writeMediaFixture(t, s, "two.png", pngMagic, 0)
	pdf := registerMediaFixture(t, s, scope, "active-pdf", readPDFTool, "document.pdf")
	img := registerMediaFixture(t, s, scope, "active-image", readImageTool, "one.png", "two.png")
	queuedPDF := registerMediaFixture(t, s, scope, "queued-pdf", readPDFTool, "document.pdf")
	queuedImage := registerMediaFixture(t, s, scope, "queued-image", readImageTool, "one.png")
	for _, req := range []bridgeRequest{pdf, img} {
		acquireWebFixture(t, s, req, req.Fingerprint)
	}
	wantWaitReason(t, s, queuedPDF, "pdf_limit")
	wantWaitReason(t, s, queuedImage, "media_limit")
	webReq, digest := registerWebFixture(t, s, scope, "unrelated-web", webSearchTool, `{"query":"fixture"}`)
	acquireWebFixture(t, s, webReq, digest)
	if _, err := s.Begin(Begin{ID: "unrelated-read", Scope: scope, Path: "two.png", Tool: "read_file", Fingerprint: "r"}); err != nil {
		t.Fatal(err)
	}
	assertMediaRuntimeReads(t, s, img, pdf)
	if _, err := s.End(img.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	acquireWebFixture(t, s, queuedImage, queuedImage.Fingerprint)
	wantWaitReason(t, s, queuedPDF, "pdf_limit")
	if _, err := s.End("unrelated-read", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.RuntimeStopped(); err != nil || !s.Status().Ready || s.Status().Busy {
		t.Fatalf("runtime stop: %v, %+v", err, s.Status())
	}
}

func assertMediaRuntimeReads(t *testing.T, s *Service, img, pdf bridgeRequest) {
	t.Helper()
	tr := transport.NewDirectTransport(bridgeServiceAdapter{s: s})
	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(unblock)
	s.SetIOHook(func(id, tool string, effect Effect, path string) {
		if id == img.ID {
			close(entered)
			<-resume
		}
	})
	defer s.SetIOHook(nil)
	defer unblock()
	imageDone := make(chan error, 1)
	go func() {
		_, err := tr.Call(t.Context(), img)
		imageDone <- err
	}()
	waitWebSignal(t, entered)
	if _, err := tr.Call(t.Context(), pdf); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case err := <-imageDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("image read did not drain")
	}
	if _, err := tr.Call(t.Context(), pdf); Code(err) != "duplicate_execution" {
		t.Fatalf("duplicate PDF execution: %v", err)
	}
}

func wantWaitReason(t *testing.T, s *Service, req bridgeRequest, reason string) {
	t.Helper()
	result, err := s.acquireBoundedPoll(t.Context(), req.ID, req.Fingerprint, 1)
	if err != nil || result["granted"] != false || result["operation"].(Operation).WaitReason != reason {
		t.Fatalf("wait for %s: %+v, %v", req.ID, result, err)
	}
}

func TestMediaRuntimeSecondPathAndExecConflict(t *testing.T) {
	s, scope := testTurnService(t)
	writeMediaFixture(t, s, "first.png", pngMagic, 0)
	img := registerMediaFixture(t, s, scope, "image", readImageTool, "first.png", "second.png")
	acquireWebFixture(t, s, img, img.Fingerprint)
	writer := SealItem{ID: "writer", Tool: "write_file", NewBytes: 1, Fingerprint: "write", Targets: []Target{{Path: "second.png"}}}
	if _, err := s.Register(Register{ID: writer.ID, Batch: writer.ID, Scope: scope, Tool: writer.Tool, InputFingerprint: writer.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{Batch: writer.ID, Scope: scope, Items: []SealItem{writer}}); err != nil {
		t.Fatal(err)
	}
	writeReq := bridgeRequest{ID: writer.ID, Fingerprint: writer.Fingerprint}
	wantWaitReason(t, s, writeReq, "resource_conflict")
	if _, err := s.NativeReadMedia(t.Context(), img); err != nil {
		t.Fatal(err)
	}
	if _, err := s.End(img.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	acquireWebFixture(t, s, writeReq, writer.Fingerprint)
	if _, err := s.End(writer.ID, "cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}

	execOp := testBeginTurnCall(t, s, scope, "exec", "batch-exec", 0, "exec_command", nil, "script", 0)
	read := registerMediaFixture(t, s, scope, "image-after-exec", readImageTool, "first.png")
	wantWaitReason(t, s, read, "resource_conflict")
	yield := 0
	res, err := s.StartExec(t.Context(), ExecStartRequest{CallID: execOp.ID, Command: "Start-Sleep -Seconds 10", YieldMs: &yield})
	if err != nil || res.Status != "running" {
		t.Fatalf("detach script: %+v %v", res, err)
	}
	if _, err := s.End(execOp.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	acquireWebFixture(t, s, read, read.Fingerprint)
	if _, err := s.NativeReadMedia(t.Context(), read); err != nil {
		t.Fatal(err)
	}
	if _, err := s.End(read.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	waitForReleaseTurnTrue(t, s, scope.Turn)
}

func TestMediaReadRejectsJunctionAndInvalidPDF(t *testing.T) {
	s, scope := testTurnService(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.png"), pngMagic, 0600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(s.root, "outside")
	if err := os.Mkdir(junction, 0700); err != nil {
		t.Fatal(err)
	}
	img := registerMediaFixture(t, s, scope, "junction-image", readImageTool, "outside/secret.png")
	acquireWebFixture(t, s, img, img.Fingerprint)
	if err := makeJunctionInPlace(junction, outside); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(junction)
	if _, err := s.NativeReadMedia(t.Context(), img); err == nil {
		t.Fatal("media read followed an out-of-workspace junction")
	}
	writeMediaFixture(t, s, "invalid.pdf", pngMagic, 0)
	writeMediaFixture(t, s, "oversized.pdf", []byte("%PDF-fixture"), MaxPDFBytes+1)
	s.runPDF = func(context.Context, pdfRuntime, pdfOptions, []byte) (json.RawMessage, error) {
		t.Error("rejected PDF reached the worker")
		return nil, fail("pdf_parse_failed")
	}
	for name, code := range map[string]string{"invalid.pdf": "unsupported_media_type", "oversized.pdf": "file_too_large"} {
		req := registerMediaFixture(t, s, scope, strings.TrimSuffix(name, ".pdf"), readPDFTool, name)
		acquireWebFixture(t, s, req, req.Fingerprint)
		if _, err := s.NativeReadPDF(t.Context(), req); Code(err) != code {
			t.Fatalf("%s read: %v", name, err)
		}
		if _, err := s.End(req.ID, "failed", code); err != nil {
			t.Fatal(err)
		}
	}
}
