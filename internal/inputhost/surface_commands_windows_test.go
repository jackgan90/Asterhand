//go:build windows

package inputhost

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func testCommandGraph(script string) *localcommands.ScriptGraph {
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

func commandSurface(t *testing.T, handler func(context.Context, commandswire.Request) commandswire.Response) *quickInputSurface {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	session := model.ID()
	out := make(chan hostipc.Message, 32)
	var rev uint64
	draft := &Draft{}
	send := func(m hostipc.Message) error {
		m.Version, m.Session = hostipc.Version, session
		var encoded bytes.Buffer
		if err := hostipc.Write(&encoded, m, true); err != nil {
			return err
		}
		decoded, err := hostipc.Read(&encoded, true)
		if err != nil {
			return err
		}
		switch decoded.Kind {
		case hostipc.Edit:
			if text, _ := draft.Read(); text != decoded.Text {
				rev++
				_ = draft.Update(decoded.Text, rev)
			}
			out <- hostipc.Message{Version: hostipc.Version, Session: session, Kind: hostipc.Accepted, Epoch: decoded.Epoch, Sequence: decoded.Sequence, Revision: rev}
		case hostipc.CommandCall:
			req := *decoded.Command
			id := decoded.CommandID
			go func() {
				reply := handler(ctx, req)
				out <- hostipc.Message{Version: hostipc.Version, Session: session, Kind: hostipc.CommandResult, CommandID: id, CommandReply: &reply}
			}()
		}
		return nil
	}
	relay := newEditorRelay(1, 0, send, func(err error) { t.Errorf("relay: %v", err) })
	s, err := startConfiguredSurface(t.TempDir(), nil, func(err error) { t.Errorf("surface: %v", err) }, relay, &Draft{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	surfaceSync(t, s, func() { s.role.commandSend = send })
	var busy atomic.Bool
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-out:
				var encoded bytes.Buffer
				if err := hostipc.Write(&encoded, m, false); err != nil {
					t.Error(err)
					return
				}
				decoded, err := hostipc.Read(&encoded, false)
				if err == nil {
					err = serveHostCommand(ctx, s, relay, &busy, decoded, send, func(err error) { t.Error(err) })
				}
				if err != nil && ctx.Err() == nil {
					t.Error(err)
					return
				}
			}
		}
	}()
	surfaceSync(t, s, func() {
		s.role.positionForShow(s.Surface)
		s.ShowContent(true)
		webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 4)
	})
	return s
}

