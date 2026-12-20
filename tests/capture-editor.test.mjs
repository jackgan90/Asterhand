import assert from 'node:assert/strict';
import test from 'node:test';
import {
  between, boundary, contains, desktopPointer, display, exceedsDrag, floatAt, handles, hitHandle, mapRect, move,
  nearest, pixel, resize, rotated, sourcePoint, turnPoint, viewport, windowAt, zoom,
} from '../internal/quickinput/assets/capture-geometry.mjs';
import {
  addSample, CapacityError, colors, EditDocument, validGesture,
} from '../internal/quickinput/assets/capture-document.mjs';
import {colorHex} from '../internal/quickinput/assets/capture-overlay.mjs';
import {average, mosaicSpan} from '../internal/quickinput/assets/capture-render.mjs';

const frame = {x: 0, y: 0, width: 3840, height: 2160};
const region = {x: 80, y: 90, width: 320, height: 210};

test('physical screen coordinates stay contiguous across the virtual desktop origin and reverse drag', () => {
  const v = viewport(frame, 0, 3072, 1728, false);
  const start = boundary(v, {x: 1456, y: 40});
  const end = boundary(v, {x: 1696, y: 200});
  const expected = {x: 1820, y: 50, width: 300, height: 200};
  assert.deepEqual(between(start, end), expected);
  assert.deepEqual(between(end, start), expected);
  assert.deepEqual(pixel(v, {x: 1536, y: 40}), {x: 1920, y: 50});
  assert.deepEqual(display(v, {x: 1920, y: 50}), {x: 1536, y: 40});
  assert.deepEqual(boundary(v, {x: 3071, y: 1727}), {x: 3840, y: 2160});
  assert.deepEqual(pixel(v, {x: 3072, y: 1728}), {x: 3839, y: 2159});
  const original = viewport(frame, 0, 3840, 2160, false);
  assert.deepEqual(between(boundary(original, frame), boundary(original, {x: 3839, y: 2159})), frame);
  assert.deepEqual(boundary(original, {x: -2, y: -22}), {x: 0, y: 0});
});

test('window hits and drag tolerance use source pixels across display scales', () => {
  const v = viewport(frame, 0, 3072, 1728, false);
  const taskbar = {x: 100, y: 90, width: 20, height: 20, taskbar: true};
  const windows = [taskbar, region, frame];
  const screen = {x: 0, y: 0, width: 1920, height: 1080};
  assert.equal(windowAt(windows, v, {x: 80, y: 72}, screen), screen);
  assert.equal(windowAt([region, taskbar], v, {x: 80, y: 72}, screen), region);
  assert.equal(windowAt(windows, v, {x: 96, y: 72}, screen), region);
  assert.equal(windowAt(windows, v, {x: 320, y: 72}), frame);
  assert.equal(windowAt(windows, v, {x: -1, y: 72}), null);
  const monitor = {dragX: 4, dragY: 6};
  const down = {x: 100, y: 120};
  assert.equal(exceedsDrag(v, down, {x: 97, y: 124}, monitor), false);
  assert.equal(exceedsDrag(v, down, {x: 96, y: 120}, monitor), true);
  assert.equal(exceedsDrag(v, down, {x: 100, y: 125}, monitor), true);
});

test('native preview and pointer down agree on adjacent pixels at fractional DPI', () => {
  const source = {x: 0, y: 0, width: 2560, height: 1440};
  for (const ratio of [1.25, 1.5]) {
    const v = viewport(source, 0, Math.round(2560 / ratio), Math.round(1440 / ratio), false);
    const left = {...source, width: 1500};
    const right = {...source, x: 1500, width: 1060};
    for (const x of [1499, 1500, 1501]) {
      const native = display(v, {x: x + 0.5, y: 450.5});
      const click = desktopPointer(v, {x: Math.fround(x / ratio), y: 450 / ratio}, ratio);
      assert.deepEqual(click, native);
      assert.deepEqual(pixel(v, click), {x, y: 450});
      assert.equal(windowAt([left, right], v, click), x < 1500 ? left : right);
    }
  }
  const scaled = viewport(source, 0, 1280, 720, false);
  const p = {x: 350, y: 260};
  assert.deepEqual(desktopPointer(scaled, p, 1.5), p);
});

