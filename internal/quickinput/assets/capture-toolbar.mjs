import {applyI18n, t, localizeError} from './i18n.mjs';
import {colors, ranges, sizeKey, tools} from './capture-document.mjs';
import {bottom, floatAt, nearest, right} from './capture-geometry.mjs';

// Small monochrome paths let the normal, selected, disabled and forced-color
// states share the foreground color without external image requests.
const paths = {
  rectangle: 'M4 5H20V19H4Z',
  ellipse: 'M21 12a9 7 0 1 1-18 0a9 7 0 1 1 18 0',
  arrow: 'M5 19 19 5M8 5H19V16',
  open: 'M3 12H21M14 5L21 12 14 19',
  solid: 'M3 11H12V6L22 12 12 18V13H3Z',
  pen: 'M4 15 16 3 21 8 9 20 3 21ZM13 6 18 11',
  mosaic: 'M4 4H9V9H4ZM14 4H19V9H14ZM9 9H14V14H9ZM4 14H9V19H4ZM14 14H19V19H14Z',
  text: 'M4 8V4H20V8M12 4V20M8 20H16',
  bold: 'M7 4H13C19 4 19 12 13 12C20 12 20 20 13 20H7ZM7 12H13',
  crop: 'M6 2V18H22M2 6H18V22',
  rotate: 'M20 10A8 8 0 1 0 19 17M20 4V10H14',
  undo: 'M9 5 3 11 9 17M3 11H14Q21 11 21 19',
  redo: 'M15 5 21 11 15 17M21 11H10Q3 11 3 19',
  pin: 'M9 4H21M11 4 9 11 5 13 11 19 13 15 20 12 18 4M8 16 3 21',
  save: 'M12 3V15M6 9 12 15 18 9M4 15V20H20V15',
  record: 'M3 6H15V18H3ZM15 10L21 6V18L15 14Z',
  more: 'M4 12H5M12 12H13M20 12H21',
  cancel: 'M5 5 19 19M5 19 19 5',
  done: 'M3 12 9 18 21 6',
  copy: 'M8 8H20V21H8ZM4 16V4H15',
  choose: 'M3 12 21 3 15 21 11 13ZM11 13 21 3',
};
const names = {
  rectangle: 'quickinput.capture.editor.rectangle', ellipse: 'quickinput.capture.editor.ellipse',
  arrow: 'quickinput.capture.editor.arrow', pen: 'quickinput.capture.editor.pen',
  mosaic: 'quickinput.capture.editor.mosaic', text: 'quickinput.capture.editor.text',
  open: 'quickinput.capture.editor.open', solid: 'quickinput.capture.editor.solid',
  bold: 'quickinput.capture.editor.bold', crop: 'quickinput.capture.editor.crop',
  rotate: 'quickinput.capture.editor.rotate', undo: 'quickinput.capture.editor.undo',
  redo: 'quickinput.capture.editor.redo', pin: 'quickinput.capture.editor.pin',
  save: 'quickinput.capture.editor.save', more: 'quickinput.capture.editor.more',
  record: 'quickinput.record.title',
  cancel: 'quickinput.capture.editor.cancel', done: 'quickinput.capture.editor.done',
  copy: 'quickinput.capture.editor.copy', append: 'quickinput.capture.editor.append',
  choose: 'quickinput.capture.editor.choose', forward: 'quickinput.capture.editor.forward',
  confirm: 'quickinput.capture.editor.confirm', discard: 'quickinput.capture.editor.discard',
  fit: 'quickinput.capture.editor.fit', dismiss: 'quickinput.capture.editor.dismiss',
  red: 'quickinput.capture.editor.red', yellow: 'quickinput.capture.editor.yellow',
  green: 'quickinput.capture.editor.green', blue: 'quickinput.capture.editor.blue',
  purple: 'quickinput.capture.editor.purple', pink: 'quickinput.capture.editor.pink',
  black: 'quickinput.capture.editor.black', white: 'quickinput.capture.editor.white',
  block: 'quickinput.capture.editor.block', line: 'quickinput.capture.editor.line',
  diameter: 'quickinput.capture.editor.diameter', font: 'quickinput.capture.editor.font',
};
const shortcuts = {
  undo: 'Ctrl+Z', redo: 'Ctrl+Shift+Z', pin: 'Ctrl+T', save: 'Ctrl+S', copy: 'Ctrl+C',
  cancel: 'Esc', done: 'Enter · Ctrl+C', append: 'Enter', discard: 'Esc', confirm: 'Enter', fit: '0',
};
const icons = {append: 'done', confirm: 'done', discard: 'cancel', dismiss: 'cancel', forward: 'choose'};
const svgNamespace = 'http://www.w3.org/2000/svg';

