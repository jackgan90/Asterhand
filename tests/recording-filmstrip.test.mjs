import assert from 'node:assert/strict';
import test from 'node:test';
import {filmstrip} from '../internal/quickinput/assets/capture-playback.mjs';

// Sixteen seconds makes each slot two seconds wide. Keep seek completion
// manual so the tests can independently advance decoder and retry clocks.
function start(t, paint = () => 'ok') {
  t.mock.timers.enable({apis: ['setTimeout']});
  const cells = [], seeks = [], draws = [];
  const decoder = {
    videoWidth: 2956, videoHeight: 1626, duration: 16, readyState: 4,
    get currentTime() { return seeks.at(-1); },
    set currentTime(seconds) { seeks.push(seconds); this.seeking = true; },
    pause() {},
    removeAttribute(name) { delete this[name]; },
    load() { this.detached = (this.detached ?? 0) + 1; },
  };
  const doc = {
    createElement(name) {
      if (name === 'video') return decoder;
      if (name === 'span') return {
        style: {},
        replaceWith(canvas) { cells[cells.indexOf(this)] = canvas; },
      };
      const canvas = {getContext: () => context};
      const context = {
        isContextLost: () => canvas.lost,
        clearRect() { canvas.pixel = undefined; },
        drawImage(video) {
          draws.push(video.currentTime);
          const result = paint(video.currentTime, draws.length);
          if (result === 'lost') canvas.lost = true;
          if (result === 'error') throw new Error('frame unavailable');
          if (result === 'ok') canvas.pixel = video.currentTime;
        },
        getImageData() {
          return {data: [0, 0, 0, canvas.pixel === undefined ? 0 : 255]};
        },
      };
      return canvas;
    },
  };
  const stop = filmstrip('/synthetic.mp4', {ownerDocument: doc, append: node => cells.push(node)});
  decoder.onloadedmetadata();
  const seeked = () => {
    decoder.seeking = false;
    decoder.onseeked();
  };
  return {decoder, cells, draws, seeks, seeked, stop};
}

test('opaque black frames are accepted without any extra seeks or draws', t => {
  const {decoder, cells, draws, seeks, seeked} = start(t);
  for (let i = 0; i < 8; ++i) seeked();
  assert.deepEqual(seeks, [1, 3, 5, 7, 9, 11, 13, 15]);
  assert.deepEqual(draws, seeks);
  assert.deepEqual(cells.map(cell => cell.pixel), seeks);
  assert.equal(decoder.detached, 1);
});

test('a delayed frame, a transparent draw and a thrown draw each retry in place', t => {
  const {decoder, cells, draws, seeked} = start(t, (_, n) => n === 1 ? 'empty' : n === 3 ? 'error' : 'ok');
  decoder.readyState = 1;
  seeked();
  assert.equal(draws.length, 0);
  decoder.readyState = 2;
  t.mock.timers.tick(32);
  assert.equal(cells.length, 0);
  t.mock.timers.tick(64);
  seeked();
  t.mock.timers.tick(32);
  for (let i = 2; i < 8; ++i) seeked();
  assert.deepEqual(draws.slice(0, 4), [1, 1, 3, 3]);
  assert.deepEqual(cells.map(cell => cell.pixel), [1, 3, 5, 7, 9, 11, 13, 15]);
});

test('the first three unavailable frames are resampled inside their original intervals', t => {
  const {cells, seeks, seeked} = start(t, s => [1, 3, 5].includes(s) ? 'empty' : 'ok');
  for (let i = 0; i < 3; ++i) {
    seeked();
    t.mock.timers.tick(32);
    t.mock.timers.tick(64);
  }
  for (let i = 3; i < 8; ++i) seeked();
  assert.equal(cells.length, 8);
  assert.equal(cells[3].pixel, 7);
  for (let i = 0; i < 3; ++i) seeked();
  assert.deepEqual(seeks.slice(8), [.5, 2.5, 4.5]);
  assert.deepEqual(cells.map(cell => cell.pixel), [.5, 2.5, 4.5, 7, 9, 11, 13, 15]);
});

test('a lost canvas and a stalled seek leave other slots in place and retry with fresh frames', t => {
  const {cells, decoder, seeked} = start(t, s => s === 1 ? 'lost' : 'ok');
  seeked();
  t.mock.timers.tick(32);
  t.mock.timers.tick(64);
  t.mock.timers.tick(3000);
  for (let i = 0; i < 8; ++i) seeked();
  assert.deepEqual(cells.map(cell => cell.pixel), [.5, 2.5, 5, 7, 9, 11, 13, 15]);
  assert.equal(decoder.detached, 1);
});

test('slow initial decoding and long seeks can finish without being repeatedly superseded', t => {
  const {cells, decoder, seeked} = start(t);
  for (let i = 0; i < 8; ++i) {
    t.mock.timers.tick(i === 0 ? 3100 : 1650);
    seeked();
  }
  assert.equal(decoder.detached, 1);
  assert.deepEqual(cells.map(cell => cell.pixel), [1, 3, 5, 7, 9, 11, 13, 15]);
});

test('permanent failures have bounded retries and do not shift later timestamps', t => {
  const {cells, decoder, draws, seeked} = start(t, s => s < 2 ? 'empty' : 'ok');
  for (let i = 0; i < 9; ++i) {
    seeked();
    t.mock.timers.tick(32);
    t.mock.timers.tick(64);
  }
  assert.equal(decoder.detached, 1);
  assert.equal(draws.length, 6 + 7);
  assert.equal(cells[0].style.width, '12.5%');
  assert.deepEqual(cells.slice(1).map(cell => cell.pixel), [3, 5, 7, 9, 11, 13, 15]);
});

test('closing during a retry permanently disarms the decoder and pending callbacks', t => {
  const {decoder, cells, draws, seeked, stop} = start(t, () => 'empty');
  const lateEvent = decoder.onseeked;
  seeked();
  stop();
  stop();
  lateEvent();
  t.mock.timers.tick(16000);
  assert.deepEqual(draws, [1]);
  assert.equal(cells.length, 0);
  assert.equal(decoder.detached, 1);
  assert.equal(decoder.onseeked, null);
  assert.equal(decoder.src, undefined);
});

test('a stalled decoder is released within the total deadline', t => {
  const {decoder, seeks} = start(t);
  for (let i = 0; i < 15; ++i) t.mock.timers.tick(1000);
  assert.equal(decoder.detached, 1);
  assert.equal(decoder.onseeked, null);
  assert.ok(seeks.length < 16);
});
