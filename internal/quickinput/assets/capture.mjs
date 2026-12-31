import {
  between, boundary, clamp, contains, desktopPointer, display, exceedsDrag, hitHandle, mapRect, move, pan, pixel,
  resize, sourcePoint, turnPoint, viewport, windowAt, zoom,
} from './capture-geometry.mjs';
import {
  addSample, CapacityError, colors, EditDocument, isEditableMark, isEditableTool, sameMark, tools, validGesture,
} from './capture-document.mjs';
import {lineHeight, RenderError} from './capture-render.mjs';
import {
  hitEditableMark, hitMarkHandle, MARK_DRAG_DEADZONE_PX, markHandleCursor, markOverlay, moveMark, resizeMark,
} from './capture-marks.mjs';
import {Overlay} from './capture-overlay.mjs';
import {Toolbar} from './capture-toolbar.mjs';
import {Recorder, recordBounds} from './capture-record.mjs';

const mouse = event => ({x: event.clientX, y: event.clientY});
const actionKeys = {c: 'copy', s: 'save', t: 'pin', z: 'undo'};
const offsets = {ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowDown: [0, 1], ArrowUp: [0, -1]};

export async function mountEditor(options) {
  const root = document.getElementById('editor');
  const editor = new Editor(root, options);
  return {dispose: () => editor.dispose(), appearance: () => editor.appearance(),
    record: message => editor.recorder?.receive(message)};
}

class Editor {
  constructor(root, {image, mode, x = 0, y = 0, monitors = [], windows = [], cursor, label, output, cancel, record}) {
    this.controller = new AbortController();
    this.edit = mode === 'edit';
    this.output = output;
    this.cancel = cancel;
    this.record = record;
    this.doc = new EditDocument(image.naturalWidth ?? image.width, image.naturalHeight ?? image.height, this.edit);
    this.overlay = new Overlay(root, image, this.edit, {x, y}, monitors);
    this.windows = this.edit ? [] : windows;
    this.bar = new Toolbar(root, mode, label, (key, value) => this.action(key, value), this.controller.signal);
    this.busy = false;
    this.gesture = null;
    this.text = null;
    this.selectedMarkIndex = -1;
    this.error = null;
    this.clip = null;
    this.frame = 0;
    /** @type {Recorder | null} */
    this.recorder = null;
    this.fit();
    this.pointer = !this.edit && cursor ? display(this.v, {x: cursor.x + 0.5, y: cursor.y + 0.5}) : null;
    this.listen();
    this.refresh();
    this.overlay.surface.focus({preventScroll: true});
  }

  get source() { return this.edit ? this.doc.crop : this.doc.frame; }

  get selection() {
    if (this.recorder?.opened) {
      const crop = this.gesture?.rect || this.doc.crop;
      return recordBounds(crop, this.overlay.monitors) || crop;
    }
    if (this.gesture?.rect) return this.gesture.rect;
    if (this.clip) return this.clip;
    return this.edit ? this.v.bounds : this.doc.crop;
  }

  get rect() {
    return this.selection && mapRect(this.selection, p => display(this.v, p));
  }

  get ready() { return !this.controller.signal.aborted && !this.busy && !this.recorder?.active; }

  fit() {
    this.v = viewport(this.source, this.doc.turns, window.innerWidth, window.innerHeight, this.edit);
    this.overlay.layout(this.v);
  }

