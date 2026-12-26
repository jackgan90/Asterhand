import test from 'node:test';
import assert from 'node:assert/strict';
import {createChatViewport} from '../internal/quickinput/assets/chat-viewport.mjs';
import {createChatState} from '../internal/quickinput/assets/chat-state.mjs';
import {ChatWindow} from '../internal/quickinput/assets/chat-model.mjs';
import {ChatOutbox} from '../internal/quickinput/assets/chat-outbox.mjs';
import {backgroundResults} from '../internal/quickinput/assets/chat-results.mjs';

test('painting a matching user bubble twice neither consumes the outbox nor starts a subscription', t => {
  const windowState = new ChatWindow(), outbox = new ChatOutbox();
  const state = createChatState();
  state.showFromReuse();
  state.draft.expanded = true;
  state.draft.markReady();
  state.resetForConversationSwitch('topic');
  const client = {local:'home', call:() => assert.fail('unexpected request')};
  const results = backgroundResults(client, () => {});
  t.after(results.clear);
  const timers = t.mock.method(globalThis, 'setTimeout');
  const message = {id:'saved', role:'user', blocks:[{type:'text', text:'hello'}]};
  windowState.apply({messages:[message]});
  windowState.reserve(50);
  outbox.begin('op','topic','hello');
  outbox.observe({operation_id:'op',conversation_id:'topic',user_message_id:'saved'});
  const renders = [];
  const viewport = createChatViewport({
    state, client, results, windowState, outbox, scroll:{scrollTop:0, scrollHeight:10, clientHeight:20},
    attention:{show:() => assert.fail('unexpected approval poll')},
    render:rows => renders.push(rows), updateButtons() {},
  });
  viewport.paint();
  viewport.paint();
  assert.deepEqual(renders.map(rows => rows.map(m => m.id)), [['saved'],['saved']]);
  assert.equal(outbox.entries.get('op').text, 'hello');
  assert.equal(windowState.reservedBytes, 50);
  assert.equal(timers.mock.callCount(), 0);
});
