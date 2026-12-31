import {applyI18n, hasKey, t} from './i18n.mjs';
import {Playback, clock} from './capture-playback.mjs';

/**
 * @param {string} id
 * @returns {HTMLElement}
 */
const get = id => /** @type {HTMLElement} */ (document.getElementById('record-' + id));
/**
 * @param {string} id
 * @returns {HTMLSelectElement}
 */
const getSelect = id => /** @type {HTMLSelectElement} */ (document.getElementById('record-' + id));
const live = state => state === 'recording' || state === 'paused';
const preview = state => state === 'preview' || state === 'saving' || state === 'sending';
const paths = {
  back: 'M20 12H4M11 5 4 12 11 19',
  cursor: 'M5 3 20 13 13 14 10 21Z',
  highlight: 'M5 11a8 8 0 1 1 8 8M9 11 21 17 15 18 13 22Z',
  system: 'M3 9H7L12 5V19L7 15H3ZM16 9Q19 12 16 15M19 6Q25 12 19 18',
  muted: 'M3 9H7L12 5V19L7 15H3ZM16 10L21 15M16 15L21 10',
  mic: 'M9 6a3 3 0 0 1 6 0V11a3 3 0 0 1-6 0ZM5 11a7 7 0 0 0 14 0M12 18V22M9 22H15',
  timer: 'M20 13A8 8 0 1 1 4 13a8 8 0 0 1 16 0M10 2H14M12 9V13L15 15M18 6L20 4',
  pause: 'M6 5H9V19H6ZM15 5H18V19H15Z',
  resume: 'M7 4 20 12 7 20Z',
  stop: 'M5 5H19V19H5Z',
  restart: 'M4 10a8 8 0 1 1 1 7M4 4V10H10',
  close: 'M5 5 19 19M5 19 19 5',
  copy: 'M8 8H20V21H8ZM4 16V4H15',
  send: 'M21 3 3 10 11 13 14 21ZM11 13 21 3',
  save: 'M12 3V15M6 9 12 15 18 9M4 15V20H20V15',
};
const titles = {
  pause: 'quickinput.record.pause', resume: 'quickinput.record.resume', stop: 'quickinput.record.stop',
  restart: 'quickinput.record.restart', discard: 'quickinput.record.discard', copy: 'quickinput.record.copy',
  save: 'quickinput.record.save', mute: 'quickinput.record.mute', unmute: 'quickinput.record.unmute',
  play: 'quickinput.record.play', halt: 'quickinput.record.halt', send: 'quickinput.record.send',
};
const toolKeys = {pause: 'Space', resume: 'Space', stop: 'Enter', discard: 'Esc',
  copy: 'Ctrl+C', save: 'Ctrl+S', play: 'Space', halt: 'Space'};
const statusKeys = {
  recording: 'quickinput.record.status', paused: 'quickinput.record.paused',
  stopping: 'quickinput.record.stopping', resetting: 'quickinput.record.resetting',
};

function addIcon(node) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(ns, 'path');
  path.setAttribute('d', paths[node.dataset.icon]);
  svg.append(path);
  node.prepend(svg);
}

function errorKey(key) {
  return hasKey(key) ? key : 'quickinput.record.error.internal';
}

// The source coordinates already include physical DPI. Dropping the last odd
// column/row only contracts the area and never captures an unselected pixel.
export function recordBounds({x, y, width, height}, monitors) {
  if (![x, y, width, height].every(Number.isSafeInteger)) return null;
  width -= width % 2;
  height -= height % 2;
  if (x < 0 || y < 0 || width < 64 || height < 64 ||
      width > 4096 || height > 4096 || width * height > 3840 * 2160) return null;
  if (!monitors.some(({source: m}) => m && x >= m.x && y >= m.y &&
      x + width <= m.x + m.width && y + height <= m.y + m.height)) return null;
  return {x, y, width, height};
}