  listen() {
    const {surface, writing, input} = this.overlay;
    const on = (node, name, handler, options) =>
      node.addEventListener(name, handler, {signal: this.controller.signal, ...options});
    if (!this.edit) {
      const rightPress = e => {
        if (e.button !== 2 || !(e.buttons & 2) || e.pointerType !== 'mouse') return;
        e.preventDefault();
        if (this.ready && !this.composing) this.escape();
      };
      on(window, 'pointerdown', rightPress);
      // Pressing another button during a left drag produces pointermove.
      on(window, 'pointermove', rightPress);
    }
    on(surface, 'pointerdown', e => this.start(e));
    on(surface, 'pointerleave', () => {
      if (!this.gesture) {
        this.pointer = null;
        this.previewWindow();
        this.cursor();
      }
    });
    on(writing, 'pointerdown', e => {
      if (e.target === writing) this.start(e, 'textMove');
    });
    on(this.bar.grip, 'pointerdown', e => this.start(e, 'dock'));
    on(this.bar.styles, 'mousedown', e => {
      // Mouse changes inside the style palette keep the IME and caret alive.
      if (this.text && e.target.closest('button')) e.preventDefault();
    });
    on(input, 'compositionstart', () => { this.composing = true; });
    on(input, 'compositionend', () => { this.composing = false; });
    on(input, 'input', () => this.positionText());
    on(window, 'focusout', e => {
      if (e.target !== input && !this.bar.styles.contains(e.target)) return;
      if (!this.text || this.gesture || this.bar.styles.contains(e.relatedTarget) || e.relatedTarget === input) return;
      this.commitText();
      this.refresh();
    });
    on(window, 'pointermove', e => this.track(e));
    on(window, 'pointerup', e => this.finish(e));
    on(window, 'lostpointercapture', e => {
      if (this.gesture?.id === e.pointerId) this.abortGesture();
    });
    on(window, 'pointercancel', e => {
      if (this.gesture?.id === e.pointerId) this.abortGesture();
    });
    on(window, 'blur', () => {
      if (this.gesture) this.abortGesture();
    });
    on(window, 'keydown', e => this.keyboard(e), {capture: true});
    on(window, 'wheel', e => this.wheel(e), {passive: false});
    on(window, 'contextmenu', e => e.preventDefault());
    on(window, 'dragstart', e => e.preventDefault());
    on(window, 'resize', () => {
      if (this.recorder?.active) return;
      if (this.gesture) this.abortGesture();
      this.fit();
      this.refresh();
    });
    on(surface, 'dblclick', e => {
      if (!this.ready || this.gesture || !this.canSelectMarks()) return;
      const p = mouse(e);
      if (!this.rect || !contains(this.rect, p)) return;
      const index = hitEditableMark(this.doc.marks, p, this.markSpace());
      if (index >= 0 && this.doc.marks[index].tool === 'text') {
        this.selectedMarkIndex = -1;
        this.beginText(this.point(p), index);
      }
    });
  }

  appearance() {
    this.bar.appearance();
    this.recorder?.appearance();
    this.refresh();
  }

  point(p) {
    const q = pixel(this.v, p);
    return sourcePoint({x: q.x + 0.5, y: q.y + 0.5}, this.source, this.doc.turns);
  }

  pointerAt(p) {
    return this.doc.crop ? p : desktopPointer(this.v, p, window.devicePixelRatio);
  }

  positionText() {
    this.overlay.text(this.v, this.source, this.doc.turns, this.text?.mark);
  }

  markSpace() {
    return {v: this.v, source: this.source || this.doc.frame, turns: this.doc.turns, ctx: this.overlay.painter.ctx};
  }

  canSelectMarks() {
    return Boolean(this.doc.crop && !this.clip && !this.text && !this.recorder?.opened &&
      (!this.doc.tool || isEditableTool(this.doc.tool)));
  }

  selectedMark() {
    const mark = this.selectedMarkIndex >= 0 ? this.doc.marks[this.selectedMarkIndex] : null;
    return isEditableMark(mark) ? mark : null;
  }

  activeMarkOverlay() {
    if (this.busy || !this.canSelectMarks()) return null;
    const mark = this.gesture?.type === 'markMove' || this.gesture?.type === 'markResize'
      ? this.gesture.mark : this.selectedMark();
    return mark ? markOverlay(mark, this.markSpace()) : null;
  }

  startMarkGesture(p) {
    if (!this.canSelectMarks()) return null;
    const space = this.markSpace();
    const active = this.selectedMark();
    if (active) {
      const handle = hitMarkHandle(active, p, space);
      if (handle) {
        return {type: 'markResize', index: this.selectedMarkIndex, handle, base: active, mark: active};
      }
    }
    if (this.handleAt(p)) return null;
    if (this.rect && contains(this.rect, p)) {
      const index = hitEditableMark(this.doc.marks, p, space);
      if (index >= 0) {
        this.selectedMarkIndex = index;
        const base = this.doc.marks[index];
        return {type: 'markMove', index, base, mark: base, moved: false};
      }
    }
    return null;
  }

