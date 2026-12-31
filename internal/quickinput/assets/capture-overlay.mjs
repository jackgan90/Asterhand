import {t} from './i18n.mjs';
import {bottom, clamp, contains, display, handles, mapRect, nearest, pixel, right, turnPoint} from './capture-geometry.mjs';
import {Painter, lineHeight, textFont, textSize} from './capture-render.mjs';

function place(node, p) {
  node.style.left = p.x + 'px';
  node.style.top = p.y + 'px';
  if (p.width != null) {
    node.style.width = p.width + 'px';
    node.style.height = p.height + 'px';
  }
}

function beside(node, monitor, p, dx, dy) {
  const {width, height} = node.getBoundingClientRect();
  const x = p.x + dx + width > right(monitor) ? p.x - dx - width : p.x + dx;
  const y = p.y + dy + height > bottom(monitor) ? p.y - dy - height : p.y + dy;
  place(node, {
    x: clamp(x, monitor.x, right(monitor) - width),
    y: clamp(y, monitor.y, bottom(monitor) - height),
  });
}

export function colorHex(data) {
  return '#' + Array.from(data.slice(0, 3), n => n.toString(16).padStart(2, '0')).join('').toUpperCase();
}

export class Overlay {
  constructor(root, image, edit, origin, monitors) {
    const get = id => root.querySelector('#' + id);
    this.surface = get('surface');
    this.surface.classList.toggle('edit', edit);
    this.image = image;
    this.origin = origin;
    this.edit = edit;
    this.displays = monitors;
    if (!edit) {
      if (image instanceof HTMLImageElement) {
        image.draggable = false;
        image.alt = '';
      }
      this.surface.prepend(image);
    }
    this.canvas = get('drawing');
    this.painter = new Painter(image, this.canvas);
    this.frame = get('frame');
    this.handles = get('handles');
    this.dots = Array.from({length: 8}, () => document.createElement('i'));
    this.handles.replaceChildren(...this.dots);
    this.markSelectionRoot = get('mark-selection');
    this.markBox = get('mark-box');
    this.markHandlesRoot = get('mark-handles');
    this.markDots = Array.from({length: 8}, () => document.createElement('i'));
    this.markHandlesRoot.replaceChildren(...this.markDots);
    this.dimensions = get('dimensions');
    this.lens = get('lens');
    this.sample = get('sample').getContext('2d', {willReadFrequently: true});
    this.readout = get('readout');
    this.brush = get('brush');
    this.writing = get('writing');
    this.input = this.writing.querySelector('textarea');
  }

  layout(v) {
    const full = {x: 0, y: 0, width: window.innerWidth, height: window.innerHeight};
    this.monitors = !this.edit && this.displays?.length ? this.displays.map(m => {
      const source = {x: m.x - this.origin.x, y: m.y - this.origin.y, width: m.width, height: m.height};
      return {
        ...display(v, source), width: m.width * v.sx, height: m.height * v.sy,
        source, dpi: m.dpi, dragX: m.dragX, dragY: m.dragY,
      };
    }) : [full];
    if (!this.edit) place(this.image, full);
  }

  draw(doc, v, rect, draft, editing) {
    const show = this.edit || doc.marks.length > 0 || draft;
    this.canvas.hidden = !show;
    if (!show) return;
    const full = this.edit ? v.bounds : doc.crop;
    const target = mapRect(full, p => display(v, p));
    place(this.canvas, target);
    // Interactive resizing only clips the existing composite. Replay once
    // after the gesture so newly exposed marks and mosaic samples are exact.
    const clip = [
      rect.y - target.y, right(target) - right(rect),
      bottom(target) - bottom(rect), rect.x - target.x,
    ].map(n => Math.max(0, n) + 'px');
    this.canvas.style.clipPath = this.edit ? 'none' : 'inset(' + clip.join(' ') + ')';
    this.painter.render(doc, draft, editing);
  }

