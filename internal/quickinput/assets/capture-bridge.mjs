import {webview2Bridge} from './webview2-bridge.mjs';
import {mountEditor} from './capture.mjs';
import {setLocale, t, hasKey} from './i18n.mjs';

const bridge = webview2Bridge();
const chunkSize = 24 * 1024;
let generation = '';
let editor;
let sequence = 0;
let pending;

function send(kind, fields = {}) {
  bridge.send({version: 1, generation, kind, ...fields});
}

async function emitChunk(task) {
  const {blob, offset} = task;
  const bytes = new Uint8Array(await blob.slice(offset, offset + chunkSize).arrayBuffer());
  if (pending !== task) return;
  task.next = offset + bytes.length;
  task.timer = setTimeout(() => send('failed'), 15000);
  send('output', {
    action: task.action, sequence, offset, total: blob.size, x: task.x, y: task.y,
    data: btoa(String.fromCharCode(...bytes)),
  });
}

function output(action, blob, {x = 0, y = 0} = {}) {
  if (pending) return Promise.reject(new Error(t('quickinput.capture.native.busy')));
  if (!blob.size || blob.size > 128 * 1024 * 1024) return Promise.reject(new Error(t('quickinput.capture.native.invalid')));
  sequence++;
  return new Promise((resolve, reject) => {
    pending = {action, blob, x: Math.round(x), y: Math.round(y), offset: 0, resolve, reject};
    emitChunk(pending).catch(() => send('failed'));
  });
}

function response(message) {
  const task = pending;
  if (!task || message.sequence !== sequence) return;
  if (message.kind === 'ack' && task.next === message.offset) {
    clearTimeout(task.timer);
    task.offset = message.offset;
    task.next = null;
    if (task.offset < task.blob.size) emitChunk(task).catch(() => send('failed'));
    else task.blob = null;
  } else if (message.kind === 'result') {
    clearTimeout(task.timer);
    pending = null;
    if (message.code === 'cancel') task.reject(new DOMException('', 'AbortError'));
    else if (message.code) task.reject(new Error(t(hasKey(message.code) ? message.code : 'quickinput.capture.native.unavailable')));
    else task.resolve();
  }
}

async function open(message) {
  generation = message.generation;
  setLocale(message.locale);
  document.documentElement.dataset.theme = message.theme;
  const image = new Image();
  // WebView2 can defer decode() while the native window is hidden.
  // Loading the image is sufficient for synchronous canvas drawing.
  await new Promise((resolve, reject) => {
    image.onload = resolve;
    image.onerror = reject;
    image.src = message.src;
  });
  editor = await mountEditor({...message, image, output, cancel: () => send('cancel')});
  send('initialized');
}

const unsubscribe = bridge.subscribe(message => {
  if (message.kind === 'init' && !generation) open(message).catch(() => send('failed'));
  if (message.kind === 'theme' || message.kind === 'locale') {
    if (message.theme) document.documentElement.dataset.theme = message.theme;
    if (message.locale) setLocale(message.locale);
    editor?.appearance?.();
  }
  if (message.kind === 'ack' || message.kind === 'result') response(message);
});

window.addEventListener('pagehide', () => {
  unsubscribe();
  editor?.dispose();
  clearTimeout(pending?.timer);
  pending = null;
}, {once: true});
send('ready');