  deleteSelectedMark() {
    if (!this.selectedMark()) return;
    try {
      this.doc.replace(undefined, this.selectedMarkIndex);
      this.selectedMarkIndex = -1;
    } catch (e) {
      this.report(e);
    }
    this.refresh();
  }

  syncSelectionAfterHistory(step, previousMark) {
    if (!step) return;
    if (step.field === 'marks' && typeof step.index === 'number' && isEditableMark(step.value)) {
      const wasSelected = previousMark != null && (previousMark === step.before || previousMark === step.after);
      const isTransformOrRestore = (step.before != null && step.after != null) ||
        (step.value === step.before && step.after == null);
      if (wasSelected || isTransformOrRestore) {
        this.selectedMarkIndex = step.index;
        return;
      }
    }
    const index = previousMark ? this.doc.marks.indexOf(previousMark) : -1;
    this.selectedMarkIndex = isEditableMark(this.doc.marks[index]) ? index : -1;
  }

  beginText(p, index) {
    const {doc, overlay} = this;
    this.selectedMarkIndex = -1;
    doc.tool = 'text';
    const original = doc.marks[index];
    const mark = original ? {...original} : {
      tool: 'text', ...doc.style, turns: doc.turns, text: '',
    };
    if (original) {
      const {size, bold, color} = original;
      doc.styles.text = {size, bold, color};
    } else {
      const bounds = this.selection;
      const q = turnPoint(p, this.source, doc.turns);
      Object.assign(mark, sourcePoint({
        x: clamp(Math.floor(q.x), bounds.x, bounds.x + bounds.width - mark.size),
        y: clamp(Math.floor(q.y), bounds.y, bounds.y + bounds.height - lineHeight(mark)),
      }, this.source, doc.turns));
    }
    this.text = {index, mark};
    overlay.input.value = mark.text;
    this.refresh();
    overlay.input.focus({preventScroll: true});
    overlay.input.setSelectionRange(mark.text.length, mark.text.length);
  }

  closeText() {
    this.text = null;
    this.composing = false;
    this.overlay.input.value = '';
    this.overlay.writing.hidden = true;
  }

  commitText() {
    if (!this.text) return true;
    const {index, mark} = this.text;
    const text = this.overlay.input.value.replaceAll('\t', '    ');
    try {
      this.doc.replace(text.trim() ? {...mark, text} : undefined, index);
      this.closeText();
      return true;
    } catch (e) {
      this.report(e);
      return false;
    }
  }

  handleAt(p) {
    if (!this.rect || (this.edit && !this.clip)) return null;
    return hitHandle(this.rect, p);
  }

  cursor() {
    const {doc, pointer, gesture, overlay} = this;
    const active = this.selectedMark();
    const selectable = this.canSelectMarks();
    const markHandle = !gesture && pointer && active && selectable
      ? hitMarkHandle(active, pointer, this.markSpace()) : null;
    const cropHandle = !markHandle && pointer && this.handleAt(pointer);
    const inside = pointer && this.rect && contains(this.rect, pointer);
    const hitMark = !gesture && !markHandle && !cropHandle && inside && selectable &&
      hitEditableMark(doc.marks, pointer, this.markSpace()) >= 0;
    let cursor = 'crosshair';
    if (gesture?.type === 'markResize') cursor = markHandleCursor(gesture.handle, true);
    else if (gesture?.type === 'markMove') cursor = 'move';
    else if (markHandle) cursor = markHandleCursor(markHandle, false);
    else if (cropHandle) cursor = cropHandle + '-resize';
    else if (hitMark) cursor = 'move';
    else if (inside && !doc.tool) cursor = this.edit && !this.clip ? 'grab' : 'move';
    else if (inside && doc.tool === 'text') cursor = 'text';
    if (gesture?.type === 'pan') cursor = 'grabbing';
    if (this.busy) cursor = 'progress';
    overlay.surface.style.cursor = cursor;
    const lens = !this.edit && (!doc.crop || Boolean(cropHandle) ||
      ['select', 'resize', 'move'].includes(gesture?.type));
    const brush = inside && !cropHandle && !markHandle && !hitMark &&
      ['mosaic', 'pen'].includes(doc.tool) && doc.style.size;
    overlay.cursor(this.v, pointer, lens, brush);
  }

