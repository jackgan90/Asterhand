import test from 'node:test';
import assert from 'node:assert/strict';
import {checkAdmission, admissionFailure, roleState} from '../internal/executor/chatbridge/admission.mjs';
import {Gateway} from '../internal/executor/chatbridge/gateway.mjs';

const roles = [{agent_id:'main'}, {agent_id:'other'}];
const refusal = {
  agentId:'main', code:'agent-database-inspection-failed',
  reason:'prepared model runtime publication was superseded for private-path',
};

test('startup checks read only and wait for the agent after authentication', async () => {
  const gateway = new Gateway(() => {});
  let calls = 0;
  gateway.rpc = async (method, params) => {
    assert.equal(method, 'chat.history');
    assert.deepEqual(params, {sessionKey:'agent:main:asterhand:probe', limit:1});
    if (++calls === 1) throw {native:{code:'UNAVAILABLE', details:{code:'agent-database-inspection-pending'}}};
    return {messages:[]};
  };
  const deadline = Date.now() + 10000;
  assert.deepEqual(await checkAdmission(gateway, roles.slice(0,1), deadline), {blocked:new Map(), conflict:false, deadline});
  assert.equal(calls, 2);
});

test('only a structured model startup conflict on the probed agent permits recovery', async () => {
  for (const [code, details, expected] of [
    ['UNAVAILABLE', refusal, true],
    ['UNAVAILABLE', {...refusal, reason:'database integrity check failed'}, false],
    ['UNAVAILABLE', {...refusal, agentId:'other'}, false],
    ['UNAVAILABLE', {...refusal, code:'agent-database-ownership-mismatch'}, false],
    ['UNAVAILABLE', undefined, false],
    ['INVALID_REQUEST', refusal, false],
  ]) {
    const gateway = {async rpc(method, params) {
      if (params.sessionKey.includes(':main:')) throw {native:{code, details, message:refusal.reason}};
      return {messages:[]};
    }};
    const result = await checkAdmission(gateway, roles, Date.now() + 10000);
    assert.deepEqual([...result.blocked.keys()], ['main']);
    assert.equal(result.conflict, expected);
  }
  assert.equal(admissionFailure('history').message_key, 'err.conv.runtime.recovery_failed');
  assert.equal(admissionFailure('submit').code, 'rejected');
});

test('a slow role can recover on a read while the other role keeps working', async () => {
  const result = {blocked:new Map([['main', 'unavailable']]), deadline:Date.now() + 10000};
  const calls = [];
  const gateway = {async rpc(method, params) {
    calls.push([method, params.sessionKey]);
    if (calls.length === 1) throw new Error('still unavailable');
    return {messages:[]};
  }};
  assert.equal(await roleState(gateway, result, 'other', 'history'), 'ready');
  assert.equal(await roleState(gateway, result, 'main', 'connection'), 'unavailable');
  assert.equal(calls.length, 0);
  assert.equal(await roleState(gateway, result, 'main', 'connect'), 'unavailable');
  assert.equal(await roleState(gateway, result, 'main', 'history'), 'ready');
  assert.equal(await roleState(gateway, result, 'main', 'connection'), 'ready');
  assert.deepEqual(calls, Array(2).fill(['chat.history', 'agent:main:asterhand:probe']));
});

test('an unsettled turn can resume read-only reconciliation once its role is ready', async () => {
  const gateway = {async rpc() { throw new Error('timeout'); }};
  const result = await checkAdmission(gateway, roles, Date.now() + 10000);
  const calls = [];
  gateway.rpc = async (method, params) => {
    calls.push([method, params.sessionKey]);
    return {messages:[]};
  };
  assert.equal(await roleState(gateway, result, 'other', 'observe'), 'ready');
  assert.equal(await roleState(gateway, result, 'other', 'observe'), 'ready');
  assert.deepEqual(calls, [['chat.history', 'agent:other:asterhand:probe']]);
  assert.deepEqual([...result.blocked.keys()], ['main']);
});

const pending = {native:{code:'UNAVAILABLE', details:{code:'agent-database-inspection-pending'}}};

test('a pending database can take over 55 seconds but never gets a new startup budget', async t => {
  let now = 0;
  t.mock.method(Date, 'now', () => now);
  t.mock.method(globalThis, 'setTimeout', (fn, ms) => { now += ms; fn(); });
  const gateway = {async rpc() {
    if (now < 60000) throw pending;
    return {messages:[]};
  }};
  const result = await checkAdmission(gateway, roles, 120000);
  assert.equal(now, 60000);
  assert.equal(result.blocked.size, 0);
  now = 0;
  const expired = await checkAdmission(gateway, roles, 30001);
  assert.equal(now, 30001);
  assert.equal(expired.blocked.size, 2);
  assert.equal(expired.conflict, false);
});

test('a healthy role can work while the other role continues startup', async () => {
  let ready = false;
  const gateway = {async rpc(method, params) {
    if (!ready && params.sessionKey.includes(':main:')) throw pending;
    return {messages:[]};
  }};
  const result = await checkAdmission(gateway, roles, Date.now() + 10000);
  assert.equal(await roleState(gateway, result, 'other', 'connection'), 'ready');
  assert.equal(await roleState(gateway, result, 'main', 'connection'), 'connecting');
  const state = await roleState(gateway, result, 'main', 'history');
  assert.equal(admissionFailure('history', state).message_key, 'err.conv.runtime.starting_draft_kept');
  ready = true;
  assert.equal(await roleState(gateway, result, 'main', 'history'), 'ready');
  assert.equal(result.blocked.size, 0);
});

test('role preparation shares the deadline, with just one fresh read for a late caller', async t => {
  let now = 0, calls = 0;
  t.mock.method(Date, 'now', () => now);
  t.mock.method(globalThis, 'setTimeout', (fn, ms) => { now += ms; fn(); });
  const gateway = {async rpc(method) {
    assert.equal(method, 'chat.history');
    calls++;
    if (now < 60000) throw pending;
    return {messages:[]};
  }};
  const slow = deadline => ({blocked:new Map([['main','connecting']]), deadline});
  const result = slow(120000);
  assert.equal(await roleState(gateway, result, 'main', 'prepare'), 'ready');
  assert.equal(now, 60000);
  now = 0;
  const expired = slow(30000);
  assert.equal(await roleState(gateway, expired, 'main', 'prepare'), 'unavailable');
  assert.equal(now, 30000);
  now = 180000;
  for (const action of ['prepare', 'create', 'submit']) {
    calls = 0;
    assert.equal(await roleState(gateway, slow(30000), 'main', action), 'ready');
    assert.equal(calls, 1);
  }
  now = 0;
  assert.equal(await roleState(gateway, slow(120000), 'main', 'submit'), 'connecting');
  assert.equal(now, 0);
});

test('a slow status probe does not terminate a pending role', async () => {
  const result = {blocked:new Map([['main','connecting']]), deadline:Date.now() + 10000};
  const gateway = {async rpc() { throw {message_key:'err.chatbridge.response_timeout'}; }};
  assert.equal(await roleState(gateway, result, 'main', 'connection'), 'connecting');
  result.blocked.set('main','unavailable');
  gateway.rpc = async () => { throw pending; };
  assert.equal(await roleState(gateway, result, 'main', 'history'), 'connecting');
});