export class Recorder {
  constructor(editor, signal) {
    this.editor = editor;
    this.root = /** @type {HTMLElement} */ (document.getElementById('editor'));
    this.setup = get('settings');
    this.controls = get('bar');
    this.preview = get('preview');
    this.dialog = get('confirm');
    this.player = new Playback(signal);
    this.format = 'mp4';
    this.rates = {mp4: 30, gif: 15};
    this.flags = {cursor: true, highlight: false, system: false, mic: false, countdown: false};
    this.state = 'idle';
    this.elapsed = 0;
    this.since = 0;
    this.seconds = 0;
    this.setDevices({});
    for (const node of /** @type {NodeListOf<HTMLElement>} */ (this.setup.querySelectorAll('[data-format]'))) {
      node.textContent = (node.dataset.format || '').toUpperCase();
    }
    for (const node of /** @type {NodeListOf<HTMLElement>} */ (this.setup.querySelectorAll('[data-fps]'))) {
      node.textContent = node.dataset.fps || '';
    }
    for (const edge of [1, 2, 3, 6, 4, 5, 7, 8]) {
      const handle = document.createElement('i');
      handle.dataset.edge = String(edge);
      this.preview.append(handle);
    }
    for (const group of [this.setup, this.controls, this.preview, this.dialog]) {
      for (const button of group.querySelectorAll('[data-icon]')) addIcon(button);
      group.addEventListener('click', e => {
        const target = /** @type {HTMLElement | null} */ (e.target);
        const button = target?.closest('button');
        if (!button || button.disabled || this.editor.gesture) return;
        if (e.detail && (group === this.controls || group === this.preview)) group.focus({preventScroll: true});
        if (group === this.setup) {
          this.configure(button.dataset);
          if (e.detail && !this.active) editor.overlay.surface.focus({preventScroll: true});
        } else this.action(button.dataset.rec);
      }, {signal});
      group.addEventListener('pointerdown', e => {
        const target = /** @type {HTMLElement | null} */ (e.target);
        if (!this.active || (this.confirm && group !== this.dialog) ||
            e.button !== 0 || !e.isPrimary || target?.closest('button')) return;
        const edge = Number(target?.dataset?.edge);
        if (!edge && !target?.closest('[data-rec-drag]')) return;
        e.preventDefault();
        editor.record(edge ? {action: 'resize', edge} : {action: 'drag'});
      }, {signal});
    }
    this.appearance();
  }

  get opened() { return this.state !== 'idle'; }
  get active() { return this.opened && this.state !== 'setup'; }

  appearance() {
    applyI18n(document);
    for (const button of /** @type {NodeListOf<HTMLButtonElement>} */ (document.querySelectorAll('button[data-rec]'))) {
      const name = button.dataset.rec;
      if (!name || !titles[name]) continue;
      const label = t(titles[name]);
      button.title = [label, toolKeys[name]].filter(Boolean).join('  ·  ');
      button.setAttribute('aria-label', label);
    }
    for (const source of ['system', 'mic']) getSelect(source).options[0].textContent = t('quickinput.record.default_device');
    if (this.active) this.render();
  }

  open() {
    this.state = 'setup';
    this.setup.hidden = false;
    this.error = null;
    this.editor.refresh();
    this.editor.record({action: 'devices'});
  }

  back() {
    this.setup.hidden = true;
    this.state = 'idle';
    this.editor.refresh();
    this.editor.overlay.surface.focus({preventScroll: true});
  }

  /** @param {{systems?: any, mics?: any}} [devices] */
  setDevices({systems, mics} = {}) {
    const update = (select, list) => {
      const previous = select.selectedOptions[0]?.textContent;
      const index = select.selectedIndex;
      select.replaceChildren(new Option(t('quickinput.record.default_device'), '0'));
      if (!Array.isArray(list)) return;
      list.forEach((label, i) => select.add(new Option(label, String(i + 1))));
      if (index > 0 && list[index - 1] === previous) select.selectedIndex = index;
    };
    update(getSelect('system'), systems);
    update(getSelect('mic'), mics);
  }

  /** @param {{format?: string, fps?: string, toggle?: string, rec?: string}} data */
  configure({format, fps, toggle, rec}) {
    if (this.state !== 'setup') return;
    this.error = null;
    if (rec === 'back') return this.back();
    if (rec === 'start') return this.start();
    if (format) this.format = format;
    if (fps) this.rates[this.format] = Number(fps);
    if (toggle) this.flags[toggle] = !this.flags[toggle];
    this.editor.refresh();
  }

  options(crop, monitors) {
    const {bar} = this.editor;
    bar.main.hidden = bar.styles.hidden = bar.target.hidden = bar.feedback.hidden = true;
    const gif = this.format === 'gif';
    const region = recordBounds(crop, monitors);
    if (this.crop !== crop) this.error = null;
    this.crop = crop;
    get('bounds').textContent = region ? t('quickinput.capture.editor.size', region) : '';
    for (const node of /** @type {NodeListOf<HTMLElement>} */ (this.setup.querySelectorAll('[data-format]'))) {
      node.setAttribute('aria-pressed', String(node.dataset.format === this.format));
    }
    for (const node of /** @type {NodeListOf<HTMLElement>} */ (this.setup.querySelectorAll('[data-fps]'))) {
      const rate = Number(node.dataset.fps);
      node.hidden = gif ? rate > 30 : rate < 30;
      node.setAttribute('aria-pressed', String(rate === this.rates[this.format]));
    }
    for (const node of /** @type {NodeListOf<HTMLButtonElement>} */ (this.setup.querySelectorAll('[data-toggle]'))) {
      const option = node.dataset.toggle || '';
      node.disabled = (gif && ['system', 'mic'].includes(option)) || (option === 'highlight' && !this.flags.cursor);
      node.setAttribute('aria-pressed', String(!node.disabled && this.flags[option]));
    }
    for (const source of ['system', 'mic']) {
      const parent = getSelect(source).parentElement;
      if (parent) parent.hidden = gif || !this.flags[source];
    }
    get('hint').hidden = !gif;
    get('limit').textContent = t(gif ? 'quickinput.record.limit_gif' : 'quickinput.record.limit_mp4');
    /** @type {HTMLButtonElement} */ (this.setup.querySelector('[data-rec=start]')).disabled = !region;
    const error = !region ? 'quickinput.record.error.region' : this.error;
    get('error').hidden = !error;
    get('error').textContent = error ? t(error) : '';
  }