  // Preview is only a mask. In particular it must not become a handle,
  // a movable selection, an undo step or an exportable crop.
  previewWindow(force = false) {
    if (this.doc.crop) return;
    const hit = this.gesture ? this.gesture.window : this.selectionAt(this.pointer).target;
    if (!force && this.preview === hit) return;
    this.preview = hit;
    const rect = hit && mapRect(hit, p => display(this.v, p));
    this.overlay.selection(hit, rect, {active: true, preview: true});
  }

  selectionAt(pointer) {
    const monitor = pointer && this.overlay.monitors.find(m => contains(m, pointer));
    const target = monitor && windowAt(this.windows, this.v, pointer, monitor.source);
    return {monitor, target};
  }

  refresh() {
    if (this.recorder?.active) return;
    const {overlay, doc, bar, gesture} = this;
    const transforming = gesture?.type === 'markResize' || (gesture?.type === 'markMove' && gesture.moved);
    const dragging = ['move', 'resize', 'select', 'pan', 'paint', 'textMove'].includes(gesture?.type) || transforming;
    if (!doc.crop && (!gesture || gesture.window)) this.previewWindow(true);
    else overlay.selection(this.selection, this.rect, {active: !this.edit || this.clip, dragging});
    overlay.markSelection(this.activeMarkOverlay(), {dragging});
    this.positionText();
    try {
      const draft = gesture?.type === 'paint' || transforming ? gesture.mark : null;
      const editing = this.text?.index ?? (transforming ? gesture.index : -1);
      if (this.recorder?.opened) overlay.canvas.hidden = true; // The recording captures the live desktop.
      else overlay.draw(doc, this.v, this.rect, draft, editing);
    } catch (e) {
      this.report(e);
    }
    bar.dock.hidden = !doc.crop || dragging;
    if (!bar.dock.hidden) {
      bar.update(doc, !!this.clip, this.busy, this.error, this.v.sx);
      if (this.recorder?.opened) this.recorder.options(doc.crop, overlay.monitors);
      bar.place(this.rect, overlay.monitors, gesture?.type === 'dock' ? this.pointer : null);
    }
    this.cursor();
  }

  report(e) {
    if (e instanceof CapacityError) this.error = {messageKey: 'quickinput.capture.editor.limit'};
    else if (e instanceof RenderError) this.error = {messageKey: 'quickinput.capture.editor.fail'};
    else this.error = e;
  }

