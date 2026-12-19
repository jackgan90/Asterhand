import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdir, mkdtemp, readFile, rm, writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {ownedStopTarget, requestGatewayStop} from '../internal/executor/chatbridge/shutdown.mjs';

async function stopFixture(t) {
  const state = await mkdtemp(join(tmpdir(), 'asterhand-stop-'));
  t.after(() => rm(state, {recursive: true, force: true}));
  const directory = join(state, 'tmp', 'openclaw');
  await mkdir(directory, {recursive: true});
  const file = join(directory, 'gateway.state.lock');
  const target = {pid: 1234, port: 5500, ownerId: 'expected-owner'};
  await writeFile(file, JSON.stringify({...target, role: 'gateway'}));
  return {state, file, target};
}

test('private shutdown only targets the spawned PID on its assigned port and leaves lock ownership to OpenClaw', async t => {
  const {state, file, target} = await stopFixture(t);
  assert.equal(await ownedStopTarget(state, target.pid + 1, target.port), undefined);
  assert.equal(await ownedStopTarget(state, target.pid, target.port + 1), undefined);
  assert.deepEqual(await ownedStopTarget(state, target.pid, target.port), target);
  assert.equal(JSON.parse(await readFile(file, 'utf8')).ownerId, target.ownerId);
  await writeFile(file, JSON.stringify({...target, ownerId: ''}));
  assert.equal(await ownedStopTarget(state, target.pid, target.port), undefined);
});

test('only the isolated stop socket requests the targeted lifecycle permission', async t => {
  const {state, target} = await stopFixture(t);
  const previous = process.env.OPENCLAW_STATE_DIR;
  const original = globalThis.WebSocket;
  t.after(() => {
    globalThis.WebSocket = original;
    if (previous === undefined) delete process.env.OPENCLAW_STATE_DIR;
    else process.env.OPENCLAW_STATE_DIR = previous;
  });
  process.env.OPENCLAW_STATE_DIR = state;
  const frames = [];
  globalThis.WebSocket = class {
    static OPEN = 1;
    readyState = 1;
    constructor(url) {
      assert.equal(url, 'ws://127.0.0.1:' + target.port);
      queueMicrotask(() => this.onmessage({data: JSON.stringify({type:'event', event:'connect.challenge'})}));
    }
    send(data) {
      const frame = JSON.parse(data);
      frames.push(frame);
      queueMicrotask(() => this.onmessage({data: JSON.stringify({type:'res', id:frame.id, ok:true})}));
    }
    close() {}
  };
  const gateway = {child:{pid:target.pid}, port:target.port, token:'temporary'};
  await requestGatewayStop({...gateway, childFailed:true});
  await requestGatewayStop({...gateway, child:{pid:target.pid + 1}});
  assert.equal(frames.length, 0);
  await requestGatewayStop(gateway);
  assert.deepEqual(frames.map(f=>f.method), ['connect','gateway.stop.request']);
  assert.deepEqual(frames[0].params.scopes, ['operator.admin']);
  assert.deepEqual(frames[1].params, {target});
});
