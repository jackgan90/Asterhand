import test from 'node:test';
import assert from 'node:assert/strict';
import {connectionView} from '../internal/quickinput/assets/chat-connection.mjs';

test('connection failures back off independently, visibility and success reset the delay', async t => {
  let next, response = 'throw', busy = false;
  const calls = [];
  t.mock.method(globalThis, 'setTimeout', (fn, ms) => (next = {fn, ms}));
  t.mock.method(globalThis, 'clearTimeout', () => { next = null; });
  const view = connectionView({dataset:{}}, {async call(action) {
    calls.push(action);
    if (response === 'throw') throw new Error('offline');
    return {connection: response};
  }}, () => busy);
  const step = async ms => {
    assert.equal(next.ms, ms);
    await next.fn();
  };
  view.visible(true);
  await Promise.resolve();
  for (const ms of [2000, 4000, 8000, 16000, 30000]) await step(ms);
  response = 'connected';
  await step(30000);
  for (const ms of [1000, 1000, 2000, 5000, 10000]) await step(ms);
  busy = true;
  await step(30000);
  response = 'unavailable';
  await step(1000);
  await step(2000);
  view.visible(false);
  assert.equal(next, null);
  view.visible(true);
  await Promise.resolve();
  assert.equal(next.ms, 2000);
  assert.equal(calls.filter(c => c === 'connect').length, 2);
  view.dispose();
  assert.equal(next, null);
});