  selection(region, rect, {active, dragging = false, preview = false}) {
    this.frame.hidden = !active;
    this.frame.classList.toggle('empty', !region);
    this.frame.classList.toggle('preview', preview && !!region);
    this.dimensions.hidden = !active || !region;
    this.handles.hidden = !active || !region || dragging || preview;
    if (!active) return;
    place(this.frame, rect || {x: 0, y: 0, width: 0, height: 0});
    if (!region) return;
    if (!this.handles.hidden) {
      const points = Object.values(handles(rect));
      this.dots.forEach((dot, i) => place(dot, points[i]));
    }
    const badge = this.dimensions;
    badge.textContent = t('quickinput.capture.editor.size', region);
    const m = nearest(this.monitors, rect);
    const h = badge.offsetHeight;
    const top = rect.y - h - 17;
    place(badge, {
      x: clamp(rect.x, m.x, right(m) - badge.offsetWidth),
      y: clamp(top >= m.y ? top : rect.y + 15, m.y, bottom(m) - h),
    });
  }

  /**
   * Render the DOM overlay for the currently selected editable mark.
   * @param {{box: {x: number, y: number, width: number, height: number} | null, handles: {id: string, x: number, y: number}[]} | null} view
   * @param {{dragging?: boolean}} [options]
   */
  markSelection(view, {dragging = false} = {}) {
    this.markSelectionRoot.hidden = !view;
    if (!view) return;
    this.markBox.hidden = !view.box;
    if (view.box) place(this.markBox, view.box);
    this.markHandlesRoot.hidden = dragging;
    if (dragging) return;
    this.markDots.forEach((dot, i) => {
      const handle = view.handles[i];
      dot.hidden = !handle;
      if (handle) place(dot, handle);
    });
  }

  cursor(v, pointer, showLens, size) {
    this.brush.hidden = !pointer || !size;
    if (!this.brush.hidden) place(this.brush, {...pointer, width: size * v.sx, height: size * v.sy});
    const m = pointer && this.monitors.find(m => contains(m, pointer));
    this.lens.hidden = !m || !showLens;
    if (this.lens.hidden) return;
    const p = pixel(v, pointer);
    const absolute = {x: p.x + this.origin.x, y: p.y + this.origin.y};
    const ctx = this.sample;
    ctx.fillStyle = '#000';
    ctx.fillRect(0, 0, 21, 13);
    ctx.drawImage(this.image, p.x - 10, p.y - 6, 21, 13, 0, 0, 21, 13);
    const hex = colorHex(ctx.getImageData(10, 6, 1, 1).data);
    this.readout.querySelector('i').style.backgroundColor = hex;
    this.readout.querySelector('b').textContent = hex;
    this.readout.querySelector('span').textContent = t('quickinput.capture.editor.coords', absolute);
    beside(this.lens, m, pointer, 24, 24);
  }

  text(v, source, turns, mark) {
    this.writing.hidden = !mark;
    if (!mark) return;
    const p = display(v, turnPoint(mark, source, turns));
    const {width, height} = textSize(this.painter.ctx, {...mark, text: this.input.value});
    const step = lineHeight(mark);
    this.input.style.font = textFont(mark);
    this.input.style.color = mark.color;
    this.input.style.lineHeight = step + 'px';
    this.input.style.width = Math.min(Math.max(100, width + 14), window.innerWidth / v.sx * 0.8) + 'px';
    this.input.style.height = Math.min(Math.max(step, height), window.innerHeight / v.sy * 0.7) + 'px';
    place(this.writing, p);
    this.writing.style.transform = 'scale(' + v.sx + ',' + v.sy + ') rotate(' +
      (turns - mark.turns) * 90 + 'deg) translate(-5px,-5px)';
  }

  dispose() {
    this.painter.dispose();
    this.sample.clearRect(0, 0, 21, 13);
    this.image.remove();
    if (this.image instanceof HTMLCanvasElement) this.image.width = 0;
    this.image = null;
    this.input.value = '';
  }
}
