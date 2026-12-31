import {between, rotated, turnPoint, contains} from './capture-geometry.mjs';

const quarterTurn = Math.PI / 2;
export const fontFamily = '"Segoe UI", "Microsoft YaHei", sans-serif';
export const lineHeight = mark => Math.ceil(mark.size * 1.3);
export const textFont = mark => (mark.bold ? '700 ' : '400 ') + mark.size + 'px ' + fontFamily;

export function textSize(ctx, mark) {
  ctx.font = textFont(mark);
  const lines = mark.text.split('\n');
  const width = lines.reduce((w, line) => Math.max(w, ctx.measureText(line).width), 0);
  return {width: Math.ceil(width), height: lineHeight(mark) * lines.length};
}

export function textLocalPoint(mark, lx, ly) {
  switch (mark.turns) {
    case 1: return {x: mark.x + ly, y: mark.y - lx};
    case 2: return {x: mark.x - lx, y: mark.y - ly};
    case 3: return {x: mark.x - ly, y: mark.y + lx};
    default: return {x: mark.x + lx, y: mark.y + ly};
  }
}

export function textBounds(ctx, mark) {
  const {width, height} = textSize(ctx, mark);
  return between(textLocalPoint(mark, 0, 0), textLocalPoint(mark, width, height));
}

export function textAt(ctx, marks, point) {
  for (let i = marks.length - 1; i >= 0; i--) {
    const mark = marks[i];
    if (mark.tool !== 'text') continue;
    const local = turnPoint(point, {...mark, width: 0, height: 0}, mark.turns);
    const r = {x: 0, y: 0, ...textSize(ctx, mark)};
    if (contains(r, local)) return i;
  }
  return -1;
}

export function arrowGeometry(mark) {
  const dx = mark.end.x - mark.x;
  const dy = mark.end.y - mark.y;
  const length = Math.hypot(dx, dy);
  const tip = Math.min(8 + mark.size * 3, length * 0.63);
  return {dx, dy, length, tip};
}

function drawText(ctx, mark) {
  ctx.translate(mark.x, mark.y);
  ctx.rotate(-mark.turns * quarterTurn);
  ctx.font = textFont(mark);
  ctx.textBaseline = 'middle';
  const step = lineHeight(mark);
  mark.text.split('\n').forEach((line, i) => ctx.fillText(line, 0, (i + 0.5) * step));
}

function arrow(ctx, mark) {
  const {dx, dy, length, tip} = arrowGeometry(mark);
  ctx.translate(mark.x, mark.y);
  ctx.rotate(Math.atan2(dy, dx));
  ctx.beginPath();
  ctx.moveTo(0, 0);
  ctx.lineTo(mark.solid ? length - tip * 0.82 : length, 0);
  ctx.stroke();
  ctx.beginPath();
  ctx.moveTo(length - tip, -tip * 0.48);
  ctx.lineTo(length, 0);
  ctx.lineTo(length - tip, tip * 0.48);
  if (mark.solid) {
    ctx.lineTo(length - tip * 0.85, 0);
    ctx.fill();
  } else {
    ctx.stroke();
  }
}

function pen(ctx, mark, start) {
  const points = mark.points;
  const first = points[Math.max(0, start - 1)];
  ctx.beginPath();
  if (points.length === 1) {
    ctx.arc(first.x, first.y, mark.size / 2, 0, 2 * Math.PI);
    ctx.fill();
    return;
  }
  ctx.moveTo(first.x, first.y);
  for (let i = start; i < points.length; i++) ctx.lineTo(points[i].x, points[i].y);
  ctx.stroke();
}

// Average premultiplied channels so transparent pixels cannot introduce
// unrelated RGB values. The block is always clipped to the exported crop.
export function average(pixels, x, y, block) {
  const endX = Math.min(pixels.width, x + block);
  const endY = Math.min(pixels.height, y + block);
  x = Math.max(0, x);
  y = Math.max(0, y);
  let r = 0, g = 0, b = 0, alpha = 0;
  for (let row = y; row < endY; row++) {
    let i = (row * pixels.width + x) * 4;
    for (let col = x; col < endX; col++, i += 4) {
      const a = pixels.data[i + 3];
      alpha += a;
      r += pixels.data[i] * a;
      g += pixels.data[i + 1] * a;
      b += pixels.data[i + 2] * a;
    }
  }
  return alpha ? [r / alpha, g / alpha, b / alpha, alpha / ((endX - x) * (endY - y))] : [0, 0, 0, 0];
}

// Process short spans on the output raster. This avoids both full-screen
// readbacks and a diagonal stroke allocating a second image-sized canvas.
export function mosaicSpan(ctx, a, b, radius, block, samples, turns = 0) {
  const {width, height} = ctx.canvas;
  // When a dimension has a partial block, rotate that block with the image.
  const phaseX = turns === 1 || turns === 2 ? (block - width % block) % block : 0;
  const phaseY = turns === 2 || turns === 3 ? (block - height % block) % block : 0;
  const start = (n, phase) => Math.max(0, Math.floor((n - radius + phase) / block) * block - phase);
  const end = (n, phase) => Math.ceil((n + radius + phase) / block) * block - phase;
  const x = start(Math.min(a.x, b.x), phaseX);
  const y = start(Math.min(a.y, b.y), phaseY);
  const x2 = Math.min(width, end(Math.max(a.x, b.x), phaseX));
  const y2 = Math.min(height, end(Math.max(a.y, b.y), phaseY));
  if (x2 <= x || y2 <= y) return;
  const pixels = ctx.getImageData(x, y, x2 - x, y2 - y);
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const length2 = dx * dx + dy * dy || 1;
  for (let row = 0; row < pixels.height; row++) {
    const v = row + y + 0.5 - a.y;
    for (let col = 0; col < pixels.width; col++) {
      const u = col + x + 0.5 - a.x;
      const along = Math.max(0, Math.min(1, (u * dx + v * dy) / length2));
      if ((u - along * dx) ** 2 + (v - along * dy) ** 2 > radius * radius) continue;
      const left = col - (col + x + phaseX) % block;
      const top = row - (row + y + phaseY) % block;
      const key = (top + y) * width + left + x;
      let color = samples.get(key);
      if (!color) {
        color = average(pixels, left, top, block);
        // Bound transient memory even for a very long stroke at 2 px blocks.
        if (samples.size >= 65536) samples.clear();
        samples.set(key, color);
      }
      pixels.data.set(color, (row * pixels.width + col) * 4);
    }
  }
  ctx.putImageData(pixels, x, y);
}

