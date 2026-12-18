package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

const mediaFixturePolicy = "fixture-policy"

type mediaModelRequest struct {
	Tools    []struct{ Function struct{ Name string } } `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

type mediaModelFixture struct {
	mu      sync.Mutex
	steps   []nativeToolStep
	results []struct {
		toolText string
		images   int
	}
	requests int
	tools    []string
}

func (f *mediaModelFixture) setSteps(steps []nativeToolStep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps, f.results = steps, nil
}

func (f *mediaModelFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request mediaModelRequest
	if json.NewDecoder(r.Body).Decode(&request) != nil {
		http.Error(w, "invalid model fixture request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.tools = f.tools[:0]
	for _, tool := range request.Tools {
		f.tools = append(f.tools, tool.Function.Name)
	}
	index := len(f.results)
	if index > 0 && index <= len(f.steps) {
		for _, msg := range request.Messages {
			if msg.Role == "tool" {
				var text string
				if json.Unmarshal(msg.Content, &text) != nil {
					text = string(msg.Content)
				}
				f.results[index-1].toolText = text
			}
			f.results[index-1].images += bytes.Count(msg.Content, []byte(`"image_url"`)) / 2
		}
	}
	delta := map[string]any{"role": "assistant", "content": "Media fixture completed"}
	finish := "stop"
	if index < len(f.steps) {
		step := f.steps[index]
		args, _ := json.Marshal(step.Params)
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("media-fixture-%d", index), "type": "function",
			"function": map[string]any{"name": step.Name, "arguments": string(args)},
		}}}
		finish = "tool_calls"
		f.results = append(f.results, struct {
			toolText string
			images   int
		}{})
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []map[string]any{
		{"index": 0, "delta": delta, "finish_reason": nil},
		{"index": 0, "delta": map[string]any{}, "finish_reason": finish},
	} {
		data, _ := json.Marshal(map[string]any{"id": "media-fixture", "object": "chat.completion.chunk", "model": "chat", "choices": []any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestNativeWorkspaceMediaTools(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_RUNTIME") != "1" {
		t.Skip("requires explicit pinned Windows runtime and a local model fixture")
	}
	node, entry := resolvePinnedRuntimeForPreflight(t)
	for _, vision := range []bool{true, false} {
		modelID := "deepseek/deepseek-v4-pro"
		if vision {
			modelID = "deepseek/deepseek-flash"
		}
		t.Run(modelID, func(t *testing.T) {
			testNativeMediaModel(t, node, entry, modelID, vision)
		})
	}
}

func testNativeMediaModel(t *testing.T, node, entry, modelID string, vision bool) {
	t.Helper()
	root := t.TempDir()
	if evidence := os.Getenv("ASTERHAND_CHAT_EVIDENCE"); evidence != "" {
		var err error
		root, err = os.MkdirTemp(evidence, "native-media-")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("isolated media fixture: %s", root)
	}
	fixture := &mediaModelFixture{}
	userHome := filepath.Join(root, "host-user")
	t.Setenv("USERPROFILE", userHome)
	server := httptest.NewServer(fixture)
	defer server.Close()
	process, files := startNativeWorkspaceModelFixture(t, root, node, entry, server.URL, modelID, vision)
	defer process.close()
	writeNativeMediaFixtures(t, files.Root())
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	binding := conversation.Binding{Runtime: "openclaw", Generation: chatBindingID(), Key: model.ID()}
	if err := process.call(ctx, chatCommand{Action: "create", Binding: binding}, &binding); err != nil {
		t.Fatal(err)
	}
	sendTimelineTurn(t, ctx, process, files, binding, "Opening media greeting")
	steps := nativeMediaSteps(vision)
	fixture.setSteps(steps)
	run, started := submitMediaTurn(t, ctx, process, files, binding, "Read fixture files")
	observation := waitNativeTurn(t, ctx, process, binding, run, started)
	if observation.Run != "completed" {
		t.Fatalf("media turn did not complete: %+v", observation)
	}
	assertNativeMediaResults(t, fixture, vision)
	assertNativeMediaOperations(t, files, run, steps)
	if err := files.ReleaseTurn(run, true); err != nil {
		t.Fatal(err)
	}
	if !vision {
		testNativeHostReads(t, ctx, process, files, fixture, binding, root, userHome, vision)
		return
	}
	assertNativeMediaTranscript(t, ctx, node, root, binding.Session)
	messages := readTimelinePages(t, ctx, process, files, binding)
	assertNativeMediaHistory(t, messages, steps)
	if err := process.close(); err != nil {
		t.Fatal(err)
	}
	restarted, reopened := startNativeWorkspaceModelFixture(t, root, node, entry, server.URL, modelID, vision)
	defer restarted.close()
	before := fixture.requests
	if after := readTimelinePages(t, ctx, restarted, reopened, binding); !reflect.DeepEqual(messages, after) || fixture.requests != before {
		t.Fatal("Gateway restart changed media history or called the model")
	}
	testNativeHostReads(t, ctx, restarted, reopened, fixture, binding, root, userHome, vision)
	testNativeMediaCancellation(t, ctx, restarted, reopened, fixture, binding, node, entry)
}

func testNativeHostReads(t *testing.T, ctx context.Context, process *chatProcess, files *workspace.Service, fixture *mediaModelFixture, binding conversation.Binding, root, userHome string, vision bool) {
	t.Helper()
	outside := filepath.Join(userHome, "Downloads")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(outside, "report.doccodex")
	protected := filepath.Join(root, "state", "private-fixture.txt")
	const visible = "host read fixture quartz"
	const secret = "protected content must stay local"
	for name, data := range map[string]string{note: visible, protected: secret} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"report.pdf", "screenshot.png"} {
		data, err := os.ReadFile(filepath.Join(files.Root(), name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	steps := []nativeToolStep{
		{"read_file", map[string]any{"file_path": "~/Downloads/report.doccodex"}},
		{"list_dir", map[string]any{"file_path": outside}},
		{"search_files", map[string]any{"path": "../host-user/Downloads", "query": visible, "content": true}},
		{"read_pdf", map[string]any{"path": filepath.Join(outside, "report.pdf"), "pages": "1", "mode": "text"}},
		{"read_image", map[string]any{"paths": []string{"screenshot.png", "~/Downloads/screenshot.png"}}},
		{"read_file", map[string]any{"path": protected}},
		{"write_file", map[string]any{"path": note, "content": "overwrite"}},
	}
	fixture.setSteps(steps)
	run, started := submitMediaTurn(t, ctx, process, files, binding, "Read non-sensitive files outside the workspace")
	if observation := waitNativeTurn(t, ctx, process, binding, run, started); observation.Run != "completed" {
		t.Fatalf("host-read turn: %+v", observation)
	}
	assertNativeHostResults(t, fixture, vision)
	ops, _ := files.Operations(run, 0)
	if len(ops) != len(steps) || ops[5].State != "failed" || ops[5].Detail != "sensitive_path_denied" || ops[6].State != "failed" {
		t.Fatalf("incorrect protection results: %+v", ops)
	}
	if data, err := os.ReadFile(note); err != nil || string(data) != visible {
		t.Fatalf("external text was modified: %q %v", data, err)
	}
	if err := files.ReleaseTurn(run, true); err != nil {
		t.Fatal(err)
	}
}

func assertNativeHostResults(t *testing.T, fixture *mediaModelFixture, vision bool) {
	t.Helper()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.results) != len(fixture.steps) {
		t.Fatalf("host-read results: %+v", fixture.results)
	}
	for i, want := range []string{"host read fixture quartz", "report.doccodex", "report.doccodex", "Quartz document text"} {
		if !strings.Contains(fixture.results[i].toolText, want) {
			t.Errorf("host-read result %d missing %q: %.800s", i, want, fixture.results[i].toolText)
		}
	}
	image := fixture.results[4]
	wantImages := 0
	if vision {
		wantImages = 2
	}
	if added := image.images - fixture.results[3].images; added != wantImages || !vision && !strings.Contains(image.toolText, "model_no_vision") {
		t.Errorf("host-read image: %.400s (added %d images, want %d)", image.toolText, added, wantImages)
	}
	if strings.Contains(fixture.results[5].toolText, "protected content must stay local") {
		t.Fatal("protected content reached model fixture")
	}
}

func nativeMediaSteps(vision bool) []nativeToolStep {
	steps := []nativeToolStep{
		{"read_file", map[string]any{"path": "note.txt"}},
		{"read_file", map[string]any{"path": "screenshot.png"}},
		{"read_pdf", map[string]any{"file_path": "report.pdf", "pages": "1", "mode": "text"}},
		{"read_pdf", map[string]any{"path": "report.pdf", "pages": "2", "mode": "auto"}},
		{"read_pdf", map[string]any{"path": "report.pdf", "pages": "2", "mode": "images"}},
		{"read_pdf", map[string]any{"path": "encrypted.pdf"}},
		{"read_image", map[string]any{"path": "screenshot.png", "paths": []string{"screenshot.png", "photo.jpg", "file.bmp", "file.webp"}, "maxSide": 256}},
		{"read_image", map[string]any{"path": "file.gif", "max_side": 256}},
		{"read_image", map[string]any{"path": "oversized.png"}},
	}
	if vision {
		for range 23 {
			steps = append(steps, nativeToolStep{"list_dir", map[string]any{"path": "."}})
		}
		steps = append(steps, nativeToolStep{"read_image", map[string]any{"path": "large.png", "detail": "high"}})
	}
	return steps
}

func submitMediaTurn(t *testing.T, ctx context.Context, process *chatProcess, files *workspace.Service, binding conversation.Binding, text string) (string, int64) {
	t.Helper()
	run := model.ID()
	if err := files.AcquireTurnScope(workspace.Scope{Conversation: binding.Key, Turn: run, Policy: mediaFixturePolicy}); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UnixMilli()
	if err := process.call(ctx, chatCommand{Action: "submit", Binding: binding, Run: run, Text: text}, nil); err != nil {
		t.Fatal(err)
	}
	return run, started
}

func assertNativeMediaResults(t *testing.T, fixture *mediaModelFixture, vision bool) {
	t.Helper()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	names := slices.Clone(fixture.tools)
	slices.Sort(names)
	want := nativeWorkspaceTools()
	slices.Sort(want)
	if !slices.Equal(names, want) || len(fixture.steps) != len(fixture.results) {
		t.Fatalf("Gateway tool surface %v, model results %d of %d", names, len(fixture.results), len(fixture.steps))
	}
	results := fixture.results
	for index, text := range map[int]string{0: "existing text reader fixture", 2: "--- Page 1 ---", 5: "pdf_password_required"} {
		if !strings.Contains(results[index].toolText, text) {
			t.Errorf("tool %d did not return %q: %.400s", index, text, results[index].toolText)
		}
	}
	if !strings.Contains(results[2].toolText, "Quartz document text") {
		t.Errorf("incorrect real PDF text: %.400s", results[2].toolText)
	}
	for _, index := range []int{3, 4, 6, 7} {
		if strings.Contains(results[index].toolText, "model_no_vision") == vision {
			t.Errorf("unexpected vision state at tool %d: %.400s", index, results[index].toolText)
		}
	}
	if vision && (results[1].images == 0 || results[3].images <= results[2].images || results[6].images <= results[5].images) {
		t.Errorf("vision model did not receive legacy image, rendered PDF and image tool blocks: %v", mediaImageCounts(fixture))
	}
	if !vision && slices.ContainsFunc(results, func(result struct {
		toolText string
		images   int
	}) bool {
		return result.images != 0
	}) {
		t.Errorf("text model received image blocks: %v", mediaImageCounts(fixture))
	}
	for _, index := range []int{6, 7} {
		assertNativeImageOutput(t, results[index].toolText, vision, index)
	}
	if text := results[8].toolText; !strings.Contains(text, "image_too_large") && !strings.Contains(text, "invalid_image") {
		t.Errorf("25M pixel guard failed: %.400s", text)
	}
}

func mediaImageCounts(f *mediaModelFixture) []int {
	var counts []int
	for _, result := range f.results {
		counts = append(counts, result.images)
	}
	return counts
}

func assertNativeImageOutput(t *testing.T, text string, vision bool, index int) {
	t.Helper()
	var summary struct {
		Images []struct {
			MIME   string `json:"mime_type"`
			Output *struct{ Width, Height, Bytes int }
		}
	}
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end <= start || json.Unmarshal([]byte(text[start:end+1]), &summary) != nil {
		t.Fatalf("tool %d lacks structured image metadata: %.500s", index, text)
	}
	mimes := []string{"image/png", "image/jpeg", "image/bmp", "image/webp"}
	if index == 7 {
		mimes = []string{"image/gif"}
	}
	if len(summary.Images) != len(mimes) {
		t.Fatalf("tool %d reported %d images, want %d: %.500s", index, len(summary.Images), len(mimes), text)
	}
	for i, item := range summary.Images {
		if item.MIME != mimes[i] || vision != (item.Output != nil) {
			t.Fatalf("incorrect image metadata for %s: %+v", mimes[i], item)
		}
		if item.Output != nil && (item.Output.Width != 256 || item.Output.Height != 192 || item.Output.Bytes <= 0) {
			t.Fatalf("image %s has wrong output dimensions or size: %+v", item.MIME, item.Output)
		}
	}
}

func assertNativeMediaOperations(t *testing.T, files *workspace.Service, run string, steps []nativeToolStep) {
	t.Helper()
	var ops []workspace.Operation
	for cursor := int64(0); ; {
		batch, next := files.Operations(run, cursor)
		ops = append(ops, batch...)
		if next == cursor {
			break
		}
		cursor = next
	}
	if len(ops) != len(steps) {
		t.Fatalf("completed operations %d, want %d: %+v", len(ops), len(steps), ops)
	}
	for i, op := range ops {
		want := "completed"
		if i == 5 || i == 8 {
			want = "failed"
		}
		if op.Tool != steps[i].Name || op.State != want || i == 5 && op.Detail != "pdf_password_required" {
			t.Errorf("operation %d: %+v", i, op)
		}
	}
}

func assertNativeMediaHistory(t *testing.T, messages []conversation.Message, steps []nativeToolStep) {
	t.Helper()
	var order []string
	seen := map[string]bool{}
	for _, message := range messages {
		if seen[message.ID] {
			t.Fatalf("duplicate message %s", message.ID)
		}
		seen[message.ID] = true
		for _, block := range message.Blocks {
			if block.Tool == nil {
				if block.Type == "text" {
					order = append(order, block.Text)
				}
				continue
			}
			state := "completed"
			if len(order) == 8 || len(order) == 11 {
				state = "failed"
			}
			if block.Tool.State != state {
				t.Fatalf("history tool at %d: %+v", len(order), block.Tool)
			}
			order = append(order, block.Tool.Tool)
		}
	}
	want := []string{"Opening media greeting", "Media fixture completed", "Read fixture files"}
	for _, step := range steps {
		want = append(want, step.Name)
	}
	want = append(want, "Media fixture completed")
	if !slices.Equal(order, want) {
		t.Fatalf("history order %q, want %q", order, want)
	}
}

// Read the locked runtime's SQLite fixture because chat.history strips tool image bytes.
const nativeMediaTranscriptProbe = `
import {DatabaseSync} from 'node:sqlite';
import {zstdDecompressSync} from 'node:zlib';

const [dbFile, session] = process.argv.slice(1);
const db = new DatabaseSync(dbFile, {readOnly: true});
try {
  let largest = 0;
  const rows = db.prepare(
    'SELECT event_json, event_zstd FROM transcript_events WHERE session_id = ? AND coalesce(event_utf8_bytes, length(event_json)) > 1048576',
  );
  for (const row of rows.iterate(session)) {
    const {message} = JSON.parse(row.event_json ?? zstdDecompressSync(row.event_zstd).toString('utf8'));
    if (message?.role !== 'toolResult' || message.toolName !== 'read_image') continue;
    for (const block of message.content) {
      if (block.type === 'image') largest = Math.max(largest, Buffer.from(block.data, 'base64').length);
    }
  }
  console.log(largest);
} finally {
  db.close();
}
`

func assertNativeMediaTranscript(t *testing.T, ctx context.Context, node, root, session string) {
	t.Helper()
	dbPath := filepath.Join(root, "state", "agents", "main", "agent", "openclaw-agent.sqlite")
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", nativeMediaTranscriptProbe, dbPath, session)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("read synthetic tool transcript: %v", err)
	}
	largest, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || largest <= 1<<20 {
		t.Fatalf("largest persisted real toolResult image = %d bytes, err %v", largest, err)
	}
	t.Logf("largest persisted toolResult image = %d bytes", largest)
}

func testNativeMediaCancellation(t *testing.T, ctx context.Context, process *chatProcess, files *workspace.Service,
	fixture *mediaModelFixture, binding conversation.Binding, node, entry string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "running")
	worker := filepath.Join(filepath.Dir(marker), "stall.mjs")
	name, _ := json.Marshal(marker)
	src := "import {writeFileSync} from 'node:fs';\nfor await (const chunk of process.stdin) {}\nwriteFileSync(" + string(name) + ", 'ready');\nsetInterval(() => {}, 1000);"
	if err := os.WriteFile(worker, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	files.ConfigurePDFRuntime(node, worker, filepath.Join(filepath.Dir(filepath.Dir(entry)), "clawpdf", "dist", "index.js"))
	fixture.setSteps([]nativeToolStep{{"read_pdf", map[string]any{"path": "report.pdf"}}})
	run, started := submitMediaTurn(t, ctx, process, files, binding, "Cancel a live PDF worker")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native Gateway never started the isolated PDF worker")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The Gateway has no record of this queued call. The production Cancel
	// must finish it via the deferred Go turn cancellation before returning.
	queued := workspace.Register{ID: "cancel-queued-pdf", Batch: "cancel-queued-pdf", Tool: "read_pdf", InputFingerprint: "fixture",
		Scope: workspace.Scope{Conversation: binding.Key, Turn: run, Policy: mediaFixturePolicy}}
	if op, err := files.Register(queued); err != nil || op.Phase != workspace.PhaseRegistered {
		t.Fatalf("queue PDF behind the active worker: %+v %v", op, err)
	}
	runtime := mediaCancelRuntime(t, process, files)
	if err := runtime.Cancel(ctx, binding, run); err != nil {
		t.Fatal(err)
	}
	if op, err := files.Operation(queued.ID); err != nil || op.State != "cancelled" {
		t.Fatalf("Cancel returned before deferred Go cleanup: %+v %v", op, err)
	}
	if _, err := files.Register(queued); workspace.Code(err) != "cancelled" {
		t.Fatalf("Cancel left turn admission open: %v", err)
	}
	waitNativeTurn(t, ctx, process, binding, run, started)
	if err := files.ReleaseTurn(run, true); err != nil || !files.Status().Ready || files.Status().Busy {
		t.Fatalf("native cancellation failed to drain: %v, %+v", err, files.Status())
	}
	ops, _ := files.Operations(run, 0)
	if len(ops) != 2 || slices.ContainsFunc(ops, func(op workspace.Operation) bool { return op.State != "cancelled" }) {
		t.Fatalf("cancelled PDF receipt: %+v", ops)
	}
	fixture.setSteps(nil)
	sendTimelineTurn(t, ctx, process, files, binding, "Continue after media cancellation")
}

func mediaCancelRuntime(t *testing.T, process *chatProcess, files *workspace.Service) *ConversationRuntime {
	t.Helper()
	runtime, _ := startupFixture(t)
	cfg, err := runtime.config.Update(func(cfg config.Config) (config.Config, error) {
		cfg.LLM.Model = "deepseek/deepseek-flash"
		cfg.LocalTools.Enabled = true
		cfg.LocalTools.Revision = mediaFixturePolicy
		return cfg, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	options, err := clawOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := runtime.config.Credential(cfg.LLM.CredentialRef)
	runtime.process = process
	runtime.fingerprint = chatFingerprint(cfg, options, key)
	runtime.workspaces[config.DefaultRoleID] = files
	runtime.start = func(context.Context, config.Config, openClawOptions, providerBridge, string, string) (*chatProcess, error) {
		return nil, fmt.Errorf("media cancellation did not reuse the already-running Gateway")
	}
	return runtime
}

func writeNativeMediaFixtures(t *testing.T, root string) {
	t.Helper()
	solid := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			solid.SetRGBA(x, y, color.RGBA{75, 140, 181, 255})
		}
	}
	noise := image.NewRGBA(image.Rect(0, 0, 700, 500))
	rng := rand.New(rand.NewPCG(42, 200))
	for i := 0; i < len(noise.Pix); i += 4 {
		value := rng.Uint32()
		noise.Pix[i], noise.Pix[i+1], noise.Pix[i+2], noise.Pix[i+3] = byte(value), byte(value>>8), byte(value>>16), 255
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, encode := range map[string]func(*bytes.Buffer) error{
		"screenshot.png": func(buf *bytes.Buffer) error { return png.Encode(buf, solid) },
		"photo.jpg":      func(buf *bytes.Buffer) error { return jpeg.Encode(buf, solid, nil) },
		"file.gif":       func(buf *bytes.Buffer) error { return gif.Encode(buf, solid, nil) },
		"large.png":      func(buf *bytes.Buffer) error { return png.Encode(buf, noise) },
		"oversized.png":  func(buf *bytes.Buffer) error { return png.Encode(buf, image.NewGray(image.Rect(0, 0, 5001, 5000))) },
	} {
		var buf bytes.Buffer
		if err := encode(&buf); err != nil {
			t.Fatal(err)
		}
		write(name, buf.Bytes())
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRjgAAABXRUJQVlA4TCsAAAAvH8OVAAdQxi61tv8BAUnS//9kRP8z/vOf//znP//5z3/+85///Oc//2cTAA==")
	if err != nil {
		t.Fatal(err)
	}
	write("file.webp", webp)
	write("file.bmp", mediaBitmapFixture())
	write("note.txt", []byte("existing text reader fixture"))
	write("report.pdf", mediaPDFFixture(false))
	write("encrypted.pdf", mediaPDFFixture(true))
}

func mediaBitmapFixture() []byte {
	const width, height, header = 800, 600, 54
	data := make([]byte, header+width*height*3)
	copy(data, "BM")
	for offset, value := range map[int]uint32{2: uint32(len(data)), 10: header, 14: 40, 18: width, 22: height, 34: width * height * 3} {
		binary.LittleEndian.PutUint32(data[offset:], value)
	}
	binary.LittleEndian.PutUint16(data[26:], 1)
	binary.LittleEndian.PutUint16(data[28:], 24)
	for i := header; i < len(data); i += 3 {
		data[i], data[i+1], data[i+2] = 181, 140, 75
	}
	return data
}

func mediaPDFFixture(encrypted bool) []byte {
	stream := func(text string) string {
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 500 300] /Resources << /Font << /F1 7 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 500 300] /Resources << /XObject << /Scan 8 0 R >> >> /Contents 6 0 R >>",
		stream("BT /F1 18 Tf 20 70 Td (Quartz document text provides a known sample for PDFium to extract.) Tj ET"),
		stream("q 240 0 0 160 30 40 cm /Scan Do Q"),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /XObject /Subtype /Image /Width 4 /Height 3 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /ASCIIHexDecode /Length 25 >>\nstream\n2020f0f0f02020f0f0f02020>\nendstream",
	}
	trailer := ""
	if encrypted {
		// Standard PDF revision 2 encryption dictionary for a synthetic nonempty password.
		objects[1] = "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"
		objects[2] = "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 500 300] >>"
		objects = append(objects[:3], "<< /Filter /Standard /V 1 /R 2 /P -4 /O <2f5d227c3d0b9eec0b7f2ee46172202a38d781b1793917d9acb36d6b0b7c6bfd> /U <8d9f44bbdde78739fbae397317b803683eb3982ed2cd7ec1006fb56cf4405dbb> >>")
		trailer = " /Encrypt 4 0 R /ID [<617374657268616e642d66697874757265><617374657268616e642d66697874757265>]"
	}
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, object := range objects {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, trailer, xref)
	return pdf.Bytes()
}
