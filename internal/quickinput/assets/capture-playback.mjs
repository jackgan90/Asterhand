/**
 * @param {string} id
 * @returns {HTMLElement}
 */
const get = id => /** @type {HTMLElement} */ (document.getElementById('record-' + id));
const pad = value => String(value).padStart(2, '0');

export function clock(ms) {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  return [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60].map(pad).join(':');
}

function size(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return '';
  const unit = bytes >= 1024 ** 3 ? 3 : bytes >= 1024 ** 2 ? 2 : 1;
  return (bytes / 1024 ** unit).toFixed(1) + ' ' + ['', 'KiB', 'MiB', 'GiB'][unit];
}

function localURL(src) {
  if (!src || typeof src !== 'string') return '';
  try {
    const url = new URL(src, location.href);
    if (url.origin === location.origin && !url.username && !url.password && /^https?:$/.test(url.protocol)) return url.href;
  } catch {}
  return '';
}

function detach(video) {
  video.pause();
  video.removeAttribute('src');
  video.load();
}

function thumbnail(decoder, canvas) {
  if (decoder.seeking || decoder.readyState < 2 || !decoder.videoWidth || !decoder.videoHeight) return false;
  try {
    const ctx = canvas.getContext('2d');
    if (!ctx || ctx.isContextLost?.()) return false;
    const scale = Math.max(canvas.width / decoder.videoWidth, canvas.height / decoder.videoHeight);
    const w = decoder.videoWidth * scale, h = decoder.videoHeight * scale;
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.drawImage(decoder, (canvas.width - w) / 2, (canvas.height - h) / 2, w, h);
    // H.264 recordings are opaque, even when the scene is completely black.
    // A silent drawImage failure leaves the cleared pixel transparent.
    return ctx.getImageData(canvas.width / 2, canvas.height / 2, 1, 1).data[3] === 255;
  } catch {
    return false;
  }
}

// One muted decoder seeks independently of the player's current position.
export function filmstrip(src, timeline) {
  const doc = timeline.ownerDocument;
  const decoder = doc.createElement('video');
  decoder.muted = true;
  decoder.preload = 'metadata';
  const count = 8;
  /** @type {Array<{index: number, placeholder?: HTMLSpanElement}>} */
  const queue = Array.from({length: count}, (_, index) => ({index}));
  let stopped = false;
  let step;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    clearTimeout(timer);
    clearTimeout(step);
    decoder.onloadedmetadata = decoder.onseeked = decoder.onerror = null;
    detach(decoder);
  };
  const timer = setTimeout(stop, 15000);
  const advance = () => {
    if (stopped || !queue.length || !(decoder.duration > 0) || !Number.isFinite(decoder.duration)) return stop();
    decoder.onloadedmetadata = null;
    const item = queue.shift();
    if (!item) return stop();
    const {index, placeholder} = item;
    const canvas = doc.createElement('canvas');
    canvas.width = 160;
    canvas.height = 90;
    const finish = success => {
      if (stopped) return;
      clearTimeout(step);
      decoder.onseeked = null;
      if (success) {
        if (placeholder) placeholder.replaceWith(canvas);
        else timeline.append(canvas);
      } else if (!placeholder) {
        // Reserve the slot, then revisit a different frame in this interval
        // after the rest of the strip has had a chance to decode.
        const gap = doc.createElement('span');
        gap.style.width = 100 / count + '%';
        timeline.append(gap);
        queue.push({index, placeholder: gap});
      }
      advance();
    };
    const draw = attempt => {
      if (stopped) return;
      if (thumbnail(decoder, canvas)) return finish(true);
      if (attempt === 2) return finish(false);
      step = setTimeout(() => draw(attempt + 1), 32 * (attempt + 1));
    };
    decoder.onseeked = () => {
      if (decoder.seeking || stopped) return;
      decoder.onseeked = null;
      clearTimeout(step);
      draw(0);
    };
    // Allow extra startup time for the first frame. A single stuck seek must
    // not consume the full 15-second budget for the strip.
    const seekTimeout = index === 0 && !placeholder ? 4000 : 3000;
    step = setTimeout(() => finish(false), seekTimeout);
    try {
      decoder.currentTime = decoder.duration * (index + (placeholder ? .25 : .5)) / count;
    } catch {
      finish(false);
    }
  };
  decoder.onerror = stop;
  decoder.onloadedmetadata = advance;
  decoder.src = src;
  return stop;
}