function button(group, action, caption = false) {
  const node = document.createElement('button');
  node.type = 'button';
  node.dataset.action = action;
  node.dataset.i18nAriaLabel = names[action];
  const path = paths[icons[action] || action];
  if (path) {
    const svg = document.createElementNS(svgNamespace, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    const shape = document.createElementNS(svgNamespace, 'path');
    shape.setAttribute('d', path);
    svg.append(shape);
    node.append(svg);
  }
  if (caption) {
    const span = document.createElement('span');
    span.dataset.i18n = names[action];
    node.append(span);
  }
  group.append(node);
  return node;
}

function setRange(label, key, value) {
  const slider = label.querySelector('input');
  const text = t(names[key === 'text' ? 'font' : key]);
  label.querySelector('span').textContent = text;
  label.querySelector('output').textContent = t('quickinput.capture.editor.px', {size: value});
  slider.setAttribute('aria-label', text);
  [slider.min, slider.max] = ranges[key];
  slider.value = value;
}

export class Toolbar {
  constructor(root, mode, label, dispatch, signal) {
    const get = id => root.querySelector('#' + id);
    this.dock = get('dock');
    this.grip = get('grip');
    this.main = get('tools');
    this.crop = get('crop-tools');
    this.options = get('options');
    this.styles = get('style-tools');
    this.feedback = get('feedback');
    this.tip = get('tip');
    this.warning = get('warning');
    this.target = get('target');
    this.target.textContent = label || '';
    this.target.title = label || '';
    this.palette = get('palette');
    this.ranges = this.styles.querySelectorAll('label');
    this.menu = false;
    /** @type {{x: number, y: number} | null} */
    this.manual = null;
    this.primary = mode === 'chat' ? 'append' : 'copy';
    this.buttons = {};
    const add = (parent, action, caption) => {
      const node = button(parent, action, caption);
      this.buttons[action] = node;
      return node;
    };
    for (const action of tools) add(this.main, action);
    if (mode === 'edit') {
      add(this.main, 'crop').classList.add('divider');
      add(this.main, 'rotate');
      add(this.main, 'fit');
    }
    add(this.main, 'undo').classList.add('divider');
    add(this.main, 'redo');
    if (mode !== 'edit') add(this.main, 'record').classList.add('divider');
    for (const action of ['pin', 'save', 'more', 'cancel']) add(this.main, action);
    add(this.main, mode === 'chat' ? 'append' : 'done', true).classList.add('primary');
    add(this.crop, 'discard', true);
    add(this.crop, 'confirm', true).classList.add('primary');
    if (mode === 'chat') add(this.options, 'copy', true);
    add(this.options, mode === 'edit' ? 'forward' : 'choose', true);
    for (const [color, value] of Object.entries(colors)) {
      const node = add(this.palette, color);
      node.style.setProperty('--swatch', value);
    }
    for (const variant of ['open', 'solid', 'bold']) add(get('variants'), variant);
    add(this.tip, 'dismiss');
    this.dock.addEventListener('click', event => {
      if (event.target.closest('#record-settings')) return;
      const node = event.target.closest('button');
      if (node && !node.disabled) {
        dispatch(node.dataset.action);
        if (event.detail && !this.menu && document.activeElement === node) get('surface').focus({preventScroll: true});
      }
    }, {signal});
    this.ranges.forEach((label, index) => label.addEventListener('input', event =>
      dispatch(index ? 'block' : 'size', event.target.valueAsNumber), {signal}));
    this.appearance();
  }

  appearance() {
    applyI18n(document);
    for (const [action, node] of Object.entries(this.buttons)) {
      node.title = [t(names[action]), shortcuts[action]].filter(Boolean).join('  ·  ');
    }
  }

  update(doc, crop, busy, error, scale) {
    this.main.hidden = crop;
    this.crop.hidden = !crop;
    this.target.hidden = crop || !this.target.textContent || this.primary !== 'append';
    this.options.hidden = !this.menu;
    this.styles.hidden = this.menu || crop || !doc.tool;
    this.feedback.hidden = !busy && !error;
    this.feedback.textContent = busy ? t('quickinput.capture.editor.busy') :
      (error ? localizeError(error) || t('quickinput.capture.editor.output_error') : '');
    this.feedback.classList.toggle('error', Boolean(error));
    this.dock.inert = busy;
    this.buttons.undo.disabled = !doc.canUndo;
    this.buttons.redo.disabled = !doc.canRedo;
    this.buttons.more.setAttribute('aria-expanded', this.menu);
    if (this.buttons.fit) this.buttons.fit.textContent = Math.round(scale * 100) + '%';
    for (const key of tools) this.buttons[key].setAttribute('aria-pressed', doc.tool === key);
    if (this.styles.hidden) return;
    const {style, tool} = doc;
    this.palette.hidden = tool === 'mosaic';
    this.warning.hidden = tool !== 'mosaic';
    for (const [name, color] of Object.entries(colors)) {
      this.buttons[name].setAttribute('aria-pressed', style.color === color);
    }
    this.buttons.open.hidden = this.buttons.solid.hidden = tool !== 'arrow';
    this.buttons.bold.hidden = tool !== 'text';
    this.buttons.bold.setAttribute('aria-pressed', !!style.bold);
    this.buttons.open.setAttribute('aria-pressed', !style.solid);
    this.buttons.solid.setAttribute('aria-pressed', !!style.solid);
    setRange(this.ranges[0], sizeKey(tool), style.size);
    this.ranges[1].hidden = tool !== 'mosaic';
    if (tool === 'mosaic') setRange(this.ranges[1], 'block', style.block);
  }

  /**
   * @param {any} region
   * @param {any[]} monitors
   * @param {{x: number, y: number} | null} [pointer]
   */
  place(region, monitors, pointer = null) {
    const anchor = pointer || this.manual || {x: right(region) - 1, y: bottom(region) - 1};
    const m = nearest(monitors, anchor);
    const ratio = m.dpi ? m.dpi / 96 / window.devicePixelRatio : 1;
    const dock = this.dock;
    dock.style.maxWidth = (m.width - 20) / ratio + 'px';
    dock.style.maxHeight = (m.height - 20) / ratio + 'px';
    dock.style.transform = 'scale(' + ratio + ')';
    const pos = floatAt(region, dock.getBoundingClientRect(), m, this.manual);
    dock.style.left = pos.x + 'px';
    dock.style.top = pos.y + 'px';
    if (this.manual) this.manual = pos;
  }

  navigate(event) {
    if (!['ArrowRight', 'ArrowLeft', 'ArrowUp', 'ArrowDown'].includes(event.key)) return false;
    if (!event.target.closest('button')) return false;
    const nodes = [...this.dock.querySelectorAll('button:enabled')].filter(n => n.getClientRects().length);
    const step = ['ArrowRight', 'ArrowDown'].includes(event.key) ? 1 : -1;
    nodes[(nodes.indexOf(event.target) + step + nodes.length) % nodes.length]?.focus();
    return true;
  }
}
