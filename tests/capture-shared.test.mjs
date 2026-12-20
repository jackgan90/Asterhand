import assert from 'node:assert/strict';
import test from 'node:test';
import {domFixture, Element, tick} from './web-fixture.mjs';

const frame = {
  kind: 'init', mode: 'chat', theme: 'frost', locale: 'zh-CN', label: 'Draft',
  x: -1, y: 0, width: 2, height: 1, monitors: [{x: -1, y: 0, width: 2, height: 1}],
};
const rgba = [203, 19, 37, 255, 15, 96, 153, 255];

// Exercise the bundled bridge and editor. The fake host detaches the buffer
// on release, just as WebView2 does. Browser tests cover actual canvas pixels.
async function capturePage(t, epoch, {legacy, subscribeFails, uploadFails, mappingFails} = {}) {
  const {document, select} = domFixture();
  const host = new EventTarget();
  const sent = [], released = [], loads = [];
  host.postMessage = message => sent.push(message);
  if (subscribeFails) host.addEventListener = (name, listener) => {
    if (name === 'sharedbufferreceived') throw new Error('unsupported event');
    EventTarget.prototype.addEventListener.call(host, name, listener);
  };
  if (!legacy) host.releaseBuffer = buffer => {
    released.push(buffer);
    structuredClone(buffer, {transfer: [buffer]});
  };
  const window = Object.assign(new EventTarget(), {
    location: {search: '?epoch=' + epoch}, chrome: {webview: host}, innerWidth: 2, innerHeight: 1,
  });
  class Image extends Element {
    constructor() { super('img', document); }
    set src(value) { loads.push({value, image: this}); }
  }
  class ImageData {
    constructor(data, width, height) { Object.assign(this, {data, width, height}); }
  }
  class Canvas extends Element {
    constructor() { super('canvas', document); }
    getContext() {
      return {putImageData: ({data, width, height}, x, y) => {
        if (uploadFails) throw new Error('upload');
        this.upload = {source: data.buffer, pixels: [...data], width, height, x, y};
      }};
    }
  }
  const surface = select('#surface');
  select('#editor').querySelector = select;
  select('#writing').querySelector = select;
  select('#drawing').getContext = () => ({});
  select('#sample').getContext = () => ({clearRect() {}});
  surface.prepend = node => surface.insertBefore(node, surface.children[0]);
  for (const el of [surface, select('#frame')]) el.classList.toggle = () => {};
  document.createElement = tag => {
    const node = tag === 'canvas' ? new Canvas() : new Element(tag, document);
    node.style.setProperty = () => {};
    return node;
  };
  const callbacks = [];
  const paint = () => callbacks.splice(0).forEach(callback => callback());
  const globals = {window, document, Image, ImageData, HTMLImageElement: Image,
    requestAnimationFrame(callback) { return callbacks.push(callback); },
    HTMLCanvasElement: Canvas, cancelAnimationFrame() {}};
  Object.assign(globalThis, globals);
  const hide = () => window.dispatchEvent(new Event('pagehide'));
  t.after(() => {
    hide();
    for (const key of Object.keys(globals)) delete globalThis[key];
  });
  await import('../internal/quickinput/assets/capture-bridge.mjs?' + epoch);
  const init = {...frame, generation: epoch, src: '/frame-' + epoch};
  const message = data => host.dispatchEvent(Object.assign(new Event('message'), {data}));
  const share = (additionalData, bytes = rgba) => {
    const buffer = new Uint8Array(bytes).buffer;
    host.dispatchEvent(Object.assign(new Event('sharedbufferreceived'), {additionalData, getBuffer() {
      if (mappingFails) throw new Error('unavailable');
      return buffer;
    }}));
    return buffer;
  };
  return {init, sent, loads, released, share, message, surface, hide, paint};
}

test('only one frame for this document is accepted, and every shared view is released', async t => {
  const p = await capturePage(t, 'current');
  assert.deepEqual(p.sent, [{kind: 'ready', version: 1, generation: 'current', shared: true}]);
  const stale = {...p.init, generation: 'previous'};
  p.message(stale);
  const old = p.share(stale);
  const wrongMode = p.share({...p.init, mode: 'edit'});
  assert.equal(p.surface.children.length, 0);
  const accepted = p.share(p.init);
  const duplicate = p.share(p.init);
  p.message(p.init);
  assert.deepEqual(p.released, [old, wrongMode, accepted, duplicate]);
  assert.equal(accepted.byteLength, 0);
  await tick();
  assert.equal(p.loads.length, 0);
  assert.equal(p.sent.length, 1);
  p.paint();
  assert.equal(p.sent.length, 1);
  p.paint();
  assert.deepEqual(p.sent.slice(1), [{kind: 'initialized', version: 1, generation: 'current'}]);
  assert.equal(p.surface.children.length, 1);
  const canvas = p.surface.children[0];
  assert.equal(canvas.upload.source, accepted);
  assert.deepEqual(canvas.upload, {source: accepted, pixels: rgba, width: 2, height: 1, x: 0, y: 0});
  p.hide();
  assert.equal(canvas.width, 0);
  assert.equal(p.surface.children.length, 0);
});

for (const failure of ['mapping', 'upload', 'length', 'legacy', 'subscribe']) {
  test('fallback loads the original frame once after ' + failure, async t => {
    const shared = failure !== 'legacy' && failure !== 'subscribe';
    const p = await capturePage(t, failure, {
      legacy: failure === 'legacy', subscribeFails: failure === 'subscribe',
      mappingFails: failure === 'mapping', uploadFails: failure === 'upload',
    });
    assert.equal(p.sent[0].shared, shared);
    if (shared) p.share({...p.init, mode: 'screen'}, failure === 'length' ? rgba.slice(0, 4) : rgba);
    else p.message(p.init);
    assert.equal(p.released.length, shared && failure !== 'mapping' ? 1 : 0);
    assert.equal(p.loads.length, 1);
    p.message(p.init);
    assert.deepEqual(p.loads.map(x => x.value), [p.init.src]);
    const {image} = p.loads[0];
    image.naturalWidth = 2;
    image.naturalHeight = 1;
    image.onload();
    await tick();
    assert.equal(p.surface.children[0], image);
    p.paint();
    assert.deepEqual(p.sent.map(m => m.kind), ['ready']);
    p.paint();
    assert.deepEqual(p.sent.map(m => m.kind), ['ready', 'initialized']);
  });
}

test('a page hidden between animation frames cannot reveal the editor', async t => {
  const p = await capturePage(t, 'interrupted');
  p.share(p.init);
  await tick();
  p.paint();
  p.hide();
  p.paint();
  assert.deepEqual(p.sent.map(m => m.kind), ['ready']);
  assert.equal(p.surface.children.length, 0);
});

test('unloading during an image load prevents a late initialization', async t => {
  const p = await capturePage(t, 'leaving');
  p.message(p.init);
  p.hide();
  p.loads[0].image.onload();
  await tick();
  assert.equal(p.surface.children.length, 0);
  assert.deepEqual(p.sent.map(m => m.kind), ['ready']);
});
