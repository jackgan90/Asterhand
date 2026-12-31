import assert from 'node:assert/strict';
import test from 'node:test';
import {
  between, boundary, contains, desktopPointer, display, exceedsDrag, floatAt, handles, hitHandle, mapRect, move,
  nearest, pixel, resize, rotated, sourcePoint, turnPoint, viewport, windowAt, zoom,
} from '../internal/quickinput/assets/capture-geometry.mjs';
import {
  addSample, CapacityError, colors, EditDocument, MIN_ARROW_LENGTH, MIN_SHAPE_SIZE, sameMark, validGesture,
} from '../internal/quickinput/assets/capture-document.mjs';
import {colorHex} from '../internal/quickinput/assets/capture-overlay.mjs';
import {average, mosaicSpan, Painter} from '../internal/quickinput/assets/capture-render.mjs';
import {
  hitEditableMark, hitMarkHandle, markHandleCursor, markOverlay, moveMark, resizeMark,
} from '../internal/quickinput/assets/capture-marks.mjs';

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

function fakeTextCtx() {
  let fontSize = 16;
  return {
    get font() { return `${fontSize}px sans-serif`; },
    set font(value) {
      const m = /(\d+(?:\.\d+)?)px/.exec(String(value));
      if (m) fontSize = Number(m[1]);
    },
    measureText(line) { return {width: line.length * fontSize * 0.6}; },
  };
}

test('editable mark hit-testing checks strokes, arrow wings, rotated text and ignores pen/mosaic', () => {
  const ctx = fakeTextCtx();
  const source = {x: 0, y: 0, width: 800, height: 600};
  const v = viewport(source, 0, 800, 600, false);
  const space = {v, source, turns: 0, ctx};
  const rect = {tool: 'rectangle', x: 100, y: 100, end: {x: 260, y: 200}, size: 2, color: colors.red};
  const ellipse = {tool: 'ellipse', x: 320, y: 100, end: {x: 480, y: 200}, size: 2, color: colors.blue};
  const arrow = {tool: 'arrow', x: 100, y: 300, end: {x: 260, y: 300}, size: 6, solid: true, color: colors.green};
  const text = {tool: 'text', x: 350, y: 300, size: 20, bold: false, color: colors.white, turns: 0, text: 'Hello'};
  const pen = {tool: 'pen', size: 8, color: colors.yellow, points: [{x: 100, y: 100}, {x: 260, y: 100}]};
  const mosaic = {tool: 'mosaic', size: 24, block: 8, points: [{x: 360, y: 310}]};
  const marks = [rect, ellipse, arrow, text, pen, mosaic];

  // Rectangle border hits; hollow interior does not; overlying pen does not hijack hit.
  assert.equal(hitEditableMark(marks, {x: 180, y: 100}, space), 0);
  assert.equal(hitEditableMark(marks, {x: 180, y: 150}, space), -1);
  // Ellipse arc hits; center does not.
  assert.equal(hitEditableMark(marks, {x: 400, y: 100}, space), 1);
  assert.equal(hitEditableMark(marks, {x: 400, y: 150}, space), -1);
  // Arrow shaft and arrowhead wing both hit; distant corner of its bbox does not.
  assert.equal(hitEditableMark(marks, {x: 180, y: 300}, space), 2);
  assert.equal(hitEditableMark(marks, {x: 240, y: 292}, space), 2);
  assert.equal(hitEditableMark(marks, {x: 120, y: 270}, space), -1);
  // Text hits inside box even with mosaic above it.
  assert.equal(hitEditableMark(marks, {x: 365, y: 310}, space), 3);
  // Only pen/mosaic produces no editable hit.
  assert.equal(hitEditableMark([pen, mosaic], {x: 180, y: 100}, space), -1);
  // Tiny rectangle falls back to full-body hit so it remains selectable.
  const tiny = {tool: 'rectangle', x: 10, y: 10, end: {x: 16, y: 16}, size: 2, color: colors.red};
  assert.equal(hitEditableMark([tiny], {x: 13, y: 13}, space), 0);
});

