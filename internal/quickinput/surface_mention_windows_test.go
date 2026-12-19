//go:build windows

package quickinput

import (
	"os"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// Only the two chat endpoints are synthetic. The production editor, layout
// acknowledgements, window sizing and WebView2 compositor are all active.
func mentionSurface(t *testing.T) *nativeSurface {
	t.Helper()
	useChineseChatLocale(t)
	fail := func(err error) { t.Errorf("mention surface: %v", err) }
	var relay *editorRelay
	relay = newEditorRelay(1, 0, func(m hostipc.Message) error {
		m.Revision = m.Sequence
		return relay.accept(m)
	}, fail)
	s, err := startConfiguredSurface(t.TempDir(), nil, fail, relay)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	nodes := []wire.NodeChoice{{Node: model.ID(), Name: "Asterhand Dev A"}, {Node: model.ID(), Name: "Asterhand Dev B"}}
	surfaceSync(t, s, func() {
		s.chatSend = func(m hostipc.Message) error {
			res := wire.Response{Target: m.Chat.Target, CanSend: true}
			switch m.Chat.Action {
			case "hello":
				res.Target = wire.Target{Node: nodes[0].Node, Role: "default"}
				res.Nodes = nodes
			case "list":
				res.Conversations = []wire.Conversation{{ID: model.ID(), Title: "Recently discussed topic"}}
			case "prepare", "create", "submit", "enqueue":
				t.Errorf("choosing an assistant unexpectedly dispatched %s", m.Chat.Action)
			}
			return s.postJSON(map[string]any{"kind": "chat_result", "id": m.ChatID, "reply": hostipc.ChatReply{Response: res}})
		}
		s.positionForShow()
		s.showContent(true)
		uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 4)
	})
	waitChatScript(t, s, `!document.querySelector('#chat-send').disabled && innerHeight<240`)
	return s
}

func TestNativeCompactComposerMention(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit native composer gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := mentionSurface(t)
	for pass := 1; pass <= 2; pass++ {
		// The second opening must also work when growth moves the HWND up.
		if pass == 2 {
			surfaceSync(t, s, func() {
				id, _, _ := uiDLL.NewProc("MonitorFromWindow").Call(s.hwnd.Load(), 2)
				monitor, ok := monitorDetails(id)
				if !ok {
					t.Error("monitor unavailable")
					return
				}
				origin := windowPoint{monitor.work.Left + scaled(40, monitor.dpi), monitor.work.Bottom}
				s.applyBounds(fitWindow(monitor.work, monitor.dpi, s.height, &origin))
				s.windowEvent(s.hwnd.Load(), 0x0232, 0, 0)
			})
		}
		evaluate(t, s, `(()=>{
          const input=document.querySelector('#input'), start=innerHeight;
          const probe=window.__mention={start,frames:[],ready:0};
          input.focus();
          document.execCommand('insertText',false,'@');
          requestAnimationFrame(function sample(){
            const buttons=[...document.querySelectorAll('.chat-role-row > button:first-child')];
            const boxes=buttons.map(b=>{
              const r=b.getBoundingClientRect();
              if(!b.checkVisibility({visibilityProperty:true,opacityProperty:true}) || r.top>=innerHeight || r.bottom<=0) return null;
              return [r.left,r.top,screenX+r.left,screenY+r.top,r.width,r.height].map(x=>Math.round(x*100)/100);
            });
            probe.frames.push({viewport:innerHeight,scroll:document.querySelector('main').scrollTop,boxes});
            if(innerHeight>start && boxes.length===2 && boxes.every(Boolean) && buttons.every(b=>b.nextElementSibling)) probe.ready++;
            if(probe.ready<4) requestAnimationFrame(sample);
          });
          return true;
        })()`)
		waitChatScript(t, s, `window.__mention.ready===4`)
		if evaluate(t, s, `(()=>{
          const frames=window.__mention.frames, final=frames.at(-1);
          const first=frames.findIndex(({boxes})=>boxes.some(Boolean));
          return frames.slice(first).every(({boxes,viewport})=>viewport===final.viewport &&
            boxes.length===2 && boxes.every((box,i)=>box && box.every((x,j)=>Math.abs(x-final.boxes[i][j])<=1)));
        })()`) != "true" {
			t.Errorf("pass %d: visible role buttons moved: %s", pass, evaluate(t, s, `window.__mention.frames.slice(0,10)`))
		}
		if pass == 1 {
			evaluate(t, s, `document.querySelector('#chat-role-cancel').click();true`)
		} else {
			composerText(t, s, "")
		}
		waitChatScript(t, s, `document.querySelector('#chat-roles').hidden && !document.querySelector('#input').value && Math.abs(innerHeight-window.__mention.start)<=1`)
	}
}

func TestNativeChatComposerMention(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit native composer gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := mentionSurface(t)
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, `!document.querySelector('#chat-panel').hidden && innerHeight>400`)
	evaluate(t, s, `(()=>{
          const input=document.querySelector('#input'), menu=document.querySelector('#chat-roles');
          const send=document.querySelector('#chat-send'), height=innerHeight;
          const expanded=()=>!document.querySelector('#chat-panel').hidden && Math.abs(innerHeight-height)<=1;
          window.__mentionKey=key=>!input.dispatchEvent(new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true}));
          window.__mentionOpen=count=>{
            const buttons=[...menu.querySelectorAll('.chat-role-row > button:first-child')];
            const field=input.getBoundingClientRect(), picker=menu.getBoundingClientRect();
            return expanded() && send.disabled && buttons.length===count && picker.top>=0 &&
              picker.bottom<=field.top+1 && field.top-picker.bottom<=24 && field.bottom<=innerHeight+1 &&
              buttons.every(button=>{
                const r=button.getBoundingClientRect();
                return button.checkVisibility({visibilityProperty:true,opacityProperty:true}) &&
                  r.top>=picker.top-1 && r.bottom<=picker.bottom+1 &&
                  document.elementFromPoint(r.left+r.width/2,r.top+r.height/2)?.closest('button')===button;
              });
          };
          window.__mentionAt=node=>expanded() && menu.hidden && !input.value && !send.disabled &&
            document.querySelector('#chat-route').textContent.endsWith('助手(Asterhand '+node+')') &&
            document.querySelector('#chat-conversation-name').textContent==='新对话';
          return true;
        })()`)
	press := func(key string) {
		t.Helper()
		if evaluate(t, s, `window.__mentionKey('`+key+`')`) != "true" {
			t.Fatalf("mention picker did not handle %s", key)
		}
	}
	composerText(t, s, "@")
	waitChatScript(t, s, `window.__mentionOpen(2)`)
	evaluate(t, s, `document.querySelector('#chat-role-cancel').click();true`)
	waitChatScript(t, s, `window.__mentionAt('Dev A')`)

	composerText(t, s, "@")
	waitChatScript(t, s, `window.__mentionOpen(2)`)
	press("ArrowDown")
	waitChatScript(t, s, `document.getElementById(document.querySelector('#input').getAttribute('aria-activedescendant'))?.title.includes('Dev B')`)
	press("Enter")
	waitChatScript(t, s, `window.__mentionAt('Dev B')`)

	composerText(t, s, "@Dev A")
	waitChatScript(t, s, `window.__mentionOpen(1)`)
	press("Enter")
	waitChatScript(t, s, `window.__mentionAt('Dev A')`)
}