  start(event, type) {
    if (!this.ready || this.gesture || event.button !== 0 || !event.isPrimary) return;
    const p = mouse(event);
    event.preventDefault();
    this.error = null;
    if (!type) {
      if (this.bar.menu) {
        this.bar.menu = false;
        this.refresh();
        return;
      }
      if (!this.commitText()) return this.refresh();
      this.overlay.surface.focus({preventScroll: true});
    }
    const {doc, v, bar} = this;
    const pointer = this.pointerAt(p);
    const gesture = {id: event.pointerId, target: event.currentTarget, start: p, type};
    if (type === 'dock') {
      const pos = bar.dock.getBoundingClientRect();
      gesture.pos = {x: pos.x, y: pos.y};
      gesture.manual = bar.manual;
    } else if (type === 'textMove') {
      if (!this.text) return;
      gesture.pos = {...this.text.mark};
    } else if (!doc.crop) {
      const {monitor, target} = this.selectionAt(pointer);
      if (!monitor) return;
      gesture.type = 'select';
      if (!event.shiftKey) {
        gesture.window = target;
        gesture.monitor = monitor;
      }
    } else {
      const markGesture = this.startMarkGesture(p);
      if (markGesture) {
        Object.assign(gesture, markGesture);
      } else {
        this.selectedMarkIndex = -1;
        if (this.handleAt(p)) {
          gesture.type = 'resize';
          gesture.handle = this.handleAt(p);
          gesture.base = this.selection;
        } else if (this.clip && (this.clip === v.bounds || !contains(this.rect, p))) {
          gesture.type = 'select';
        } else if (contains(this.rect, p) && doc.tool) {
          const source = this.point(p);
          if (doc.tool === 'text') return this.beginText(source, undefined);
          gesture.type = 'paint';
          gesture.mark = {tool: doc.tool, ...source, end: source, ...doc.style};
          if (['pen', 'mosaic'].includes(doc.tool)) gesture.mark.points = [source];
        } else if (this.edit && !this.clip) {
          gesture.type = 'pan';
          gesture.view = v;
        } else if (contains(this.rect, p)) {
          gesture.type = 'move';
          gesture.base = this.selection;
        } else {
          this.refresh();
          return;
        }
      }
    }
    gesture.target.setPointerCapture(gesture.id);
    this.gesture = gesture;
    this.pointer = pointer;
    this.refresh();
  }

  track(event) {
    if (!this.ready) return;
    const g = this.gesture;
    if (g && g.id !== event.pointerId) return;
    if (!g && event.target !== this.overlay.surface) return;
    const p = mouse(event);
    this.pointer = this.pointerAt(p);
    if (g) {
      try {
        this.advance(event, p);
      } catch (e) {
        this.report(e);
        this.abortGesture();
        return;
      }
    }
    if (!this.frame) {
      this.frame = requestAnimationFrame(() => {
        this.frame = 0;
        if (this.gesture) this.refresh();
        else {
          this.previewWindow();
          this.cursor();
        }
      });
    }
  }

  advance(event, pointer) {
    const {gesture: g, v, bar} = this;
    if (!g) return;
    const x = pointer.x - g.start.x;
    const y = pointer.y - g.start.y;
    const dx = Math.round(x / v.sx);
    const dy = Math.round(y / v.sy);
    switch (g.type) {
      case 'select':
        if (g.window) {
          // A fast out-and-back can arrive as a single coalesced move.
          if (!exceedsDrag(v, g.start, pointer, g.monitor) &&
              !event.getCoalescedEvents?.().some(e => exceedsDrag(v, g.start, mouse(e), g.monitor))) break;
          g.window = null;
        }
        g.rect = between(boundary(v, g.start), boundary(v, pointer));
        break;
      case 'move':
        g.rect = move(g.base, dx, dy, v.bounds);
        break;
      case 'resize':
        g.rect = resize(g.base, g.handle, dx, dy, v.bounds);
        break;
      case 'pan':
        this.v = pan(g.view, x, y, window.innerWidth, window.innerHeight);
        break;
      case 'dock':
        bar.manual = {x: g.pos.x + x, y: g.pos.y + y};
        break;
      case 'textMove':
        if (this.text) this.text.mark = moveMark(g.pos, {x, y}, this.markSpace());
        break;
      case 'markMove':
        if (!g.moved && Math.hypot(x, y) < MARK_DRAG_DEADZONE_PX) break;
        g.moved = true;
        g.mark = moveMark(g.base, {x, y}, this.markSpace());
        break;
      case 'markResize':
        g.mark = resizeMark(g.base, g.handle, {x, y}, this.markSpace());
        break;
      case 'paint':
        if (g.mark.points) {
          for (const e of event.getCoalescedEvents?.() || []) addSample(g.mark, this.point(mouse(e)));
          addSample(g.mark, this.point(pointer));
        } else {
          g.mark.end = this.point(pointer);
        }
    }
  }