func TestNativeLocalCommandsWorkflow(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit native command test required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	var starts atomic.Int32
	var launchFails atomic.Bool
	home := t.TempDir()
	r := localcommands.Open(home)
	manager := localcommands.NewRunManager(home, localcommands.NewPlatformBackend(), nil)
	if err := r.ConfigureRuns(manager); err != nil {
		t.Fatal(err)
	}
	defer manager.Close(context.Background())
	script := filepath.Join(t.TempDir(), "safe.ps1")
	if err := os.WriteFile(script, []byte("exit 0"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		catalog, _ := r.Snapshot()
		c := localcommands.Command{Name: fmt.Sprintf("command%02d", i), Graph: testCommandGraph(script), AllowConcurrent: true, Description: "测试脚本功能", Aliases: []string{fmt.Sprintf("别名%d", i)}}
		if i == 0 {
			c.Aliases = []string{"备份"}
		}
		if i == 11 {
			c.Name = "missing"
			c.Graph.Nodes[1].Script = filepath.Join(filepath.Dir(script), "missing.ps1")
		}
		if _, err := r.Save(localcommands.Mutation{Revision: catalog.Revision, Command: c}); err != nil {
			t.Fatal(err)
		}
	}
	opened := make(chan string, 2)
	s := commandSurface(t, func(ctx context.Context, request commandswire.Request) commandswire.Response {
		switch request.Action {
		case "list":
			return r.List(request)
		case "launch":
			if launchFails.Load() {
				return commandswire.Response{Error: &commandswire.Error{Code: "unavailable", Message: "测试启动失败：请检查脚本"}}
			}
			reply := r.Launch(ctx, request.ID, request.Revision)
			if reply.Started {
				starts.Add(1)
			}
			return reply
		case "settings":
			opened <- request.ID
		}
		return commandswire.Response{}
	})
	composerText(t, s, "/")
	waitChatScript(t, s, `document.querySelectorAll('.command-option').length===12 && document.querySelector('#command-list').scrollHeight>document.querySelector('#command-list').clientHeight`)
	waitChatScript(t, s, `document.querySelector('[data-state=missing]')!==null`)
	if got := evaluate(t, s, `document.querySelectorAll('.command-option[aria-selected=true]').length===1 && innerHeight<=800`); got != "true" {
		t.Fatal(got)
	}
	captureComposer(t, s, "commands-many-star")
	evaluate(t, s, `(()=>{const i=document.querySelector('#input');for(let n=0;n<9;n++)i.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown',bubbles:true,cancelable:true}));return true})()`)
	waitChatScript(t, s, `document.querySelector('#command-list').scrollTop>0`)
	composerText(t, s, "/备份")
	waitChatScript(t, s, `document.querySelectorAll('.command-option').length===1 && document.querySelector('.command-option').textContent.includes('备份') && document.querySelector('#command-list').scrollHeight<=document.querySelector('#command-list').clientHeight+1`)
	if err := s.Update("frost"); err != nil {
		t.Fatal(err)
	}
	captureComposer(t, s, "commands-filtered-frost")
	evaluate(t, s, `(()=>{const i=document.querySelector('#input');i.dispatchEvent(new CompositionEvent('compositionstart'));i.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',isComposing:true,bubbles:true,cancelable:true}));i.dispatchEvent(new CompositionEvent('compositionend'));i.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));return true})()`)
	if starts.Load() != 0 {
		t.Fatal("IME confirmation launched command")
	}
	time.Sleep(70 * time.Millisecond)
	evaluate(t, s, `document.querySelector('.command-option').click();true`)
	deadline := time.Now().Add(time.Second)
	for starts.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if starts.Load() != 1 {
		t.Fatal("first command did not launch")
	}
	if got := evaluate(t, s, `!document.querySelector('#command-panel').textContent.includes('已启动') && document.querySelector('.command-error').hidden`); got != "true" {
		t.Fatal("successful launch displayed feedback")
	}
	evaluate(t, s, `(()=>{const i=document.querySelector('#input');for(let n=0;n<2;n++)i.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));i.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',repeat:true,bubbles:true,cancelable:true}));return true})()`)
	deadline = time.Now().Add(time.Second)
	for starts.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if starts.Load() != 3 {
		t.Fatal("repeat launch count", starts.Load())
	}
	if got := evaluate(t, s, `document.querySelector('#input').value==='/备份' && document.querySelector('#chat-panel').hidden`); got != "true" {
		t.Fatal("command changed chat", got)
	}
	checkCommandErrorLifecycle(t, s, launchFails.Store)
	composerText(t, s, "/missing")
	waitChatScript(t, s, `document.querySelectorAll('.command-option').length===1 && document.querySelector('.command-option').dataset.state==='missing'`)
	evaluate(t, s, `document.querySelector('.command-option').click();true`)
	evaluate(t, s, `window.expectedMissing='';import('./i18n.mjs').then(({t})=>window.expectedMissing=t('quickinput.commands_missing_script'));true`)
	waitChatScript(t, s, `window.expectedMissing && document.querySelector('.command-error').textContent===window.expectedMissing && !document.querySelector('.command-error').hidden`)
	captureComposer(t, s, "commands-missing-frost")
	evaluate(t, s, `document.querySelector('.command-error').click();true`)
	select {
	case id := <-opened:
		if id == "" {
			t.Fatal("missing command target")
		}
	case <-time.After(time.Second):
		t.Fatal("settings not requested")
	}
	checkCommandEscapeAndExpanded(t, s)
}

func checkCommandEscapeAndExpanded(t *testing.T, s *quickInputSurface) {
	t.Helper()
	composerText(t, s, "/")
	waitChatScript(t, s, `document.querySelector('#command-message').textContent==='' && document.querySelector('.command-option[data-state=missing] .command-error').textContent===window.expectedMissing`)
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, `!document.querySelector('#chat-panel').hidden && document.querySelector('#command-panel').dataset.layoutSettled==='true' && document.querySelector('#command-list').clientHeight>=40`)
	if got := evaluate(t, s, `(() => {
      const bottom = document.querySelector('#command-panel').getBoundingClientRect().bottom;
      const rows = [...document.querySelectorAll('.chat-actions,footer')].filter(row => row.offsetHeight);
      return bottom <= Math.min(innerHeight,...rows.map(row => row.getBoundingClientRect().top)) + 1;
    })()`); got != "true" {
		t.Fatal("command list escaped viewport", evaluate(t, s, `[innerHeight,...[...document.querySelector('main').children].filter(row=>row.offsetHeight).map(row=>[row.id,row.getBoundingClientRect().bottom])]`))
	}
	captureComposer(t, s, "commands-expanded-frost")
	composerText(t, s, "/not-found")
	evaluate(t, s, `window.expectedNoMatch='';import('./i18n.mjs').then(({t})=>window.expectedNoMatch=t('quickinput.commands_no_match'));true`)
	waitChatScript(t, s, `window.expectedNoMatch && document.querySelectorAll('.command-option').length===0 && document.querySelector('#command-empty').textContent===window.expectedNoMatch`)
	pressCommandEscapeAndWaitHidden(t, s)
	if got := evaluate(t, s, `document.querySelector('#input').value==='/not-found'`); got != "true" {
		t.Fatal(got)
	}
	surfaceSync(t, s, func() { s.ShowContent(true); webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 4) })
	waitChatScript(t, s, `!document.querySelector('#command-panel').hidden`)
	composerText(t, s, "/plain")
	evaluate(t, s, `document.querySelector('#command-as-text').click();true`)
	waitChatScript(t, s, `document.querySelector('#command-panel').hidden`)
}