  start() {
    const bounds = recordBounds(this.editor.doc.crop, this.editor.overlay.monitors);
    if (!bounds || this.state !== 'setup') return;
    const {format, flags} = this;
    const system = format === 'mp4' && flags.system, mic = format === 'mp4' && flags.mic;
    this.spec = {...bounds, format, fps: this.rates[format], cursor: flags.cursor,
      highlight: flags.cursor && flags.highlight, mic, system,
      systemIndex: system ? getSelect('system').selectedIndex : 0, micIndex: mic ? getSelect('mic').selectedIndex : 0};
    this.elapsed = 0;
    this.state = 'requested';
    this.root.inert = true;
    this.editor.record({action: 'start', ...this.spec});
  }

  restore(code) {
    this.dispose();
    this.pending = this.confirm = this.notice = null;
    this.sendBlocked = false;
    this.state = 'setup';
    this.controls.hidden = this.preview.hidden = this.dialog.hidden = true;
    this.root.hidden = this.root.inert = false;
    this.error = code ? errorKey(code) : null;
    this.editor.fit();
    this.editor.refresh();
    this.editor.overlay.surface.focus({preventScroll: true});
  }

  // Countdown starts only after the native window has left the selected area.
  countdown() {
    this.state = 'starting';
    this.seconds = this.flags.countdown ? 3 : 0;
    const tick = () => {
      if (this.state !== 'starting') return;
      if (this.seconds === 0) {
        this.state = 'connecting';
        this.render();
        this.editor.record({action: 'begin'});
        return;
      }
      this.render();
      this.timer = setTimeout(() => { this.seconds--; tick(); }, 1000);
    };
    tick();
  }

  receive(message) {
    const {state, code, elapsed} = message;
    if (state === 'devices') return this.setDevices(message);
    if (!this.active) return;
    if (state === 'reset' || state === 'error') return this.restore(state === 'error' ? errorKey(code) : null);
    if (this.state === 'resetting' && state !== 'preview') return;
    if (state === 'closeRequested') return this.close();
    if (state === 'starting') {
      if (this.state === 'requested') this.countdown();
      return;
    }
    if (!live(state) && !preview(state) && state !== 'stopping') return;
    const now = performance.now();
    if (Number.isFinite(elapsed)) this.elapsed = elapsed;
    else if (this.state === 'recording') this.elapsed += now - this.since;
    this.since = now;
    clearTimeout(this.timer);
    clearInterval(this.clock);
    if (state === 'recording') this.clock = setInterval(() => this.time(), 200);
    if (state === 'preview') {
      this.player.open(message, this.spec);
      this.notice = code ? errorKey(code) : null;
      // A later copy or cancelled Save As must not allow a duplicate delivery.
      if (message.sendBlocked) this.sendBlocked = true;
    }
    this.state = state;
    // Both copy and Save As report "saving". Keep the chosen action until preview returns.
    if (state !== 'saving') this.pending = null;
    this.render();
  }

  time() {
    const ms = this.elapsed + (this.state === 'recording' ? performance.now() - this.since : 0);
    /** @type {HTMLElement} */ (get('time').querySelector('time')).textContent = clock(ms);
    /** @type {HTMLElement} */ (get('time').querySelector('span')).textContent = ' / ' + clock(this.format === 'gif' ? 60000 : 3600000);
  }

