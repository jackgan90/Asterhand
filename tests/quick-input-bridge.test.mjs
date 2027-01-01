import test from "node:test";
import assert from "node:assert/strict";
import {webview2Bridge} from "../internal/quickinput/assets/webview2-bridge.mjs";
import {composerFixture} from './composer-layout-fixture.mjs';

test("bridge sends unchanged envelopes and releases its exact message listener", () => {
  const host = new EventTarget(), sent = [], received = [];
  host.postMessage = message => sent.push(message);
  const bridge = webview2Bridge(host);
  const release = bridge.subscribe(message => received.push(message));
  const message = {version:1,kind:"draft_updated",generation:"generation",text:"text",revision:1};
  bridge.send(message);
  const event = new Event("message"); event.data = message;
  host.dispatchEvent(event); release(); host.dispatchEvent(event);
  assert.deepEqual(sent,[message]); assert.deepEqual(received,[message]);
});

test("editor retains handshake, IME snapshot order, generation, theme, size guard and hide", async t => {
  const dom = composerFixture(), host = new EventTarget(), sent = [];
  host.postMessage = message => sent.push(message);
  globalThis.document = dom.document;
  globalThis.window = Object.assign(dom.view, {chrome:{webview:host}});
  const {editor} = await import("../internal/quickinput/assets/input.js");
  t.after(() => { editor.dispose(); delete globalThis.document; delete globalThis.window; });
  const receive = data => { const event = new Event("message"); event.data = data; host.dispatchEvent(event); };
  assert.deepEqual(sent[0],{version:1,kind:"ready",generation:""});
  receive({kind:"init",generation:"current",revision:4,text:"old",theme:"star"});
  const input = dom.select("#input");
  assert.equal(input.disabled,false);
  assert.equal(sent[1].kind, 'resize');
  assert.ok(sent[1].height < 240);
  assert.deepEqual(sent[2],{version:1,kind:"initialized",generation:"current"});
  input.fire("compositionstart"); input.value = "new\r\n中文";
  receive({kind:"snapshot",id:"snapshot-id"});
  assert.equal(sent.length,3);
  input.fire("compositionend");
  assert.deepEqual(sent.slice(3).map(message => message.kind),["draft_updated","snapshot"]);
  assert.equal(sent.at(-1).revision,5); assert.equal(sent.at(-1).text,"new\n中文");
  assert.equal(sent.at(-1).generation,"current");
  receive({kind:"theme",theme:"frost"}); assert.equal(dom.document.documentElement.dataset.theme,"frost");
  input.value = "😀".repeat(4001); input.fire("input"); assert.equal(input.value,"new\n中文");
  const escape = new Event("keydown",{cancelable:true}); escape.key = "Escape"; input.dispatchEvent(escape);
  assert.equal(sent.at(-1).kind,"hide");
  // A visible send consumes the composer immediately, while host recovery keeps the pending text.
  const original = editor.snapshot();
  assert.equal(editor.stageSubmission('send-1', original), true);
  assert.equal(input.value, '');
  assert.equal(editor.snapshot().text, '');
  editor.setExpanded(true);
  receive({kind:'snapshot',id:'pending-send'});
  assert.equal(sent.at(-1).text, original.text);
  assert.equal(sent.at(-1).revision, original.revision);
  assert.equal(editor.restoreSubmission('other-send'), false);
  assert.equal(editor.restoreSubmission('send-1'), true);
  assert.equal(input.value, original.text);
  assert.equal(editor.stageSubmission('send-2', editor.snapshot()), true);
  assert.equal(editor.clearIfRevision(original.revision), true);
  assert.equal(input.value, '');
  receive({kind:'snapshot',id:'accepted-send'});
  assert.equal(sent.at(-1).text, '');
  assert.equal(editor.restoreSubmission('send-2'), false);
  // Retyping the same text is still a new draft and must survive an old receipt.
  input.value = original.text; input.fire('input');
  const repeated = editor.snapshot();
  editor.stageSubmission('send-3', repeated);
  input.value = original.text; input.fire('input');
  assert.ok(editor.snapshot().revision > repeated.revision);
  assert.equal(editor.clearIfRevision(repeated.revision), false);
  assert.equal(editor.restoreSubmission('send-3'), false);
  assert.equal(input.value, original.text);
  // Oversized input cannot expose the pending message as an editable duplicate.
  editor.stageSubmission('send-4', editor.snapshot());
  input.value = '😀'.repeat(4001); input.fire('input');
  assert.equal(input.value, '');
  assert.equal(editor.restoreSubmission('send-4'), true);
  editor.stageSubmission('send-5', editor.snapshot());
  input.fire('compositionstart'); input.value = '下一条';
  assert.equal(editor.restoreSubmission('send-5'), false);
  assert.equal(editor.snapshot(), null);
  input.fire('compositionend');
  assert.equal(editor.restoreSubmission('send-5'), false);
  assert.equal(input.value, '下一条');
  const pending = editor.snapshot();
  assert.equal(editor.stageSubmission('unknown-send',pending),true);
  const next = editor.snapshot({imageEdit:true});
  assert.equal(next.text,'');
  assert.ok(next.revision > pending.revision);
  assert.equal(editor.stageSubmission('image-only',next),true);
  assert.equal(editor.clearIfRevision(pending.revision),false);
  assert.equal(editor.restoreSubmission('image-only'),true);
  editor.dispose(); receive({kind:"theme",theme:"star"}); assert.equal(dom.document.documentElement.dataset.theme,"frost");
});