func TestNativeCommandEscapeHidesSurface(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit native command test required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	var launches atomic.Int32
	s := commandSurface(t, func(_ context.Context, request commandswire.Request) commandswire.Response {
		if request.Action == "launch" {
			launches.Add(1)
		}
		return commandswire.Response{ManagedAvailable: true, Entries: []commandswire.Entry{{ID: model.ID(), Name: "safe", State: "ready"}}}
	})
	for _, query := range []string{"/", "/safe", "/not-found"} {
		composerText(t, s, query)
		count := 1
		if query == "/not-found" {
			count = 0
		}
		waitChatScript(t, s, fmt.Sprintf(`!document.querySelector('#command-panel').hidden && document.querySelectorAll('.command-option').length===%d`, count))
		if query == "/" {
			evaluate(t, s, `(()=>{const input=document.querySelector('#input');for(const fields of [{isComposing:true},{keyCode:229}]) input.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true,...fields}));input.dispatchEvent(new CompositionEvent('compositionstart'));input.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));return true})()`)
			if !experienceState(t, s).visible {
				t.Fatal("IME Escape hid the command window")
			}
			evaluate(t, s, `document.querySelector('#input').dispatchEvent(new CompositionEvent('compositionend'));true`)
		}
		pressCommandEscapeAndWaitHidden(t, s)
		if got := evaluate(t, s, fmt.Sprintf(`document.querySelector('#input').value==='%s'`, query)); got != "true" {
			t.Fatal("Escape changed the command query", got)
		}
		surfaceSync(t, s, func() { s.ShowContent(true); webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 4) })
		waitChatScript(t, s, `!document.querySelector('#command-panel').hidden`)
	}
	if launches.Load() != 0 {
		t.Fatal("Escape launched a command")
	}
}

func pressCommandEscapeAndWaitHidden(t *testing.T, s *quickInputSurface) {
	t.Helper()
	evaluate(t, s, `document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));true`)
	for deadline := time.Now().Add(time.Second); experienceState(t, s).visible; {
		if time.Now().After(deadline) {
			t.Fatal("one Escape must hide the entire native window in command mode")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