function mosaic(ctx, mark, crop, turns, start, samples) {
  let a = turnPoint(mark.points[Math.max(0, start - 1)], crop, turns);
  for (let i = start; i < mark.points.length; i++) {
    const b = turnPoint(mark.points[i], crop, turns);
    const count = Math.max(1, Math.ceil(Math.hypot(a.x - b.x, a.y - b.y) / 160));
    const dx = (b.x - a.x) / count;
    const dy = (b.y - a.y) / count;
    let p = a;
    for (let j = 1; j <= count; j++) {
      const q = j === count ? b : {x: a.x + j * dx, y: a.y + j * dy};
      mosaicSpan(ctx, p, q, mark.size / 2, mark.block, samples, turns);
      p = q;
    }
    a = b;
  }
}

function drawMark(ctx, mark, crop, turns, start = 0, samples = new Map()) {
  if (mark.tool === 'mosaic') {
    mosaic(ctx, mark, crop, turns, start, samples);
    return;
  }
  ctx.save();
  ctx.lineJoin = 'round';
  ctx.lineCap = 'round';
  ctx.lineWidth = mark.size;
  ctx.fillStyle = mark.color;
  ctx.strokeStyle = mark.color;
  if (mark.tool === 'text') drawText(ctx, mark);
  else if (mark.tool === 'arrow') arrow(ctx, mark);
  else if (mark.tool === 'pen') pen(ctx, mark, start);
  else {
    const r = between(mark, mark.end);
    if (mark.tool === 'rectangle') {
      ctx.strokeRect(r.x, r.y, r.width, r.height);
    } else {
      ctx.beginPath();
      ctx.ellipse(r.x + r.width / 2, r.y + r.height / 2, r.width / 2, r.height / 2, 0, 0, Math.PI * 2);
      ctx.stroke();
    }
  }
  ctx.restore();
}

export class RenderError extends Error {}

// Keep one source-resolution canvas. The unmarked desktop uses the frozen
// image directly until the first stroke or export. Pointer samples append
// incrementally; commits and history changes replay the ordered objects.
export class Painter {
  constructor(image, canvas) {
    this.image = image;
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d', {willReadFrequently: true});
    if (!this.ctx) throw new RenderError();
    this.invalidate();
  }

  invalidate() {
    this.revision = -1;
    this.editing = -1;
    /** @type {any} */
    this.pending = null;
    this.samples = new Map();
    this.count = 0;
  }

  /**
   * @param {any} doc
   * @param {any} [pending]
   * @param {number} [editing]
   * @param {boolean} [force]
   */
  render(doc, pending = null, editing = -1, force = false) {
    const {crop, turns, revision} = doc;
    const replaceInPlace = editing >= 0 && pending != null;
    if (force || this.revision !== revision || editing !== this.editing ||
        (this.pending && (this.pending !== pending || !pending?.points)) ||
        (replaceInPlace && this.pending !== pending)) {
      this.invalidate();
      this.paintBase(crop, turns);
      doc.marks.forEach((mark, i) => {
        if (i === editing) {
          if (replaceInPlace) drawMark(this.ctx, pending, crop, turns);
        } else {
          drawMark(this.ctx, mark, crop, turns);
        }
      });
      this.revision = revision;
      this.editing = editing;
    }
    this.pending = pending;
    if (pending && !replaceInPlace && (!pending.points || this.count < pending.points.length)) {
      drawMark(this.ctx, pending, crop, turns, this.count, this.samples);
      this.count = pending.points?.length || 0;
    }
  }

  paintBase(crop, turns) {
    const {canvas, ctx} = this;
    const bounds = rotated(crop.width, crop.height, turns);
    // Do not temporarily allocate a width × width backing store on rotation.
    if (canvas.width !== bounds.width && canvas.height !== bounds.height) canvas.width = 0;
    if (canvas.width !== bounds.width) canvas.width = bounds.width;
    if (canvas.height !== bounds.height) canvas.height = bounds.height;
    if (ctx.isContextLost?.()) throw new RenderError();
    ctx.resetTransform();
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    const origin = turnPoint({x: 0, y: 0}, crop, turns);
    ctx.translate(origin.x, origin.y);
    ctx.rotate(turns * quarterTurn);
    ctx.imageSmoothingEnabled = false;
    ctx.drawImage(this.image, crop.x, crop.y, crop.width, crop.height,
      crop.x, crop.y, crop.width, crop.height);
  }

  async encode(doc) {
    this.render(doc, null, -1, true);
    const blob = await new Promise(resolve => this.canvas.toBlob(resolve, 'image/png'));
    if (!blob || this.ctx.isContextLost?.()) throw new RenderError();
    return blob;
  }

  dispose() {
    this.invalidate();
    this.image = null;
    this.canvas.width = this.canvas.height = 0;
  }
}