  finish(event) {
    if (!this.gesture || this.gesture.id !== event.pointerId) return;
    this.track(event);
    const g = this.gesture;
    if (!g) return;
    this.gesture = null;
    try {
      const rect = g.window || g.rect;
      if (rect?.width && rect.height) {
        if (this.clip) this.clip = rect;
        else this.doc.select(rect);
      }
      if (g.type === 'markMove' || g.type === 'markResize') {
        if (g.mark && !sameMark(g.base, g.mark)) this.doc.replace(g.mark, g.index);
      } else if (g.mark && validGesture(g.mark)) {
        this.doc.replace(g.mark);
      }
    } catch (e) {
      this.report(e);
    }
    if (g.type === 'dock') this.pointer = null;
    this.refresh();
  }

  abortGesture() {
    const g = this.gesture;
    if (!g) return;
    this.gesture = null;
    if (g.type === 'textMove' && this.text) this.text.mark = g.pos;
    if (g.type === 'pan') this.v = g.view;
    if (g.type === 'dock') this.bar.manual = g.manual;
    if (g.target.hasPointerCapture(g.id)) g.target.releasePointerCapture(g.id);
    this.refresh();
  }

  escape() {
    if (this.gesture) return this.abortGesture();
    if (this.recorder?.opened) return this.recorder.back();
    if (this.bar.menu) this.bar.menu = false;
    else if (this.text) this.closeText();
    else if (this.clip) this.clip = null;
    else if (this.selectedMarkIndex >= 0) this.selectedMarkIndex = -1;
    else return this.cancel();
    this.overlay.surface.focus({preventScroll: true});
    this.refresh();
  }

  style(action, value) {
    const {doc, bar} = this;
    if (action === 'dismiss') bar.tip.hidden = true;
    else if (!doc.tool) return false;
    else if (Object.hasOwn(colors, action)) doc.style.color = colors[action];
    else if (action === 'size' || action === 'block') doc.style[action] = value;
    else if (action === 'bold') doc.style.bold = !doc.style.bold;
    else if (['solid', 'open'].includes(action)) doc.style.solid = action === 'solid';
    else return false;
    if (this.text) Object.assign(this.text.mark, doc.styles.text);
    return true;
  }

  action(key, value) {
    const {doc, bar} = this;
    if (!this.ready || this.gesture || this.composing) return;
    this.error = null;
    if (this.style(key, value) || !this.commitText()) return this.refresh();
    bar.menu = key === 'more' && !bar.menu;
    if (key === 'cancel') return this.cancel();
    if (key === 'record' && !this.edit && doc.crop) {
      if (!this.record) {
        this.error = {messageKey: 'quickinput.record.error.unavailable'};
        return this.refresh();
      }
      this.selectedMarkIndex = -1;
      doc.tool = '';
      this.recorder ??= new Recorder(this, this.controller.signal);
      return this.recorder.open();
    }
    if (this.clip) {
      if (key === 'confirm') {
        doc.select(mapRect(this.clip, p => sourcePoint(p, this.source, doc.turns)));
        this.fit();
      }
      if (key === 'confirm' || key === 'discard') this.clip = null;
    } else if (tools.includes(key)) {
      this.selectedMarkIndex = -1;
      doc.tool = doc.tool === key ? '' : key;
    } else if (key === 'crop') {
      this.selectedMarkIndex = -1;
      doc.tool = '';
      this.fit();
      this.clip = this.v.bounds;
    } else if (key === 'rotate') {
      doc.rotate();
      this.fit();
    } else if (key === 'fit') {
      this.fit();
    } else if (key === 'undo' || key === 'redo') {
      const {crop, turns} = doc;
      const previousMark = this.selectedMark();
      const step = doc[key]();
      this.syncSelectionAfterHistory(step, previousMark);
      if (this.edit && (crop !== doc.crop || turns !== doc.turns)) this.fit();
    } else if (['done', 'forward', 'copy', 'pin', 'append', 'choose', 'save'].includes(key)) {
      const action = {done: 'copy', forward: 'choose'}[key] || key;
      return this.submit(action);
    }
    this.refresh();
    if (bar.menu) bar.options.querySelector('button').focus();
  }