test('moving clamps the whole selection and all eight handles are reachable on small selections', () => {
  assert.deepEqual(move(region, -200, 3000, frame), {...region, x: 0, y: 1950});
  assert.deepEqual(move(region, 6000, -400, frame), {...region, x: 3520, y: 0});
  const small = {...region, width: 1, height: 1};
  const points = handles(small);
  assert.equal(Object.keys(points).length, 8);
  for (const [key, p] of Object.entries(points)) {
    assert.equal(hitHandle(small, p), key);
    assert.ok(contains(frame, p));
  }
  assert.equal(hitHandle(small, small), undefined);
  const expected = {
    n: [80, 91, 320, 209], e: [80, 90, 321, 210], s: [80, 90, 320, 211], w: [81, 90, 319, 210],
    nw: [81, 91, 319, 209], ne: [80, 91, 321, 209], se: [80, 90, 321, 211], sw: [81, 90, 319, 211],
  };
  for (const [key, [x, y, width, height]] of Object.entries(expected)) {
    assert.deepEqual(resize(region, key, 1, 1, frame), {x, y, width, height});
  }
  assert.deepEqual(resize(region, 'se', -1000, -1000, frame), small);
  assert.deepEqual(resize(region, 'nw', 1000, 1000, frame), {...small, x: 399, y: 299});
});

test('monitor holes and edges keep the whole toolbar on a real display', () => {
  const left = {x: 0, y: 200, width: 1024, height: 768};
  const right = {x: 1024, y: 0, width: 1920, height: 1080};
  const monitors = [left, right];
  const gap = {x: 1003, y: 10};
  assert.ok(!monitors.some(m => contains(m, gap)));
  assert.equal(nearest(monitors, gap), right);
  const dock = {width: 560, height: 140};
  const top = floatAt({x: 0, y: 790, width: 870, height: 130}, dock, left);
  assert.ok(top.y >= 200 && top.y + dock.height < 790);
  const manual = floatAt(region, dock, right, {x: 2900, y: 1060});
  assert.deepEqual(manual, {x: 2374, y: 930});
});

test('rotated source coordinates preserve crop, pixel centers and zoom anchor', () => {
  const inner = {x: 90, y: 101, width: 100, height: 52};
  const corners = [{x: 0, y: 0}, {x: 210, y: 0}, {x: 320, y: 210}, {x: 0, y: 320}];
  for (let turns = 0; turns < 4; turns++) {
    assert.deepEqual(turnPoint(region, region, turns), corners[turns]);
    const inView = mapRect(inner, p => turnPoint(p, region, turns));
    assert.deepEqual(inView, {...rotated(100, 52, turns), x: inView.x, y: inView.y});
    assert.deepEqual(mapRect(inView, p => sourcePoint(p, region, turns)), inner);
    const center = {x: 98.5, y: 111.5};
    assert.deepEqual(sourcePoint(turnPoint(center, region, turns), region, turns), center);
  }
  const v = viewport(region, 1, 1024, 768, true);
  const focus = display(v, {x: 52, y: 75});
  assert.deepEqual(display(zoom(v, focus, 2, 1024, 768), {x: 52, y: 75}), focus);
});

test('incremental history keeps clipped content, text order and redo branches independent', () => {
  const doc = new EditDocument(frame.width, frame.height, false);
  doc.select(region);
  assert.equal(doc.canUndo, false);
  const label = {tool: 'text', text: '标注', x: 100, y: 110};
  const arrow = {tool: 'arrow', x: 90, y: 90, end: {x: 330, y: 121}};
  doc.replace(label);
  doc.replace(arrow);
  doc.select({...region, x: 400});
  assert.deepEqual(doc.marks, [label, arrow]);
  doc.undo();
  assert.deepEqual(doc.crop, region);
  doc.replace({...label, x: 220}, 0);
  assert.equal(doc.canRedo, false);
  doc.replace(undefined, 0);
  assert.deepEqual(doc.marks, [arrow]);
  doc.undo();
  assert.deepEqual(doc.marks, [{...label, x: 220}, arrow]);
  doc.undo();
  assert.deepEqual(doc.marks, [label, arrow]);
  doc.redo();
  doc.rotate();
  assert.equal(doc.turns, 1);
  doc.undo();
  assert.equal(doc.turns, 0);
  assert.equal(doc.marks[0].x, 220);
});