  render() {
    const {state, pending, confirm} = this;
    const review = preview(state);
    this.root.hidden = true;
    this.controls.hidden = review;
    this.preview.hidden = !review;
    this.dialog.hidden = !confirm;
    this.controls.inert = this.preview.inert = Boolean(confirm);
    if (confirm) {
      const canSave = state === 'preview' && confirm === 'discard';
      get('confirm-save').hidden = !canSave;
      /** @type {HTMLElement} */ (this.dialog.querySelector('[data-rec=keep]')).textContent = t(canSave ?
        'quickinput.capture.editor.cancel' : 'quickinput.record.keep');
      get('question').textContent = t(canSave ? 'quickinput.record.save_before_close' :
        confirm === 'restart' ? 'quickinput.record.restart_title' : 'quickinput.record.discard_title');
    }
    if (review) {
      this.preview.inert = Boolean(confirm || pending || state !== 'preview');
      const send = /** @type {HTMLButtonElement} */ (this.preview.querySelector('[data-rec=send]'));
      send.disabled = Boolean(this.sendBlocked);
      send.title = t(this.sendBlocked ? 'quickinput.record.error.send_unknown' : titles.send);
      get('save-error').textContent = state === 'saving' && pending === 'save'
        ? t('quickinput.record.saving') : t(this.notice);
      return;
    }
    this.controls.dataset.state = state;
    get('status').textContent = state === 'starting' ?
      t('quickinput.record.counting', {seconds: this.seconds}) : t(statusKeys[state]);
    // Show zero while the engine starts. Only its recording reply starts the clock.
    const showTime = state === 'connecting' || live(state);
    get('time').hidden = !showTime;
    get('controls').hidden = !live(state);
    /** @type {HTMLElement} */ (this.controls.querySelector('[data-rec=cancel]')).hidden = !['starting', 'connecting'].includes(state);
    /** @type {HTMLElement} */ (this.controls.querySelector('[data-rec=pause]')).hidden = state !== 'recording';
    /** @type {HTMLElement} */ (this.controls.querySelector('[data-rec=resume]')).hidden = state !== 'paused';
    for (const button of get('controls').querySelectorAll('button')) button.disabled = Boolean(pending);
    if (showTime) this.time();
  }

  reset() {
    this.dispose();
    this.state = 'resetting';
    this.render();
    this.editor.record({action: 'reset'});
  }

  close() {
    if (this.confirm) return this.action('keep');
    if (this.state === 'starting' || this.state === 'connecting') return this.reset();
    if (live(this.state) || this.state === 'preview') this.action('discard');
  }

  action(key) {
    if (this.confirm) {
      const save = key === 'save' && this.confirm === 'discard' && this.state === 'preview';
      if (key !== 'keep' && key !== 'confirm' && !save) return;
      const intent = this.confirm;
      this.confirm = null;
      this.editor.record({action: 'hide_confirm'});
      if (key === 'confirm') return intent === 'restart' ? this.reset() : this.editor.cancel();
      if (save) return this.action('save');
      this.render();
      return (preview(this.state) ? this.preview : this.controls).focus();
    }
    if (this.pending) return;
    if (key === 'cancel' && ['starting', 'connecting'].includes(this.state)) return this.reset();
    const review = this.state === 'preview';
    if (!live(this.state) && !review) return;
    if (key === 'restart' || key === 'discard') {
      this.player.pause();
      this.confirm = key;
      this.editor.record({action: 'show_confirm'});
      this.render();
      /** @type {HTMLElement} */ (this.dialog.querySelector('[data-rec=keep]')).focus();
      return;
    }
    if (review) {
      if (key === 'send' && this.sendBlocked) return;
      if (key !== 'save' && key !== 'copy' && key !== 'send') return this.player.action(key);
      this.player.pause();
      this.notice = null;
    } else if (key !== 'stop' && key !== (this.state === 'paused' ? 'resume' : 'pause')) return;
    this.pending = key;
    this.render();
    this.editor.record({action: key});
  }

  keyboard(e) {
    const {key, target, ctrlKey} = e;
    if (key === 'Escape') {
      e.preventDefault();
      if (!e.repeat) this.active ? this.close() : this.back();
      return;
    }
    if (!ctrlKey && (target.matches?.('select, input') || (target.matches?.('button') && ['Enter', ' '].includes(key)))) return;
    if (!this.active) {
      if (this.editor.bar.navigate(e)) return e.preventDefault();
      if (key === 'Enter' && !e.repeat) this.start();
      return;
    }
    if (this.confirm) {
      if (ctrlKey && key.toLowerCase() === 's') {
        e.preventDefault();
        if (!e.repeat) this.action('save');
      }
      return;
    }
    if (key !== ' ' && key !== 'Enter' && !ctrlKey) return;
    e.preventDefault();
    if (e.repeat) return;
    if (ctrlKey) {
      if (this.state === 'preview' && key.toLowerCase() === 's') this.action('save');
      if (this.state === 'preview' && key.toLowerCase() === 'c') this.action('copy');
    } else if (live(this.state)) {
      this.action(key === 'Enter' ? 'stop' : this.state === 'paused' ? 'resume' : 'pause');
    } else if (this.state === 'preview' && key === ' ') this.action('play');
  }

  dispose() {
    clearTimeout(this.timer);
    clearInterval(this.clock);
    this.player.dispose();
  }
}