  async submit(action) {
    const {doc} = this;
    if (!doc.crop || !this.ready) return;
    this.busy = true;
    this.refresh();
    try {
      await document.fonts.ready;
      if (this.controller.signal.aborted) return;
      const blob = await this.overlay.painter.encode(doc);
      if (this.controller.signal.aborted) return;
      const {x, y} = doc.crop;
      await this.output(action, blob, {x, y});
    } catch (e) {
      if (this.controller.signal.aborted) return;
      this.busy = false;
      if (e?.name !== 'AbortError') this.report(e);
      this.refresh();
      this.overlay.surface.focus({preventScroll: true});
    }
  }

  zoom(factor, at) {
    if (!this.edit || this.clip) return;
    this.v = zoom(this.v, at || {x: window.innerWidth / 2, y: window.innerHeight / 2},
      this.v.sx * factor, window.innerWidth, window.innerHeight);
    this.refresh();
  }

  wheel(event) {
    if (this.recorder?.opened) return;
    if (event.target.closest('textarea, #target, #feedback') || !event.deltaY) return;
    if (event.target.closest('#dock') && this.bar.dock.scrollHeight > this.bar.dock.clientHeight) return;
    event.preventDefault();
    if (!this.ready || this.gesture || this.clip || this.bar.menu || this.composing) return;
    const step = -Math.sign(event.deltaY);
    if (this.doc.tool) {
      this.doc.adjust(step);
      if (this.text) this.text.mark.size = this.doc.style.size;
      this.refresh();
    } else if (!event.target.closest('#dock')) this.zoom(step > 0 ? 1.15 : 1 / 1.15, mouse(event));
  }

  keyboard(event) {
    const {key, target, ctrlKey, shiftKey} = event;
    if (event.isComposing || event.keyCode === 229 || this.composing) return;
    if (event.altKey || event.metaKey) return;
    if (this.recorder?.opened && !this.gesture) return this.recorder.keyboard(event);
    if (!this.ready) {
      event.preventDefault();
      return;
    }
    if (key === 'Escape') {
      event.preventDefault();
      if (!event.repeat) this.escape();
      return;
    }
    if (target === this.overlay.input) return;
    if (this.gesture) return event.preventDefault();
    if (this.bar.navigate(event)) return event.preventDefault();
    if (target.matches?.('button') && ['Enter', ' '].includes(key)) return;
    const action = ctrlKey && actionKeys[key.toLowerCase()];
    if (action) {
      event.preventDefault();
      if (!this.clip && !event.repeat) this.action(action === 'undo' && shiftKey ? 'redo' : action);
      return;
    }
    if (ctrlKey || this.bar.menu) return;
    if (key === 'Enter') {
      event.preventDefault();
      if (!event.repeat) this.action(this.clip ? 'confirm' : this.bar.primary);
    } else if ((key === 'Delete' || key === 'Backspace') && !target.closest?.('input, textarea, select') &&
        !this.clip && !this.recorder?.opened && this.selectedMark()) {
      event.preventDefault();
      if (!event.repeat) this.deleteSelectedMark();
    } else if (target === this.overlay.surface && !this.doc.tool && this.selection && offsets[key]) {
      event.preventDefault();
      const [x, y] = offsets[key];
      const rect = move(this.selection, x, y, this.v.bounds);
      if (this.clip) this.clip = rect;
      else if (!this.edit) this.doc.select(rect);
      else this.v = pan(this.v, -x * 12, -y * 12, window.innerWidth, window.innerHeight);
      this.refresh();
    } else if (this.edit && !this.clip && ['+', '=', '-', '0'].includes(key)) {
      event.preventDefault();
      if (key === '0') this.action('fit');
      else this.zoom(key === '-' ? 1 / 1.15 : 1.15);
    }
  }

  dispose() {
    this.controller.abort();
    this.recorder?.dispose();
    cancelAnimationFrame(this.frame);
    this.overlay.dispose();
    this.bar.dock.hidden = true;
    this.doc = /** @type {any} */ (null);
    this.text = this.gesture = null;
    this.selectedMarkIndex = -1;
  }
}