export class Playback {
  constructor(signal) {
    const section = get('preview');
    this.video = /** @type {HTMLVideoElement} */ (section.querySelector('video'));
    this.image = /** @type {HTMLImageElement} */ (section.querySelector('img'));
    this.error = /** @type {HTMLParagraphElement} */ (section.querySelector('p'));
    this.playback = get('playback');
    this.seek = /** @type {HTMLInputElement} */ (get('timeline').querySelector('input'));
    this.volume = /** @type {HTMLInputElement} */ (get('volume'));
    this.speed = /** @type {HTMLSelectElement} */ (get('speed'));
    /** @type {{format: string, fps: number, elapsed: number, bytes: number} | null} */
    this.info = null;
    /** @type {string | null} */
    this.src = null;
    /** @type {(() => void) | null} */
    this.stopStrip = null;
    const on = (element, name, fn) => element.addEventListener(name, fn, {signal});
    for (const rate of [0.25, 0.5, 1, 1.25, 1.5, 2]) this.speed.add(new Option(rate + '×', String(rate)));
    this.speed.value = '1';
    on(this.speed, 'change', () => { this.video.playbackRate = Number(this.speed.value); });
    on(this.volume, 'input', () => {
      this.video.volume = this.volume.valueAsNumber;
      this.video.muted = false;
    });
    on(this.seek, 'input', () => {
      if (Number.isFinite(this.video.duration)) this.video.currentTime = this.seek.valueAsNumber;
    });
    on(this.video, 'click', () => this.action('play'));
    for (const event of ['timeupdate', 'play', 'pause', 'volumechange', 'durationchange']) {
      on(this.video, event, () => this.sync());
    }
    on(this.video, 'loadedmetadata', () => {
      this.describe(this.video.videoWidth, this.video.videoHeight);
      if (this.src && !this.stopStrip) this.stopStrip = filmstrip(this.src, get('thumbnails'));
    });
    on(this.image, 'load', () => this.describe(this.image.naturalWidth, this.image.naturalHeight));
    for (const media of [this.video, this.image]) {
      on(media, 'error', () => { if (media.hasAttribute('src')) this.fail(); });
    }
  }

  describe(w, h) {
    if (!this.info) return;
    const {format, fps, elapsed, bytes} = this.info;
    get('info').textContent = [format.toUpperCase(), w && h ? w + ' × ' + h : '', fps + ' fps',
      clock(elapsed), size(bytes)].filter(Boolean).join('   ·   ');
  }

  sync() {
    const {video} = this;
    const visible = (key, show) => {
      /** @type {HTMLElement} */ (this.playback.querySelector('[data-rec="' + key + '"]')).hidden = !show;
    };
    const duration = Number.isFinite(video.duration) ? video.duration : 0;
    this.seek.max = String(duration || 1);
    this.seek.value = String(video.currentTime);
    get('clock').textContent = clock(1000 * video.currentTime) + ' / ' + clock(1000 * duration);
    this.volume.value = String(video.muted ? 0 : video.volume);
    visible('play', video.paused);
    visible('halt', !video.paused);
    visible('mute', !video.muted && video.volume > 0);
    visible('unmute', video.muted || video.volume === 0);
  }

  action(key) {
    const video = this.video;
    if (video.hidden) return;
    if (key === 'halt' || key === 'play') {
      if (video.paused) video.play().catch(e => {
        if (video.hasAttribute('src') && e.name === 'NotSupportedError') this.fail();
      });
      else video.pause();
    } else if (key === 'mute' || key === 'unmute') {
      video.muted = key === 'mute';
      if (!video.muted && !video.volume) video.volume = 1;
    }
  }

  fail() {
    this.pause();
    this.stopStrip?.();
    this.video.hidden = this.image.hidden = this.playback.hidden = true;
    this.error.hidden = false;
  }

  open(message, options) {
    if (this.info) return; // Keep the playhead and decoders when returning to the same take.
    const {format, fps} = options;
    this.info = {format, fps, elapsed: message.elapsed || 0, bytes: message.size};
    this.describe();
    this.src = localURL(message.src);
    if (!this.src) return this.fail();
    const gif = format === 'gif';
    this.error.hidden = true;
    this.video.hidden = this.playback.hidden = gif;
    this.image.hidden = !gif;
    if (gif) this.image.src = this.src;
    else {
      this.speed.value = '1';
      this.video.playbackRate = 1;
      this.video.src = this.src;
      this.sync();
    }
  }

  pause() {
    this.video.pause();
  }

  dispose() {
    this.info = this.src = null;
    this.stopStrip?.();
    this.stopStrip = null;
    get('thumbnails').replaceChildren();
    this.image.removeAttribute('src');
    if (this.video.hasAttribute('src')) detach(this.video);
  }
}
