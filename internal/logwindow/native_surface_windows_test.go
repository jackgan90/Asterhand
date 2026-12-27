//go:build windows

package logwindow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func testScriptGraph(script string) *localcommands.ScriptGraph {
	start, step, end := model.ID(), model.ID(), model.ID()
	return &localcommands.ScriptGraph{
		Parallelism: 1,
		Nodes: []localcommands.GraphNode{
			{ID: start, Kind: "start"},
			{ID: step, Kind: "script", Name: "step", Script: script, FailurePolicy: localcommands.AbortGraph},
			{ID: end, Kind: "end"},
		},
		Edges: []localcommands.GraphEdge{{From: start, To: step}, {From: step, To: end}},
	}
}

type nativeLogFixture struct {
	mu      sync.Mutex
	records []localcommands.RunRecord
	stopped chan string
}

func newNativeLogFixture(command string) *nativeLogFixture {
	f := &nativeLogFixture{stopped: make(chan string, 4)}
	node := model.ID()
	for i := 1; i <= 2; i++ {
		f.records = append(f.records, localcommands.RunRecord{
			Version: 1, ID: model.ID(), RoundID: "native-round", Sequence: uint64(i),
			Command: localcommands.Command{ID: command, Name: "parallel_demo"}, Phase: "running", Started: time.Now(), LogComplete: true,
			Nodes: []localcommands.NodeRecord{{NodeID: node, Kind: "script", Name: "build", Phase: "running", LogComplete: true}},
		})
	}
	return f
}

func (f *nativeLogFixture) reply(request commandswire.Request) commandswire.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.Action == "runs" {
		data, _ := json.Marshal(localcommands.RunList{RoundID: "native-round", LatestID: f.records[len(f.records)-1].ID, Runs: f.records})
		return commandswire.Response{Runs: data}
	}
	for i := range f.records {
		record := &f.records[i]
		if record.ID != request.RunID {
			continue
		}
		if request.Action == "stop" {
			record.Phase, record.Result, record.Reason = "finished", "interrupted", "user_stop"
			record.Nodes[0].Phase, record.Nodes[0].Result = "finished", "interrupted"
			f.stopped <- record.ID
		}
		if request.Action == "status" || request.Action == "stop" {
			data, _ := json.Marshal(record)
			return commandswire.Response{Run: data}
		}
		chunks := []localcommands.LogChunk{}
		if request.Action == "tail_log" || request.Cursor == 0 {
			chunks = append(chunks, localcommands.LogChunk{NodeID: record.Nodes[0].NodeID, Stream: "stdout", Data: []byte(fmt.Sprintf("native-log %d\n", record.Sequence))})
		}
		data, _ := json.Marshal(localcommands.LogPage{Run: record, Start: 0, Next: 100, End: true, Chunks: chunks})
		return commandswire.Response{Log: data}
	}
	return commandswire.Response{Error: commandswire.FailKey("conflict", "err.localcmd.run_changed")}
}

func TestManagedLogNativeSurfaceThemesAndText(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires desktop validation")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		webviewtest.RunAtMedium(t)
		return
	}
	requests := make(chan hostipc.Message, 8)
	role := &logSurface{id: model.ID(), send: func(m hostipc.Message) error { requests <- m; return nil }, routes: &sync.Map{}}
	fixture := newNativeLogFixture(role.id)
	s, err := webviewhost.StartSurface(webviewhost.Options{Home: t.TempDir(), Role: role, OnFailure: func(err error) { t.Errorf("surface: %v", err) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	webviewtest.Sync(t, s, func() {
		if err := role.showLogWindow(s, nil); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-requests:
				if m.Kind != hostipc.CommandCall {
					continue
				}
				role.routes.Delete(m.CommandID)
				role.inFlight.Add(-1)
				reply := fixture.reply(*m.Command)
				_ = s.Dispatch(ctx, func() { _ = s.PostJSON(map[string]any{"kind": "command_result", "id": m.CommandID, "response": reply}) })
			}
		}
	}()
	for _, theme := range []string{"star", "frost"} {
		for _, locale := range []string{"zh-CN", "en-US"} {
			if err = s.Update(theme); err != nil {
				t.Fatal(err)
			}
			if err = s.UpdateLocale(locale); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				got := webviewtest.Evaluate(t, s, "[document.documentElement.lang,document.documentElement.dataset.theme]")
				expected, _ := json.Marshal([]string{locale, theme})
				if got == string(expected) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("preference update did not arrive: %s", got)
				}
				time.Sleep(10 * time.Millisecond)
			}
			webviewtest.WaitScript(t, s, `document.querySelectorAll('.log-pane').length===1 && document.querySelector('.log-pane-output').textContent.includes('native-log')`)
			result := webviewtest.Evaluate(t, s, `(()=>{
				const el=document.querySelector('.log-pane-output'), span=document.createElement('span');
				span.textContent='<script>window.pwned=1</script> 中文';
				el.append(span);
				const toolbar=['earlier','later','latest','stop'].filter(id=>document.querySelector('.log-pane button.log-pane-'+id)).length;
				return {lang:document.documentElement.lang,theme:document.documentElement.dataset.theme,text:el.textContent,safe:!window.pwned,toolbar};
			})()`)
			if !strings.Contains(result, `"safe":true`) || !strings.Contains(result, `"toolbar":4`) {
				t.Fatal(result)
			}
			t.Log(result)
		}
	}
	checkNativeMultiRunPanes(t, s, fixture)
	checkNativeLogReopen(t, s, role)
	checkNativeLogCodecs(t, s)
}