test('rectangle and ellipse move on the infinite plane and resize without crossing opposite edges', () => {
  const ctx = fakeTextCtx();
  const source = {x: 0, y: 0, width: 400, height: 300};
  for (const turns of [0, 1, 2, 3]) {
    const v = viewport(source, turns, 400, 300, true, 1);
    const space = {v, source, turns, ctx};
    const rect = {tool: 'rectangle', x: 100, y: 80, end: {x: 220, y: 160}, size: 2, color: colors.red};
    const overlay = markOverlay(rect, space);
    assert.equal(overlay?.handles.length, 8);
    assert.ok(overlay?.box);
    const nw = overlay.handles.find(h => h.id === 'nw');
    assert.equal(hitMarkHandle(rect, nw, space), 'nw');
    assert.equal(markHandleCursor('nw'), 'nw-resize');

    // Move far outside crop/image bounds on the infinite plane without distortion.
    const moved = moveMark(rect, {x: -500, y: -400}, space);
    assert.equal(Math.abs(moved.end.x - moved.x), 120);
    assert.equal(Math.abs(moved.end.y - moved.y), 80);
    const movedOverlay = markOverlay(moved, space);
    assert.equal(movedOverlay?.box?.x, overlay.box.x - 500);
    assert.equal(movedOverlay?.box?.y, overlay.box.y - 400);
    assert.ok(moved.x < 0 || moved.y < 0 || moved.x > source.width || moved.y > source.height);

    // Stretch east edge beyond source bounds on the infinite plane.
    const wider = resizeMark(rect, 'e', {x: 500, y: 0}, space);
    const expectedW = turns % 2 ? 80 + 500 : 120 + 500;
    const actualSpan = turns % 2 ? Math.abs(wider.end.y - wider.y) : Math.abs(wider.end.x - wider.x);
    assert.equal(actualSpan, expectedW);

    // Dragging west edge far past east edge clamps at MIN_SHAPE_SIZE without flipping.
    const collapsed = resizeMark(rect, 'w', {x: 999, y: 0}, space);
    const minSpan = turns % 2 ? Math.abs(collapsed.end.y - collapsed.y) : Math.abs(collapsed.end.x - collapsed.x);
    assert.equal(minSpan, MIN_SHAPE_SIZE);
    assert.equal(validGesture(collapsed), true);
  }
});

test('arrow exposes two endpoint handles, moves unbounded and preserves minimum length on drag', () => {
  const ctx = fakeTextCtx();
  const source = {x: 0, y: 0, width: 400, height: 300};
  const v = viewport(source, 0, 400, 300, false);
  const space = {v, source, turns: 0, ctx};
  const arrow = {tool: 'arrow', x: 50, y: 60, end: {x: 150, y: 60}, size: 2, solid: false, color: colors.red};
  const overlay = markOverlay(arrow, space);
  assert.equal(overlay?.box, null);
  assert.deepEqual(overlay?.handles.map(h => h.id), ['start', 'end']);
  assert.equal(hitMarkHandle(arrow, {x: 50, y: 60}, space), 'start');
  assert.equal(hitMarkHandle(arrow, {x: 150, y: 60}, space), 'end');
  assert.equal(markHandleCursor('end', false), 'grab');
  assert.equal(markHandleCursor('end', true), 'grabbing');

  const moved = moveMark(arrow, {x: -100, y: -80}, space);
  assert.deepEqual({x: moved.x, y: moved.y, end: moved.end}, {x: -50, y: -20, end: {x: 50, y: -20}});

  const lengthened = resizeMark(arrow, 'end', {x: 300, y: 120}, space);
  assert.deepEqual({x: lengthened.x, y: lengthened.y, end: lengthened.end}, {x: 50, y: 60, end: {x: 450, y: 180}});

  const shrunk = resizeMark(arrow, 'end', {x: -100, y: 0}, space);
  assert.ok(Math.hypot(shrunk.end.x - shrunk.x, shrunk.end.y - shrunk.y) >= MIN_ARROW_LENGTH);
  assert.equal(validGesture(shrunk), true);
});

