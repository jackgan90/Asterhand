import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, flush, B} from './chat-ui-fixture.mjs';

const remote = {node_id:'restored-peer-00001', role_id:'default'};
const local = {...target, name:'A'};

test('a rebuilt chat host restores its remote conversation before handling the local queue', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.setDraft('private draft for B');
    h.hold('hello');
    h.hold('peer_hello');
    await h.open();
    const envelope = {selected_node_id:remote.node_id, clear_sequence:h.editor.snapshot().revision};
    h.reply('hello', {nodes:[local,{...remote,name:'B'}]}, envelope);
    await flush();
    assert.deepEqual(h.requests.map(r=>r.action), ['hello','peer_hello']);
    assert.equal(h.panel.liveTarget().remote,true);
    assert.equal(h.editor.snapshot().text, 'private draft for B');
    h.reply('peer_hello', {target:remote}, {selected:B});
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, B);
    assert.ok(h.requests.some(r=>r.action==='history' && r.conversation_id===B));
    assert.ok(h.requests.slice(1).every(r=>r.target.node_id===remote.node_id));
    assert.equal(h.requests.some(r=>['submit','enqueue'].includes(r.action)), false);
  } finally { h.close(); }
});

test('a missing peer stays selected with its unsent draft until the user changes destinations', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.setDraft('resume at the original destination');
    h.hold('hello');
    h.override('peer_hello', r => r.target.node_id === remote.node_id
      ? {target:remote,error:{code:'forbidden',message:'not paired'},queue:null}
      : {target});
    await h.open();
    h.reply('hello', {nodes:[local]}, {selected_node_id:remote.node_id});
    await flush();
    assert.equal(h.panel.liveTarget().remote,true);
    assert.equal(h.elements.get('chat-send').disabled, true);
    assert.equal(h.editor.snapshot().text, 'resume at the original destination');
    assert.equal(h.requests.some(r=>r.action==='list'), false);
    await h.elements.get('chat-new').fire('click');
    await flush();
    assert.equal(h.editor.snapshot().text,'');
    assert.ok(h.requests.some(r=>r.action==='peer_hello' && r.target.node_id===target.node_id));
    assert.equal(h.panel.liveTarget().remote, false);
    assert.equal(h.requests.some(r=>['submit','enqueue'].includes(r.action)), false);
  } finally { h.close(); }
});