func checkNativeLogReopen(t *testing.T, s *webviewhost.Surface, role *logSurface) {
	t.Helper()
	webviewtest.Sync(t, s, func() {
		role.OnClose(s)
		visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND())
		if visible != 0 || s.ContentVisible() {
			t.Error("closing log did not hide the window and its WebView")
		}
		if err := role.showLogWindow(s, nil); err != nil {
			t.Error(err)
		}
		if !s.ContentVisible() {
			t.Error("reopening log did not restore its WebView")
		}
	})
	webviewtest.WaitScript(t, s, `window.keptPane===document.querySelector('.log-pane') &&
		document.querySelectorAll('.log-pane').length===3 && document.querySelector('.log-pane-output').textContent.includes('native-log 2')`)
}

func checkNativeMultiRunPanes(t *testing.T, s *webviewhost.Surface, f *nativeLogFixture) {
	t.Helper()
	// Pin the current merged log before inspecting another instance.
	webviewtest.Evaluate(t, s, `window.keptPane=document.querySelector('.log-pane');document.querySelector('#log-view-custom').click();true`)
	webviewtest.Evaluate(t, s, `(()=>{const p=document.querySelector('#log-run-picker');p.value=p.options[0].value;p.dispatchEvent(new Event('change'));return true})()`)
	webviewtest.WaitScript(t, s, `document.querySelector('#log-view-custom').getAttribute('aria-pressed')==='true' &&
		document.querySelectorAll('#log-nodes .log-chip').length===2 && document.querySelector('#log-nodes .log-chip').getAttribute('aria-pressed')==='false'`)
	webviewtest.Evaluate(t, s, `document.querySelector('#log-nodes .log-chip').click();true`)
	webviewtest.WaitScript(t, s, `document.querySelectorAll('.log-pane').length===2 && [...document.querySelectorAll('.log-pane-output')].every(e=>e.textContent.includes('native-log'))`)
	if got := webviewtest.Evaluate(t, s, `window.keptPane===document.querySelectorAll('.log-pane')[0]`); got != "true" {
		t.Fatal("existing pane replaced", got)
	}
	webviewtest.Evaluate(t, s, `document.querySelectorAll('#log-nodes .log-chip')[1].click();true`)
	webviewtest.WaitScript(t, s, `document.querySelectorAll('.log-pane').length===3`)
	webviewtest.Evaluate(t, s, `document.querySelectorAll('.log-pane-stop')[2].click();true`)
	select {
	case id := <-f.stopped:
		if id != f.records[0].ID {
			t.Fatal("node pane stopped wrong instance", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("node pane did not request stop")
	}
	// Both panes for the stopped instance lose their stop action. The other run stays stoppable.
	webviewtest.WaitScript(t, s, `(()=>{
		const buttons=document.querySelectorAll('.log-pane-stop');
		return buttons.length===3 && !buttons[0].hidden && !buttons[0].disabled && buttons[1].hidden && buttons[2].hidden;
	})()`)
	for _, locale := range []string{"zh-CN", "en-US"} {
		if err := s.UpdateLocale(locale); err != nil {
			t.Fatal(err)
		}
		webviewtest.WaitScript(t, s, fmt.Sprintf(`document.documentElement.lang===%q`, locale))
		if got := webviewtest.Evaluate(t, s, `document.querySelectorAll('.log-pane').length===3 && window.keptPane===document.querySelectorAll('.log-pane')[0]`); got != "true" {
			t.Fatal("locale reset selections", got)
		}
	}
	if dir := os.Getenv("ASTERHAND_SURFACE_CAPTURE"); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		webviewtest.CapturePreview(t, s, filepath.Join(dir, "multi-instance-logs.png"))
	}
}

type logCodecExecution struct{ out, err io.ReadCloser }

func (e *logCodecExecution) Stdout() io.ReadCloser { return e.out }
func (e *logCodecExecution) Stderr() io.ReadCloser { return e.err }
func (e *logCodecExecution) ForceStop() error      { return nil }
func (e *logCodecExecution) Close() error          { return nil }
func (e *logCodecExecution) Wait(context.Context) (localcommands.ExitEvidence, error) {
	code := uint32(0)
	return localcommands.ExitEvidence{Kind: "exited", Code: &code}, nil
}

type logCodecBackend struct{ data []byte }

func (b *logCodecBackend) Available() bool                { return true }
func (b *logCodecBackend) Reconcile(string) (bool, error) { return true, nil }
func (b *logCodecBackend) Start(localcommands.ScriptSpec, string) (localcommands.Execution, error) {
	return &logCodecExecution{io.NopCloser(bytes.NewReader(b.data)), io.NopCloser(bytes.NewReader(nil))}, nil
}

func checkNativeLogCodecs(t *testing.T, s *webviewhost.Surface) {
	t.Helper()
	type sample struct {
		Encoding       string
		Prefix, Suffix []byte
		Context        map[string][]localcommands.LogChunk
	}
	cases := []sample{
		{Encoding: "gbk", Prefix: []byte{0x81}, Suffix: []byte{0x30, 0x81, 0x30}},
		{Encoding: "gbk", Prefix: []byte{0x81, 0x30}, Suffix: []byte{0x81, 0x30}},
		{Encoding: "gbk", Prefix: []byte{0x81, 0x30, 0x81}, Suffix: []byte{0x30}},
		{Encoding: "gbk", Prefix: []byte{0xbf, 0x30}, Suffix: []byte{0x0f, 0xb5, 0xcd, 0xf1, 0x2b}},
		{Encoding: "gbk", Prefix: []byte{0x81, 0x30, 0x81}, Suffix: []byte{0x20}},
		{Encoding: "gbk", Prefix: []byte{0x81, 0x30, 0x81}, Suffix: []byte{0xfe, 0x81}},
		{Encoding: "big5", Prefix: []byte{0xa4}, Suffix: []byte{0xa4, 0xa4, 0xe5}},
		{Encoding: "utf-8", Prefix: []byte{0xe4, 0xb8}, Suffix: []byte{0xad, 0xe6, 0x96, 0x87}},
		{Encoding: "utf-16le", Prefix: []byte{0x3d, 0xd8, 0x00}, Suffix: []byte{0xde, 0x2d, 0x4e}},
	}
	backend := &logCodecBackend{}
	home := t.TempDir()
	scriptPath := filepath.Join(home, "codec.cmd")
	if err := os.WriteFile(scriptPath, []byte("@exit /b 0\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manager := localcommands.NewRunManager(home, backend, nil)
	defer manager.Close(context.Background())
	for i := range cases {
		sample := &cases[i]
		prefix := append(bytes.Repeat([]byte{'A'}, 32*1024-len(sample.Prefix)), sample.Prefix...)
		backend.data = append(prefix, sample.Suffix...)
		command := localcommands.Command{ID: model.ID(), Name: "codec", Graph: testScriptGraph(scriptPath)}
		run, err := manager.Start(command)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for manager.Busy(command.ID) {
			if time.Now().After(deadline) {
				t.Fatal("codec fixture did not finish")
			}
			time.Sleep(time.Millisecond)
		}
		first, err := manager.Read(command.ID, run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		page, err := manager.Read(command.ID, run.ID, first.Next)
		if err != nil {
			t.Fatal(err)
		}
		sample.Context = page.Context
		for _, chunks := range sample.Context {
			for i := range chunks {
				chunks[i].NodeID = ""
			}
		}
	}
	payload, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	script := `window.codecResult=null;import('./log-model.mjs').then(({logDecoder})=>{
        const rows=` + string(payload) + `;
        const bytes=value=>Uint8Array.from(atob(value),c=>c.charCodeAt(0));
        for(const row of rows){
            const prefix=bytes(row.Prefix),suffix=bytes(row.Suffix);
            const continuous=new TextDecoder(row.Encoding);
            continuous.decode(new Uint8Array(32768-prefix.length).fill(65),{stream:true});
            continuous.decode(prefix,{stream:true});
            const expected=continuous.decode(suffix);
            const decoder=logDecoder(row.Encoding);decoder.seed(row.Context?.[row.Encoding]??[]);
            const actual=decoder.decode({stream:'stdout',data:row.Suffix}).text+decoder.finish().find(chunk=>chunk.stream==='stdout').text;
            if(actual!==expected)throw new Error(JSON.stringify({row,actual,expected}));
        }
        window.codecResult={passed:rows.length};
    }).catch(error=>{window.codecResult={error:String(error)}})`
	webviewtest.Evaluate(t, s, script)
	deadline := time.Now().Add(5 * time.Second)
	for {
		result := webviewtest.Evaluate(t, s, "window.codecResult")
		if result != "null" {
			if result != `{"passed":9}` {
				t.Fatal(result)
			}
			t.Log("native stored-page codec cases", result)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("native decoder did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
