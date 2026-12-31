import {clamp, sameRect} from './capture-geometry.mjs';

export const colors = {
  red: '#ff4141', yellow: '#ffce23', green: '#16cb75', blue: '#238bff',
  purple: '#904dff', pink: '#ff5aa7', black: '#000000', white: '#ffffff',
};
export const tools = ['rectangle', 'ellipse', 'arrow', 'pen', 'mosaic', 'text'];
export const editableTools = new Set(['rectangle', 'ellipse', 'arrow', 'text']);
export const MIN_SHAPE_SIZE = 2;
export const MIN_ARROW_LENGTH = 3;

/** @param {string | undefined | null} tool */
export function isEditableTool(tool) {
  return Boolean(tool && editableTools.has(tool));
}

/** @param {any} mark */
export function isEditableMark(mark) {
  return isEditableTool(mark?.tool);
}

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
  return mark.tool === 'arrow'
    ? Math.hypot(dx, dy) >= MIN_ARROW_LENGTH
    : dx >= MIN_SHAPE_SIZE && dy >= MIN_SHAPE_SIZE;
}

/**
 * Structural equality across all mark types so no-op selection clicks or
 * drags returning to the original geometry never pollute undo/redo history.
 * @param {any} a
 * @param {any} b
 */
export function sameMark(a, b) {
  if (a === b) return true;
  if (!a || !b || a.tool !== b.tool) return false;
  if (a.x !== b.x || a.y !== b.y || a.size !== b.size || a.color !== b.color) return false;
  if (a.end || b.end) {
    if (!a.end || !b.end || a.end.x !== b.end.x || a.end.y !== b.end.y) return false;
  }
  if (a.solid !== b.solid || a.bold !== b.bold || a.turns !== b.turns || a.text !== b.text || a.block !== b.block) {
    return false;
  }
  if (a.points || b.points) {
    if (!a.points || !b.points || a.points.length !== b.points.length) return false;
    for (let i = 0; i < a.points.length; i++) {
      if (a.points[i].x !== b.points[i].x || a.points[i].y !== b.points[i].y) return false;
    }
  }
  return true;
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

  // Insertion, deletion and in-place replacement all preserve paint order.
  replace(mark, index = this.marks.length) {
    const before = this.marks[index];
    if (sameMark(before, mark)) return;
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

  /** @returns {{field: string, index?: number, before: any, after: any, value: any} | null} */
  undo() {
    if (!this.canUndo) return null;
    const step = this.history[--this.cursor];
    this.#apply(step, false);
    return {field: step.field, index: step.index, before: step.before, after: step.after, value: step.before};
  }

  /** @returns {{field: string, index?: number, before: any, after: any, value: any} | null} */
  redo() {
    if (!this.canRedo) return null;
    const step = this.history[this.cursor++];
    this.#apply(step, true);
    return {field: step.field, index: step.index, before: step.before, after: step.after, value: step.after};
  }
}