test('native height confirmation is isolated by editor generation and current resize identity', async t => {
  const dom = composerFixture(), host = new EventTarget(), sent = [];
  host.postMessage = message => sent.push(message);
  globalThis.document = dom.document;
  globalThis.window = Object.assign(dom.view, {chrome:{webview:host}});
  const {inputEditor} = await import('../internal/quickinput/assets/input.js');
  const editor = inputEditor(webview2Bridge(host));
  t.after(() => { editor.dispose(); delete globalThis.document; delete globalThis.window; });
  const receive = data => { const event = new Event('message'); event.data = data; host.dispatchEvent(event); };
  receive({kind:'init',generation:'current',revision:0,text:'text',theme:'star'});
  const initial = sent.find(message => message.kind === 'resize');
  receive({kind:'focus'});
  dom.setRows(4); dom.input.value = 'long text'; dom.input.fire('input'); dom.flushFrames();
  const current = sent.findLast(message => message.kind === 'resize');
  assert.notEqual(current.id, initial.id);
  receive({kind:'layout_applied',generation:'old',id:current.id,height:180}); dom.flushFrames();
  assert.equal(dom.input.style.overflowY, 'hidden');
  receive({kind:'layout_applied',generation:'current',id:initial.id,height:180}); dom.flushFrames();
  assert.equal(dom.input.style.overflowY, 'hidden');
  receive({kind:'layout_applied',generation:'current',id:current.id,height:180}); dom.flushFrames();
  assert.equal(dom.input.style.overflowY, 'auto');
});

async function escapeFixture(t) {
  const dom = composerFixture(), host = new EventTarget(), hides = [];
  host.postMessage = message => { if (message.kind === 'hide') hides.push(message); };
  globalThis.document = dom.document;
  globalThis.window = Object.assign(dom.view, {chrome:{webview:host}});
  t.after(() => {
    dom.view.dispatchEvent(new Event('pagehide'));
    delete globalThis.document;
    delete globalThis.window;
  });
  dom.select('#capture-menu').hidden = true;
  await import('../internal/quickinput/assets/input.js?' + encodeURIComponent(t.name));
  const receive = data => host.dispatchEvent(Object.assign(new Event('message'), {data}));
  receive({kind:'init', generation:'current', revision:0, text:'', theme:'star'});
  receive({kind:'focus'});
  function escape(repeat = false) {
    return dom.view.dispatchEvent(Object.assign(new Event('keydown', {cancelable:true}), {key:'Escape', repeat}));
  }
  return {...dom, hides, receive, escape};
}

test('the first Escape after reopening hides quick input even when WebView2 marks it as a repeat', async t => {
  const {escape, receive, hides} = await escapeFixture(t);
  escape();
  assert.equal(hides.length, 1);
  // The previous foreground window receives keyup after the host hides.
  receive({kind:'visibility', visible:false});
  receive({kind:'focus'});
  escape(true);
  assert.equal(hides.length, 2);
});

for (const [id, release] of [['image-viewer', 'keyup'], ['capture-picker', 'blur'], ['capture-menu', 'visibility']]) {
  test(`holding Escape after closing ${id} cannot hide quick input until ${release}`, async t => {
    const {escape, select, view, hides, receive} = await escapeFixture(t);
    const overlay = select('#' + id);
    if (id === 'capture-menu') overlay.hidden = false;
    else overlay.showModal();
    assert.equal(escape(), true, 'let the overlay handle the original Escape');
    if (id === 'capture-menu') overlay.hidden = true;
    else overlay.close();
    view.dispatchEvent(Object.assign(new Event('keyup'), {key:'Shift'}));
    assert.equal(escape(true), false);
    escape(true);
    assert.equal(hides.length, 0);
    if (release === 'keyup') view.dispatchEvent(Object.assign(new Event('keyup'), {key:'Escape'}));
    if (release === 'blur') view.dispatchEvent(new Event('blur'));
    if (release === 'visibility') receive({kind:'visibility', visible:true});
    escape(true);
    assert.equal(hides.length, 1);
  });
}