test('history eviction preserves the applied objects and document overflow stays recoverable', () => {
  const doc = new EditDocument(80, 80, true, {steps: 2, document: 1300});
  const marks = [1, 2, 3].map(x => ({tool: 'pen', x, y: 20}));
  marks.forEach(m => doc.replace(m));
  assert.throws(() => doc.replace({tool: 'text', text: 'x'}), CapacityError);
  assert.equal(doc.marks.length, 3);
  doc.undo();
  doc.undo();
  assert.deepEqual(doc.marks, [marks[0]]);
  assert.equal(doc.canUndo, false);
  assert.throws(() => doc.replace({tool: 'text', text: 'x'.repeat(1000)}), CapacityError);
  assert.equal(doc.canRedo, true);
  doc.redo();
  doc.replace({tool: 'text', text: 'ab'});
  assert.equal(doc.canRedo, false);
  const small = new EditDocument(80, 80, true, {history: 900});
  marks.forEach(m => small.replace(m));
  assert.equal(small.history.length, 1);
  assert.equal(small.marks.length, 3);
});

test('tools remember independent styles, ignore tiny shapes and deduplicate repeated pen samples', () => {
  const doc = new EditDocument(10, 10, true);
  doc.tool = 'text';
  doc.adjust(1000);
  doc.style.color = colors.white;
  doc.tool = 'mosaic';
  assert.equal(doc.style.size, 24);
  assert.equal(doc.style.block, 8);
  doc.adjust(-100);
  assert.equal(doc.style.size, 4);
  doc.tool = 'text';
  assert.equal(doc.style.size, 128);
  assert.equal(doc.style.color, colors.white);
  assert.equal(doc.canUndo, false);
  const mark = {tool: 'pen', points: []};
  addSample(mark, {x: 1, y: 2});
  addSample(mark, {x: 1, y: 2});
  assert.equal(mark.points.length, 1);
  assert.equal(validGesture(mark), true);
  assert.equal(validGesture({tool: 'ellipse', x: 3, y: 4, end: {x: 4, y: 6}}), false);
  assert.equal(validGesture({tool: 'arrow', x: 3, y: 4, end: {x: 3, y: 8}}), true);
});

function pixels(values) {
  const data = new Uint8ClampedArray(values.flatMap(n => [n, n, n, 255]));
  return {width: values.length, height: 1, data};
}

test('mosaic uses alpha-weighted color, clips edge blocks and rotates partial cells with the image', () => {
  const transparent = pixels([100, 200]);
  transparent.data[7] = 0;
  assert.deepEqual(average(transparent, 0, 0, 8), [100, 100, 100, 127.5]);
  assert.equal(colorHex([0, 42, 255, 127]), '#002AFF');
  function row(values, turns) {
    const canvas = pixels(values);
    const ctx = {
      canvas,
      getImageData: (x, y, w, h) => {
        assert.deepEqual([x, y, w, h], [0, 0, values.length, 1]);
        return canvas;
      },
      putImageData: () => {},
    };
    mosaicSpan(ctx, {x: 0, y: 0.5}, {x: 6, y: 0.5}, 4, 4, new Map(), turns);
    return Array.from(canvas.data.filter((v, i) => i % 4 === 0));
  }
  assert.deepEqual(row([0, 20, 40, 60, 90, 100], 0), [30, 30, 30, 30, 95, 95]);
  assert.deepEqual(row([100, 90, 60, 40, 20, 0], 1), [95, 95, 30, 30, 30, 30]);
});