test('text moves unbounded and scales font size proportionally from corners across all rotations', () => {
  const ctx = fakeTextCtx();
  const source = {x: 0, y: 0, width: 400, height: 300};
  const base = {tool: 'text', x: 120, y: 100, size: 20, bold: false, color: colors.red, turns: 0, text: 'Hello'};
  for (const turns of [0, 1, 2, 3]) {
    const v = viewport(source, turns, 400, 300, true, 1);
    const space = {v, source, turns, ctx};
    const overlay = markOverlay(base, space);
    assert.deepEqual(overlay?.handles.map(h => h.id), ['nw', 'ne', 'se', 'sw']);
    const beforeBox = overlay.box;

    // Double along SE corner: NW anchor must stay pinned and size should double.
    const grown = resizeMark(base, 'se', {x: beforeBox.width, y: beforeBox.height}, space);
    assert.equal(grown.size, 40);
    const afterBox = markOverlay(grown, space).box;
    assert.ok(Math.abs(afterBox.x - beforeBox.x) <= 1);
    assert.ok(Math.abs(afterBox.y - beforeBox.y) <= 1);

    // Drag NW past SE anchor: clamps cleanly to minimum font size 8 without flipping across SE.
    const shrunk = resizeMark(base, 'nw', {x: 500, y: 500}, space);
    assert.equal(shrunk.size, 8);
    const shrunkBox = markOverlay(shrunk, space).box;
    assert.ok(Math.abs((shrunkBox.x + shrunkBox.width) - (beforeBox.x + beforeBox.width)) <= 1);
    assert.ok(Math.abs((shrunkBox.y + shrunkBox.height) - (beforeBox.y + beforeBox.height)) <= 1);

    // Unbounded move works across rotation.
    const moved = moveMark(base, {x: -300, y: -200}, space);
    assert.notDeepEqual({x: moved.x, y: moved.y}, {x: base.x, y: base.y});
  }
});

test('sameMark suppresses no-op edits, undo/redo preserves paint order and Painter previews in-place', () => {
  const doc = new EditDocument(400, 300, true);
  const rect = {tool: 'rectangle', x: 20, y: 20, end: {x: 100, y: 80}, size: 2, color: colors.red};
  const arrow = {tool: 'arrow', x: 10, y: 10, end: {x: 80, y: 80}, size: 2, solid: false, color: colors.blue};
  doc.replace(rect);
  doc.replace(arrow);
  const moved = {...rect, x: 50, end: {x: 130, y: 80}};
  doc.replace(moved, 0);
  doc.undo();
  assert.equal(doc.canRedo, true);

  // Replacing with structurally identical clone must not create history or wipe redo.
  assert.equal(sameMark(rect, {...rect, end: {...rect.end}}), true);
  doc.replace({...rect, end: {...rect.end}}, 0);
  assert.equal(doc.canRedo, true);
  assert.equal(doc.cursor, 2);

  // Redo move, then delete at index 0, then undo restores exact slot 0 before arrow.
  const redoStep = doc.redo();
  assert.equal(redoStep?.index, 0);
  assert.equal(doc.marks[0].x, 50);
  doc.replace(undefined, 0);
  assert.deepEqual(doc.marks, [arrow]);
  const undoDelete = doc.undo();
  assert.equal(undoDelete?.index, 0);
  assert.equal(undoDelete?.value, moved);
  assert.deepEqual(doc.marks, [moved, arrow]);

  // Painter renders replacement preview at the original index slot (preserving Z-order).
  const drawn = [];
  const fakeCtx = {
    canvas: {width: 400, height: 300},
    resetTransform() {},
    clearRect() {},
    translate() {},
    rotate() {},
    drawImage() {},
    save() {},
    restore() {},
    beginPath() {},
    moveTo() {},
    lineTo() {},
    stroke() { drawn.push(this.strokeStyle); },
    strokeRect() { drawn.push(this.strokeStyle); },
    fill() {},
  };
  const fakeCanvas = {width: 0, height: 0, getContext: () => fakeCtx};
  const painter = new Painter({}, fakeCanvas);
  const previewRect = {...moved, color: colors.green};
  painter.render(doc, previewRect, 0);
  // Slot 0 draws previewRect (green), then slot 1 draws arrow (blue twice: shaft + open tip).
  assert.equal(drawn[0], colors.green);
  assert.equal(drawn[1], colors.blue);
});
