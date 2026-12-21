//go:build windows

package quickinput

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

type surfaceChatFixture struct {
	media         *chatmedia.Store
	thumbnailGate chan struct{}
	discarded     chan []string
	mu            sync.Mutex
	conversation  string
	turn          *wire.Turn
	submitted     chan wire.Request
	release       chan struct{}
	historyCalls  int
	createCalls   int
	text          string
	reject        bool
}

func (f *surfaceChatFixture) Call(ctx context.Context, request wire.Request) (wire.Response, error) {
	response := wire.Response{Target: wire.Target{Node: strings.Repeat("a", 32), Role: "default"}, CanSend: true}
	if f.media != nil {
		response.Capabilities.ImageInput = true
		switch request.Action {
		case "image_upload":
			v, e := f.media.Upload(ctx, "", *request.Transfer)
			response.Media = &v
			return response, e
		case "image_draft":
			// Adding the preview to the draft waits for the complete attachment list.
			if a := request.ImageAppend; a != nil {
				files, err := f.media.Resolve("", slices.Concat(a.Previous, request.ImageIDs))
				if err != nil {
					return response, err
				}
				for _, file := range files {
					response.DraftImages = append(response.DraftImages, file.Image)
				}
				response.DraftQuality = a.Quality
			}
			return response, nil
		case "image_discard":
			f.media.UpdateReferences(nil, request.ImageIDs)
			f.discarded <- request.ImageIDs
			return response, nil
		case "image_read":
			if f.thumbnailGate != nil && request.Transfer.Variant == "thumbnail" && request.Transfer.Offset == 0 {
				select {
				case <-f.thumbnailGate:
				case <-ctx.Done():
					return response, ctx.Err()
				}
			}
			v, e := f.media.Read(ctx, "", request.Conversation, *request.Transfer, nil)
			response.Media = &v
			return response, e
		}
	}
	if request.Action == "submit" {
		f.submitted <- request
		if len(request.ImageIDs) > 0 {
			return response, wire.FailKey("model_no_vision", "err.chatimage.vision")
		}
		select {
		case <-f.release:
		case <-ctx.Done():
			return response, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	conversation := wire.Conversation{ID: f.conversation, State: "ready", UpdatedAt: time.Now()}
	switch request.Action {
	case "list":
		response.Conversations = []wire.Conversation{conversation}
	case "create":
		f.createCalls++
		response.Conversation = &conversation
	case "submit":
		if f.reject {
			return response, wire.Fail("rejected", "fixture rejected input")
		}
		f.text = request.Text
		f.turn = &wire.Turn{ID: model.ID(), UserMessage: model.ID(), Operation: request.Operation, Conversation: request.Conversation, Delivery: "accepted", Run: "completed", Persistence: "saved", AssistantMessage: model.ID()}
		response.Turn = f.turn
	case "history", "reconcile":
		if request.Action == "history" {
			f.historyCalls++
		}
		response.Conversation, response.Turn = &conversation, f.turn
		response.Page = &wire.Page{Messages: []wire.Message{{ID: "safe-message", Role: "assistant", Blocks: []wire.Block{{Type: "text", Text: "# 标题\n**安全文字**\n<script>window.__unsafe=1</script>\n[外链](https://example.invalid)\n```js\nconst a = '<img src=x onerror=alert(1)>';\n```"}}}}}
	}
	if response.Page != nil && f.turn != nil {
		response.Page.Messages = append(response.Page.Messages, wire.Message{ID: f.turn.UserMessage, Role: "user", Turn: f.turn.ID, Blocks: []wire.Block{{Type: "text", Text: f.text}}})
	}
	return response, nil
}

// These fixtures assert Chinese labels. The host supplies its locale at startup.
func useChineseChatLocale(t *testing.T) {
	t.Helper()
	prevPref := i18n.DefaultPreference()
	i18n.SetDefaultPreference("zh-CN")
	t.Cleanup(func() { i18n.SetDefaultPreference(prevPref) })
}

func TestNativeChatPanelWorkflow(t *testing.T) { runNativeChatPanel(t, false) }
func TestNativeChatImageWorkflow(t *testing.T) { runNativeChatPanel(t, true) }

func runNativeChatPanel(t *testing.T, images bool) {
	t.Helper()
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit native chat test required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	if err := checkInteractiveDesktop(); err != nil {
		t.Fatal(err)
	}
	useChineseChatLocale(t)
	fixture := &surfaceChatFixture{conversation: model.ID(), submitted: make(chan wire.Request, 2), release: make(chan struct{})}
	if images {
		fixture.media = chatmedia.Open(t.TempDir())
		fixture.thumbnailGate = make(chan struct{})
		fixture.discarded = make(chan []string, 1)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	chat := &chatController{client: fixture, ctx: ctx, cancel: cancel, pending: map[string]*chatSubmission{}}
	defer chat.close()
	parent := &remoteSurface{session: model.ID(), epoch: 1, initialized: true, draft: &Draft{}, out: make(chan hostipc.Message, 32), done: make(chan struct{}), chat: chat}
	send := func(m hostipc.Message) error {
		m.Version, m.Session = hostipc.Version, parent.session
		var encoded bytes.Buffer
		if err := hostipc.Write(&encoded, m, true); err != nil {
			return err
		}
		decoded, err := hostipc.Read(&encoded, true)
		if err != nil {
			return err
		}
		return parent.receive(decoded)
	}
	relay := newEditorRelay(1, 0, send, func(err error) { t.Errorf("relay: %v", err) })
	surface, err := startConfiguredSurface(t.TempDir(), nil, func(err error) { t.Errorf("surface: %v", err) }, relay, &Draft{})
	if err != nil {
		t.Fatal(err)
	}
	defer surface.Close()
	if err = surface.dispatch(ctx, func() { surface.chatSend = send }); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-parent.out:
				var encoded bytes.Buffer
				if err := hostipc.Write(&encoded, m, false); err != nil {
					t.Errorf("parent frame: %v", err)
					return
				}
				decoded, err := hostipc.Read(&encoded, false)
				if err != nil {
					t.Errorf("host frame: %v", err)
					return
				}
				if decoded.Kind == hostipc.Accepted {
					err = relay.accept(decoded)
				} else {
					err = surface.dispatch(ctx, func() {
						_ = surface.postJSON(map[string]any{"kind": "chat_result", "id": decoded.ChatID, "reply": decoded.ChatReply})
					})
				}
				if err != nil && ctx.Err() == nil {
					t.Errorf("host delivery: %v", err)
					return
				}
			}
		}
	}()
	defer cancel()
	if images {
		// This test dispatches DOM events and needs no system foreground focus.
		// The original interactive workflow separately exercises activation.
		if err := surface.dispatch(ctx, func() { surface.positionForShow(); surface.showContent(true) }); err != nil {
			t.Fatal(err)
		}
		waitChatScript(t, surface, `!document.querySelector('#chat-send').disabled`)
		checkImageViewer(t, surface, fixture)
		return
	}
	surface.Toggle()
	waitChatScript(t, surface, `!document.querySelector('#chat-send').disabled`)
	waitChatScript(t, surface, `document.querySelector('#chat-conversation-name').textContent==='新对话'`)
	fixture.mu.Lock()
	historyCalls := fixture.historyCalls
	fixture.mu.Unlock()
	if historyCalls != 0 {
		t.Fatal("collapsed input loaded native history", historyCalls)
	}
	evaluate(t, surface, `document.querySelector('#chat-history').click();true`)
	waitChatScript(t, surface, `!!document.querySelector('.chat-conv-item')`)
	evaluate(t, surface, `document.querySelector('.chat-conv-item').click();true`)
	waitChatScript(t, surface, `document.querySelector('#chat-messages').children.length===1`)
	if result := evaluate(t, surface, `!window.__unsafe && document.querySelectorAll('#chat-messages script,#chat-messages a,#chat-messages img').length===0 && document.querySelector('#chat-messages code').textContent.includes('<img')`); result != "true" {
		t.Fatal("unsafe rendering", result)
	}
	// Keep replying to the explicitly selected conversation.
	evaluate(t, surface, `document.querySelector('#input').value='first 中文';document.querySelector('#input').dispatchEvent(new Event('input'));document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));true`)
	select {
	case request := <-fixture.submitted:
		if request.Text != "first 中文" {
			t.Fatal(request.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Enter did not submit")
	}
	waitChatScript(t, surface, `[...document.querySelectorAll('.chat-user')].some(node=>node.textContent.includes('first 中文'))`)
	waitChatScript(t, surface, `document.querySelector('#input').value==='' && !document.querySelector('#chat-panel').hidden`)
	if text, _ := parent.draft.Read(); text != "first 中文" {
		t.Fatal("pending submission lost parent recovery snapshot", text)
	}
	evaluate(t, surface, `window.__pendingBubble=[...document.querySelectorAll('.chat-user')].find(node=>node.textContent.includes('first 中文'));true`)
	evaluate(t, surface, `document.querySelector('#input').value='newer draft';document.querySelector('#input').dispatchEvent(new Event('input'));true`)
	close(fixture.release)
	waitChatScript(t, surface, `document.querySelector('#chat-status').textContent==='' && document.querySelector('#chat-stop').hidden`)
	waitChatScript(t, surface, `document.querySelectorAll('.chat-user').length===1 && document.querySelector('.chat-user')===window.__pendingBubble`)
	if result := evaluate(t, surface, `document.querySelectorAll('.chat-delivery-status').length===0`); result != "true" {
		t.Fatal("successful receipt added an error label", result)
	}
	if result := evaluate(t, surface, `document.querySelector('#input').value`); result != `"newer draft"` {
		t.Fatal("receipt lost newer draft", result)
	}
	if result := evaluate(t, surface, `document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',shiftKey:true,cancelable:true,bubbles:true}))`); result != "true" {
		t.Fatal("Shift+Enter default newline was prevented", result)
	}
	select {
	case <-fixture.submitted:
		t.Fatal("Shift+Enter submitted")
	case <-time.After(100 * time.Millisecond):
	}
	evaluate(t, surface, `document.querySelector('#input').dispatchEvent(new CompositionEvent('compositionstart'));document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true}));true`)
	select {
	case <-fixture.submitted:
		t.Fatal("IME composition submitted")
	case <-time.After(150 * time.Millisecond):
	}
	evaluate(t, surface, `document.querySelector('#input').dispatchEvent(new CompositionEvent('compositionend'));document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',cancelable:true,bubbles:true}));true`)
	select {
	case <-fixture.submitted:
		t.Fatal("composition-ending Enter submitted")
	case <-time.After(100 * time.Millisecond):
	}
	if result := evaluate(t, surface, `document.querySelector('#chat-pin')===null`); result != "true" {
		t.Fatal("obsolete pin control remains")
	}
	fixture.mu.Lock()
	fixture.reject = true
	fixture.mu.Unlock()
	evaluate(t, surface, `document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,cancelable:true,bubbles:true}));true`)
	select {
	case <-fixture.submitted:
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl+Enter compatibility failed")
	}
	waitChatScript(t, surface, `[...document.querySelectorAll('.chat-delivery-status')].some(node=>node.textContent.includes('消息未送达'))`)
	evaluate(t, surface, `document.querySelector('#chat-new').click();true`)
	waitChatScript(t, surface, `document.querySelector('#input').value===''`)
	evaluate(t, surface, `document.querySelector('#input').value='later revision';document.querySelector('#input').dispatchEvent(new Event('input'));true`)
	if evaluate(t, surface, `matchMedia('(min-width: 620px)').matches`) == "true" {
		evaluate(t, surface, `document.querySelector('#chat-history').click();true`)
		waitChatScript(t, surface, `document.querySelector('#chat-sidebar').hidden &&
          document.querySelector('#chat-thread').clientWidth===document.querySelector('#chat-panel').clientWidth &&
          document.querySelector('#input').value==='later revision'`)
	}
	evaluate(t, surface, `document.querySelector('#chat-history').click();true`)
	waitChatScript(t, surface, `document.querySelector('.chat-conv-item')?.offsetWidth>0`)
	evaluate(t, surface, `document.querySelector('.chat-conv-item').click();true`)
	waitChatScript(t, surface, `document.querySelector('#input').value==='newer draft'`)
	if result := evaluate(t, surface, `document.querySelector('#input').value`); result != `"newer draft"` {
		t.Fatal("switching back changed draft", result)
	}
	evaluate(t, surface, `document.querySelector('#chat-new').click();true`)
	waitChatScript(t, surface, `document.querySelector('#input').value==='later revision'`)
	if result := evaluate(t, surface, `document.querySelector('#input').value`); result != `"later revision"` {
		t.Fatal("new conversation lost its own draft", result)
	}
	fixture.mu.Lock()
	createCalls := fixture.createCalls
	fixture.mu.Unlock()
	if createCalls != 0 {
		t.Fatal("switching drafts created a conversation", createCalls)
	}
	if result := evaluate(t, surface, `[localStorage.length,sessionStorage.length]`); result != "[0,0]" {
		t.Fatal("chat persisted browser state", result)
	}
	evaluate(t, surface, `window.__chatRender=null;import('./chat-renderer.mjs').then(({messageRenderer})=>{
      const container=document.querySelector('#chat-messages');container.replaceChildren();
      const text='## 长消息\n正文🙂'.repeat(400);
      const messages=Array.from({length:200},(_,index)=>({id:'render-'+index,role:'assistant',blocks:[{type:'text',text}]}));
      const start=performance.now();messageRenderer(container,{copy(){},expand(){}})(messages);
      window.__chatRender={count:container.children.length,bytes:new TextEncoder().encode(text).length*200,ms:performance.now()-start};
    });true`)
	waitChatScript(t, surface, `window.__chatRender?.count===200`)
	t.Log("production renderer:", evaluate(t, surface, `window.__chatRender`))
	if result := evaluate(t, surface, `document.querySelectorAll('#chat-messages *').length<2000`); result != "true" {
		t.Fatal("dense markdown expanded DOM without limit")
	}
}

func waitChatScript(t *testing.T, surface *nativeSurface, script string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if evaluate(t, surface, script) == "true" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("chat condition not satisfied: %s", script)
}

func checkChannelTransition(t *testing.T, s *nativeSurface) {
	t.Helper()
	// Capture the pending state in the same JS task as the selection, before
	// even a cached IPC response can arrive. Compare actual WebView2 layout.
	result := evaluate(t, s, `(()=>{
  const stage=document.querySelector('#image-stage'), pic=document.querySelector('#image-full');
  const channel=document.querySelector('#image-channel'), spinner=document.querySelector('#image-loading');
  const snapshot=()=>JSON.stringify([...channel.parentElement.children,document.querySelector('#image-feedback')].map(el=>{
    const {x,y,width,height}=el.getBoundingClientRect();
    return [x,y,width,height,el.textContent,getComputedStyle(el).opacity];
  }));
  stage.dispatchEvent(new WheelEvent('wheel',{deltaY:-1,cancelable:true}));
  const before=snapshot(), transform=pic.style.transform, original=pic.src;
  if (!transform || getComputedStyle(spinner).borderRadius!=='50%') return false;
  window.__channelReady=()=>stage.getAttribute('aria-busy')==='false' && pic.complete &&
    pic.naturalWidth===192 && pic.src!==original && getComputedStyle(spinner).display==='none' &&
    transform===pic.style.transform && snapshot()===before;
  for (const value of ['r','a']) {
    channel.value=value;
    channel.dispatchEvent(new Event('change'));
    if (stage.getAttribute('aria-busy')!=='true' || getComputedStyle(spinner).display==='none' ||
        pic.src!==original || stage.textContent.trim() || snapshot()!==before) return false;
  }
  document.querySelector('#image-attach-view').click();
  return document.querySelector('#image-viewer').open;
 })()`)
	if result != "true" {
		t.Fatal("channel switch lost the displayed frame, spinner or toolbar", result)
	}
	waitChatScript(t, s, `window.__channelReady()`)
}

func checkImageNavigation(t *testing.T, s *nativeSurface) {
	t.Helper()
	evaluate(t, s, `document.querySelector('#image-draft .image-tile').click();true`)
	waitChatScript(t, s, `document.querySelector('#image-caption').textContent.endsWith('1 / 2') && document.querySelector('#image-stage').ariaBusy==='false'`)
	result := evaluate(t, s, `(()=>{
  const stage=document.querySelector('#image-stage'), bounds=stage.getBoundingClientRect();
  const prev=document.querySelector('#image-prev'), next=document.querySelector('#image-next');
  const centered=button=>{
    const r=button.getBoundingClientRect();
    return stage.contains(button) && r.width>0 && r.height>0 &&
      Math.abs(r.top+r.height/2-bounds.top-bounds.height/2)<1;
  };
  if (!centered(prev) || !centered(next) || prev.getBoundingClientRect().left-bounds.left>16 ||
      bounds.right-next.getBoundingClientRect().right>16) return false;
  next.click();
  return document.querySelector('#image-viewer').open;
 })()`)
	if result != "true" {
		t.Fatal("gallery arrows must be centered at the edges of the preview", result)
	}
	waitChatScript(t, s, `document.querySelector('#image-caption').textContent.endsWith('2 / 2') && document.querySelector('#image-stage').ariaBusy==='false'`)
	evaluate(t, s, `document.querySelector('#image-prev').click();true`)
	waitChatScript(t, s, `document.querySelector('#image-caption').textContent.endsWith('1 / 2') && document.querySelector('#image-stage').ariaBusy==='false'`)
	evaluate(t, s, `document.querySelector('#image-viewer').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowLeft',bubbles:true}));true`)
	waitChatScript(t, s, `document.querySelector('#image-caption').textContent.endsWith('2 / 2')`)
}

func checkDraftImageAppend(t *testing.T, s *nativeSurface) {
	t.Helper()
	// Paste the same bytes again. Both attachments must have independent
	// controls without detaching or reloading the first preview.
	result := evaluate(t, s, `(()=>{
  const bar=document.querySelector('#image-draft'), first=bar.querySelector('.draft-tile');
  const image=first.querySelector('img'), select=bar.querySelector('select');
  const snapshot=()=>{
    const {x,y,width,height}=image.getBoundingClientRect();
    return JSON.stringify([x,y,width,height,image.src,getComputedStyle(first.lastElementChild).opacity]);
  };
  const before=snapshot();
  let reloaded=false;
  const observer=new MutationObserver(records=>{
    if (records.some(r=>r.target===image || [...r.removedNodes].some(n=>n===first || n===image))) reloaded=true;
  });
  observer.observe(bar,{childList:true,subtree:true,attributes:true,attributeFilter:['src']});
  const stable=()=>!reloaded && image===bar.querySelector('img') && select===bar.querySelector('select') &&
    image.naturalWidth===192 && snapshot()===before;
  window.__draftAppended=()=>{
    const second=bar.querySelectorAll('.draft-tile')[1];
    if (!second || second.hasAttribute('aria-busy') || second.querySelector('img')?.naturalWidth!==192 || !stable()) return false;
    select.value='low';
    select.dispatchEvent(new Event('change'));
    if (!stable()) return false;
    observer.disconnect();
    first.lastElementChild.click();
    return bar.querySelector('.draft-tile')===second && second.querySelector('span').textContent==='1';
  };
  window.__pasteDraftImage();
  const loading=bar.querySelector('.draft-tile[aria-busy="true"]');
  if (!stable() || !loading || getComputedStyle(loading,'::before').opacity!=='0') return {before,after:snapshot(),
    first:image===bar.querySelector('img'),quality:select===bar.querySelector('select')};
  return true;
 })()`)
	if result != "true" {
		t.Fatal("paste moved or reloaded the existing thumbnail", result)
	}
	waitChatScript(t, s, `window.__draftAppended()`)
}

func checkCompactPreviewResize(t *testing.T, s *nativeSurface) {
	t.Helper()
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, `document.querySelector('#chat-panel').hidden && innerHeight<400`)
	evaluate(t, s, `document.querySelector('#image-draft .image-tile').click();true`)
	waitChatScript(t, s, `document.querySelector('#image-viewer').open &&
	  document.elementFromPoint(innerWidth/2,innerHeight-2)?.className==='grip-s'`)
	resizeTestInput(t, s, 640, 350, 6)
	waitChatScript(t, s, `document.querySelector('#image-viewer').open && Math.abs(innerHeight-350)<=1`)
	evaluate(t, s, `document.querySelector('#image-close').click();true`)
	waitChatScript(t, s, `!document.querySelector('#image-viewer').open && Math.abs(innerHeight-350)<=1 &&
	  document.elementFromPoint(innerWidth/2,innerHeight-2)?.className==='grip-s'`)
	if p := loadLayout(s.home); p.Width != 640 || p.Chat != 480 || p.Compact != 350 {
		t.Fatal("resizing a compact preview must preserve the chat height", p)
	}
	evaluate(t, s, `document.querySelector('#chat-expand').click();true`)
	waitChatScript(t, s, `!document.querySelector('#chat-panel').hidden && Math.abs(innerHeight-480)<=1`)
}

func checkImageViewer(t *testing.T, s *nativeSurface, fixture *surfaceChatFixture) {
	t.Helper()
	// Dispatch the browser's paste payload without modifying the Windows clipboard.
	evaluate(t, s, `(()=>{
  const canvas=document.createElement("canvas");
  canvas.width=192;canvas.height=96;
  const g=canvas.getContext('2d'),pixels=g.createImageData(192,96);
  crypto.getRandomValues(pixels.data.subarray(0,60000));
  g.putImageData(pixels,0,0);
  canvas.toBlob(blob=>{
   window.__pasteDraftImage=(brokenBatch=false)=>{
    const d=new DataTransfer();d.items.add(new File([blob],"texture.png",{type:blob.type}));
    if(brokenBatch)d.items.add(new File(["invalid"],"broken.png",{type:blob.type}));
    document.getElementById("input").dispatchEvent(new ClipboardEvent("paste",{clipboardData:d,bubbles:true,cancelable:true}));
   };
   window.__pasteDraftImage();
   window.__firstSlot=document.querySelector('#image-draft .draft-tile');
   window.__spinnerInitiallyHidden=getComputedStyle(window.__firstSlot,'::before').opacity==='0';
  });
  return true;
 })()`)
	// Hold the first thumbnail response, even after upload finishes. The same
	// empty slot must show a delayed spinner, never the clipboard filename.
	waitChatScript(t, s, `(()=>{
  const tile=window.__firstSlot, img=tile?.querySelector('img');
  if (!img || !window.__spinnerInitiallyHidden || !tile.isConnected) return false;
  const spinner=getComputedStyle(tile,'::before');
  return img.alt==='' && getComputedStyle(img).visibility==='hidden' &&
    spinner.animationDelay.split(',')[0]==='0.2s' && spinner.opacity==='1';
 })()`)
	close(fixture.thumbnailGate)
	waitChatScript(t, s, `window.__firstSlot.querySelector('img').naturalWidth===192 &&
   getComputedStyle(window.__firstSlot.querySelector('img')).visibility==='visible' &&
   getComputedStyle(window.__firstSlot,'::before').content==='none'`)
	checkDraftImageAppend(t, s)
	evaluate(t, s, `document.querySelector('#image-draft .image-tile').click();true`)
	waitChatScript(t, s, `document.querySelector('#image-viewer').open&&document.querySelector('#image-full').naturalWidth===192`)
	waitChatScript(t, s, `document.elementFromPoint(innerWidth-2,innerHeight-2)?.className==='grip-se'`)
	resizeTestInput(t, s, 640, 480, 8)
	waitChatScript(t, s, `document.querySelector('#image-viewer').open &&
	  Math.abs(innerWidth-640)<=1 && Math.abs(innerHeight-480)<=1 &&
	  document.elementFromPoint(innerWidth-2,innerHeight/2)?.className==='grip-e'`)
	if p := loadLayout(s.home); p.Width != 640 || p.Chat != 480 || p.Compact != 0 {
		t.Fatal("resizing the preview should update the chat layout", p)
	}
	if result := evaluate(t, s, `[typeof showSaveFilePicker,typeof navigator.clipboard?.write,typeof ClipboardItem]`); result != `["function","function","function"]` {
		t.Fatal("export APIs", result)
	}
	if result := evaluate(t, s, `['image-prev','image-next'].every(id=>getComputedStyle(document.getElementById(id)).display==='none')`); result != "true" {
		t.Fatal("single image shows arrows", result)
	}
	checkChannelTransition(t, s)
	evaluate(t, s, `document.querySelector('#image-attach-view').click();true`)
	waitChatScript(t, s, `!document.querySelector('#image-viewer').open&&document.querySelectorAll('#image-draft img').length===2&&!document.querySelector('#image-draft [aria-busy="true"]')&&!document.querySelector('#chat-send').disabled`)
	waitChatScript(t, s, `Math.abs(innerWidth-640)<=1 && Math.abs(innerHeight-480)<=1 &&
	  document.elementFromPoint(innerWidth-2,innerHeight/2)?.className==='grip-e'`)
	checkCompactPreviewResize(t, s)
	checkImageNavigation(t, s)
	surfaceSync(t, s, func() { uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 4) })
	evaluate(t, s, `document.querySelector('#image-next').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));true`)
	waitChatScript(t, s, `!document.querySelector('#image-viewer').open && !document.querySelector('#chat-panel').hidden &&
	  document.querySelectorAll('#image-draft .image-tile').length===2`)
	if !experienceState(t, s).visible {
		t.Fatal("Escape in image preview hid the chat window")
	}
	escapeControl(t, s, "#input")
	surfaceSync(t, s, func() { s.showContent(true); uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 4) })
	evaluate(t, s, `document.querySelector('#image-draft select').value='high';document.querySelector('#image-draft select').dispatchEvent(new Event('change'));true`)
	waitChatScript(t, s, `!document.querySelector('#chat-send').disabled`)
	evaluate(t, s, `document.querySelector('#chat-send').click();true`)
	select {
	case req := <-fixture.submitted:
		if req.Text != "" || req.Quality != "high" || len(req.ImageIDs) != 2 || req.ImageIDs[0] == req.ImageIDs[1] {
			t.Fatal("image only submission", req)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no image submission")
	}
	waitChatScript(t, s, `!document.querySelector('#chat-send').disabled&&document.querySelectorAll('#image-draft img').length===2&&!document.querySelector('.chat-user')`)
	evaluate(t, s, `for(let i=0;i<2;i++)document.querySelector('#image-draft .draft-tile button:not(.image-tile)').click();true`)
	waitChatScript(t, s, `document.querySelector('#image-draft').hidden`)

	// The second file fails decoding after the first one has fully uploaded.
	evaluate(t, s, `window.__pasteDraftImage(true);true`)
	select {
	case ids := <-fixture.discarded:
		if len(ids) != 1 {
			t.Fatal("expected only the completed upload to be discarded", ids)
		}
		if _, err := fixture.media.Resolve("", ids); err == nil {
			t.Fatal("failed paste kept its completed file")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("failed paste did not discard the partial batch")
	}
	waitChatScript(t, s, `document.querySelector('#image-draft').hidden`)
}
