import {clamp, sameRect} from './capture-geometry.mjs';

export const colors = {
  red: '#ff4141', yellow: '#ffce23', green: '#16cb75', blue: '#238bff',
  purple: '#904dff', pink: '#ff5aa7', black: '#000000', white: '#ffffff',
};
export const tools = ['rectangle', 'ellipse', 'arrow', 'pen', 'mosaic', 'text'];

const defaults = {
  rectangle: {size: 2}, ellipse: {size: 2}, arrow: {size: 2, solid: false},
  pen: {size: 2}, mosaic: {size: 24, block: 8}, text: {size: 16, bold: false},
};
export const ranges = {
  line: [1, 64], text: [8, 128], diameter: [4, 128], block: [2, 64],
};

export function sizeKey(tool) {
  if (tool === 'mosaic') return 'diameter';
  return tool === 'text' ? 'text' : 'line';
}

export function addSample(mark, p) {
  const last = mark.points.at(-1);
  if (last?.x === p.x && last.y === p.y) return;
  if (mark.points.length >= 131072) throw new CapacityError();
  mark.points.push(p);
}

export function validGesture(mark) {
  if (mark.points) return mark.points.length > 0;
  const dx = Math.abs(mark.end.x - mark.x);
  const dy = Math.abs(mark.end.y - mark.y);
  return mark.tool === 'arrow' ? Math.hypot(dx, dy) >= 3 : dx >= 2 && dy >= 2;
}

export class CapacityError extends Error {}

// Conservative estimates include array slots and the object headers of
// coordinates. No snapshots of the image, canvas or object list enter history.
function bytes(mark) {
  if (!mark) return 0;
  return 384 + (mark.points?.length || 0) * 64 + (mark.text?.length || 0) * 2;
}

export class EditDocument {
  constructor(width, height, edit, limits = {}) {
    this.limits = {steps: 200, history: 16 * 1024 * 1024, document: 32 * 1024 * 1024, ...limits};
    this.frame = {x: 0, y: 0, width, height};
    this.crop = edit ? this.frame : null;
    this.turns = 0;
    this.marks = [];
    this.tool = '';
    this.styles = Object.fromEntries(tools.map(key => [key, {color: colors.red, ...defaults[key]}]));
    this.history = [];
    this.cursor = 0;
    this.revision = 0;
    this.historyBytes = 0;
    this.markBytes = 0;
  }

  get canUndo() { return this.cursor > 0; }
  get canRedo() { return this.cursor < this.history.length; }
  get style() { return this.styles[this.tool]; }

  adjust(amount) {
    const [min, max] = ranges[sizeKey(this.tool)];
    this.style.size = clamp(this.style.size + amount, min, max);
  }

  select(rect) {
    if (!rect.width || !rect.height) return;
    if (!this.crop) {
      this.crop = rect;
      this.revision++;
    } else if (!sameRect(this.crop, rect)) {
      this.#record({field: 'crop', before: this.crop, after: rect});
    }
  }

  rotate() {
    this.#record({field: 'turns', before: this.turns, after: (this.turns + 1) % 4});
  }

  // Insertion, deleting empty text and replacing a text object all preserve
  // paint order. Dragging a text frame shares the original string.
  replace(mark, index = this.marks.length) {
    const before = this.marks[index];
    if (before === mark) return;
    if (mark?.tool === 'text' && before && Object.keys(mark).every(k => mark[k] === before[k])) return;
    const delta = bytes(mark) - bytes(before);
    if (this.markBytes + delta > this.limits.document) throw new CapacityError();
    this.#record({field: 'marks', index, before, after: mark, delta});
  }

  #record(change) {
    const size = 192 + (change.field === 'marks' ? bytes(change.before) + bytes(change.after) : 0);
    if (size > this.limits.history) throw new CapacityError();
    for (const step of this.history.splice(this.cursor)) this.historyBytes -= step.size;
    this.history.push({...change, size});
    this.historyBytes += size;
    this.#apply(change, true);
    this.cursor++;
    while (this.historyBytes > this.limits.history || this.history.length > this.limits.steps) {
      this.historyBytes -= this.history.shift().size;
      this.cursor--;
    }
  }

  #apply(step, forward) {
    const value = forward ? step.after : step.before;
    if (step.field === 'marks') {
      const remove = forward ? step.before : step.after;
      this.marks.splice(step.index, remove ? 1 : 0, ...(value ? [value] : []));
      this.markBytes += forward ? step.delta : -step.delta;
    } else {
      this[step.field] = value;
    }
    this.revision++;
  }

  undo() {
    if (this.canUndo) this.#apply(this.history[--this.cursor], false);
  }

  redo() {
    if (this.canRedo) this.#apply(this.history[this.cursor++], true);
  }
}
