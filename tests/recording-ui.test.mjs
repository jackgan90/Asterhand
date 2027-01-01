// Only generated pixels and a fake WebView2 bridge. No screen or audio capture.
import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile, mkdir} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';
import {recordBounds} from '../internal/quickinput/assets/capture-record.mjs';
import {clock} from '../internal/quickinput/assets/capture-playback.mjs';

const modulePath = process.env.ASTERHAND_PLAYWRIGHT_MODULE;
const executablePath = process.env.ASTERHAND_BROWSER_EXECUTABLE;
const screenshots = process.env.ASTERHAND_RECORD_OUTPUT;
const pattern = process.env.ASTERHAND_RECORD_MP4;
const assets = new URL('../internal/quickinput/assets/', import.meta.url);
const web = new URL('../web/', import.meta.url);
const csp = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self' blob:; media-src 'self'";
const full = {width: 1050, height: 680};
const bar = {width: 436, height: 54};
const preview = {width: 820, height: 584};
const gif = Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64');

test('recording bounds contract odd edges, refuse cross-screen captures and cap total pixels', () => {
  const monitors = [0, 3840].map(x => ({source: {x, y: 0, width: 3840, height: 2160}}));
  const bounds = {x: 3840, y: 0, width: 3840, height: 2160};
  assert.deepEqual(recordBounds(bounds, monitors), bounds);
  assert.deepEqual(recordBounds({...bounds, width: 101, height: 99}, monitors),
    {...bounds, width: 100, height: 98});
  for (const patch of [{x: -1}, {x: 3839}, {height: 63}, {height: 75.5}, {y: 1}, {width: 4100}, {x: NaN}]) {
    assert.equal(recordBounds({...bounds, ...patch}, monitors), null);
  }
  assert.equal(clock(59999), '00:00:59');
  assert.equal(clock(3600000), '01:00:00');
});

async function setup(page, mode) {
  await page.route('**/*', async route => {
    const file = new URL(route.request().url()).pathname.slice(1);
    if (file === 'sample.gif') return route.fulfill({body: gif, contentType: 'image/gif'});
    if (file === 'pattern.mp4' && pattern) {
      const body = await readFile(pattern);
      const range = route.request().headers().range;
      if (!range) return route.fulfill({body, contentType: 'video/mp4'});
      const [low, high] = range.replace('bytes=', '').split('-');
      const start = Number(low), end = high ? Number(high) : body.length - 1;
      return route.fulfill({body: body.subarray(start, end + 1), status: 206, contentType: 'video/mp4',
        headers: {'Content-Range': 'bytes ' + start + '-' + end + '/' + body.length, 'Accept-Ranges': 'bytes'}});
    }
    if (file === 'web/sharedassets/i18n-runtime.mjs' || file === 'web/sharedassets/tokens.css') {
      const body = await readFile(new URL(file.slice('web/'.length), web));
      const type = file.endsWith('.css') ? 'text/css' : 'text/javascript';
      return route.fulfill({body, contentType: type + '; charset=utf-8', headers: {'Content-Security-Policy': csp}});
    }
    if (!/^(?:capture[-a-z]*|i18n(?:-catalog)?|webview2-bridge)\.(?:html|css|mjs)$/.test(file)) return route.abort();
    const type = {html: 'text/html', css: 'text/css', mjs: 'text/javascript'}[file.split('.')[1]];
    await route.fulfill({body: await readFile(new URL(file, assets)), contentType: type,
      headers: {'Content-Security-Policy': csp}});
  });
  await page.addInitScript(mode => {
    const host = window.chrome.webview = new EventTarget();
    window.sent = [];
    window.reply = data => host.dispatchEvent(new MessageEvent('message', {
      data: {generation: 'one', kind: 'record', ...data},
    }));
    host.postMessage = message => {
      window.sent.push(message);
      if (message.kind !== 'ready') return;
      const canvas = document.createElement('canvas');
      canvas.width = innerWidth;
      canvas.height = innerHeight;
      const ctx = canvas.getContext('2d');
      ctx.fillStyle = '#29445c';
      ctx.fillRect(0, 0, innerWidth, innerHeight);
      canvas.toBlob(blob => window.reply({kind: 'init', mode, locale: 'zh-CN', theme: 'star',
        x: -100, y: 0, src: URL.createObjectURL(blob), width: innerWidth, height: innerHeight,
        label: 'Draft', monitors: [{x: -100, y: 0, width: innerWidth, height: innerHeight, dpi: 96}]}));
    };
  }, mode);
  await page.goto('https://screen-capture.asterhand.invalid/capture.html?epoch=one');
  await page.waitForFunction(() => window.sent.some(m => m.kind === 'initialized'));
  if (mode === 'edit') return;
  await page.mouse.move(110, 60);
  await page.mouse.down();
  await page.mouse.move(853, 405, {steps: 4});
  await page.mouse.up();
  await page.click('[data-action="record"]');
  assert.equal((await last(page)).action, 'devices');
  await reply(page, 'devices', {systems: ['Speaker A', 'Speaker B'], mics: ['<b>Test</b>']});
}

const reply = (page, state, fields = {}) => page.evaluate(data => window.reply(data), {state, ...fields});
const last = page => page.evaluate(() => window.sent.at(-1));
const click = (page, key) => page.click('[data-rec="' + key + '"]:visible');
const toggle = (page, key) => page.click('[data-toggle="' + key + '"]');

async function shot(page, name) {
  if (!screenshots) return;
  await mkdir(screenshots, {recursive: true});
  await page.screenshot({path: path.join(screenshots, name + '.png')});
}

async function checkZeroTime(page, format) {
  assert.ok(await page.isVisible('#record-time time'));
  const limit = format === 'gif' ? '00:01:00' : '01:00:00';
  assert.equal(await page.textContent('#record-time'), '00:00:00 / ' + limit);
  assert.equal(await page.textContent('#record-status'), '');
  assert.ok(await page.isVisible('[data-rec=cancel]'));
  assert.ok(await page.isHidden('#record-controls'));
  return (await page.locator('#record-time time').boundingBox()).x;
}

async function begin(page) {
  await click(page, 'start');
  const start = await last(page);
  assert.equal(start.action, 'start');
  await page.setViewportSize(bar);
  await reply(page, 'starting');
  assert.equal((await last(page)).action, 'begin');
  const x = await checkZeroTime(page, start.format);
  await reply(page, 'recording');
  assert.equal((await page.locator('#record-time time').boundingBox()).x, x);
  assert.ok(await page.isVisible('#record-controls'));
  return start;
}

async function controls(page) {
  await setup(page, 'chat');
  assert.equal(await page.textContent('#dimensions'), '742 × 344 px');
  assert.equal(await page.textContent('#record-bounds'), '742 × 344 px');
  assert.equal(await page.getAttribute('[data-toggle=countdown]', 'aria-pressed'), 'false');
  await toggle(page, 'highlight');
  await toggle(page, 'mic');
  await toggle(page, 'system');
  await page.selectOption('#record-mic', '1');
  await page.selectOption('#record-system', '2');
  await page.click('[data-fps="120"]');
  await shot(page, 'options');
  const msg = await begin(page);
  assert.deepEqual(msg, {version: 1, generation: 'one', kind: 'record', action: 'start',
    x: 110, y: 60, width: 742, height: 344, format: 'mp4', fps: 120,
    cursor: true, highlight: true, system: true, mic: true, systemIndex: 2, micIndex: 1});
  await reply(page, 'paused', {generation: 'old'});
  await shot(page, 'recording');
  assert.ok((await page.locator('#record-light').boundingBox()).width >= 8);
  await page.keyboard.press('Space');
  assert.equal((await last(page)).action, 'pause');
  const length = await page.evaluate(() => window.sent.length);
  await page.keyboard.press('Space');
  assert.equal(await page.evaluate(() => window.sent.length), length);
  await reply(page, 'paused', {elapsed: 12300});
  await reply(page, '', {kind: 'locale', locale: 'en-US', theme: 'frost'});
  assert.equal(await page.textContent('#record-status'), 'Paused');
  assert.match(await page.textContent('#record-time'), /00:00:12/);
  await shot(page, 'paused-en');
  await page.mouse.click(20, 20);
  assert.equal((await last(page)).action, 'drag');
  await click(page, 'resume');
  assert.equal((await last(page)).action, 'resume');
  await reply(page, 'recording');
  await reply(page, 'closeRequested');
  assert.equal(await page.isVisible('#record-confirm'), true);
  assert.ok(await page.isHidden('#record-confirm-save'));
  await page.mouse.click(8, 10);
  assert.equal((await last(page)).action, 'drag');
  await click(page, 'keep');
  await page.keyboard.press('Enter');
  assert.equal((await last(page)).action, 'stop');
  await reply(page, 'stopping');
  await page.setViewportSize(preview);
  await reply(page, 'preview', {src: 'https://other.invalid/video.mp4', size: 600, elapsed: 13200});
  assert.ok(await page.isVisible('#record-preview p'));
  await click(page, 'save');
  assert.equal((await last(page)).action, 'save');
  await reply(page, 'saving');
  assert.equal(await page.textContent('#record-save-error'), 'Saving…');
  await reply(page, 'preview', {code: 'quickinput.record.error.write'});
  assert.match(await page.textContent('#record-save-error'), /Cannot write/);
  await click(page, 'restart');
  await click(page, 'confirm');
  assert.equal((await last(page)).action, 'reset');
  await page.setViewportSize(full);
  await reply(page, 'reset');
  assert.equal(await page.inputValue('#record-system'), '2');
  await shot(page, 'options-en');
  await click(page, 'back');
  assert.equal(await page.isVisible('[data-action="append"]'), true);
  assert.equal(await page.textContent('#dimensions'), '743 × 345 px');
  assert.equal(await page.evaluate(() => window.sent.some(m => m.kind === 'output')), false);
}

async function animated(page) {
  await setup(page, 'screen');
  await toggle(page, 'system');
  await toggle(page, 'mic');
  await toggle(page, 'highlight');
  await toggle(page, 'cursor');
  await page.click('[data-format="gif"]');
  await page.click('[data-fps="20"]');
  await shot(page, 'options-gif');
  assert.ok(await page.isDisabled('[data-toggle=system]'));
  assert.ok(await page.isDisabled('[data-toggle=mic]'));
  const msg = await begin(page);
  assert.equal(msg.format, 'gif');
  assert.equal(msg.fps, 20);
  assert.ok(!msg.system && !msg.mic && !msg.cursor && !msg.highlight);
  await click(page, 'stop');
  await page.setViewportSize(preview);
  await reply(page, 'preview', {src: '/sample.gif', elapsed: 13200, size: 3200});
  await page.waitForFunction(() => document.querySelector('#record-player img').naturalWidth === 1);
  assert.equal(await page.isVisible('#record-playback'), false);
  await page.keyboard.press('Control+c');
  assert.equal((await last(page)).action, 'copy');
  await reply(page, 'saving');
  assert.ok(await page.isHidden('#record-save-error'));
  await reply(page, 'preview', {copied: true});
  assert.ok(await page.isHidden('#record-save-error'));
  await page.keyboard.press('Escape');
  await click(page, 'confirm');
  assert.equal((await last(page)).kind, 'cancel');
}

async function recover(page) {
  await setup(page, 'screen');
  await page.mouse.move(852, 404);
  await page.mouse.down();
  await page.mouse.move(163, 100, {steps: 3});
  await page.mouse.up();
  assert.ok(await page.isVisible('#record-error'));
  assert.ok(await page.isDisabled('[data-rec="start"]'));
  await page.keyboard.press('Enter');
  assert.equal((await last(page)).action, 'devices');
  await page.mouse.move(163, 100);
  await page.mouse.down();
  await page.mouse.move(600, 350, {steps: 3});
  await page.mouse.up();
  assert.ok(await page.isEnabled('[data-rec="start"]'));
  await page.keyboard.press('Enter');
  assert.equal((await last(page)).action, 'start');
  await page.setViewportSize(bar);
  await reply(page, 'starting');
  await reply(page, 'recording');
  await click(page, 'restart');
  await page.keyboard.press('Escape');
  assert.ok(await page.isHidden('#record-confirm'));
  await click(page, 'pause');
  await reply(page, 'paused');
  await click(page, 'stop');
  assert.equal((await last(page)).action, 'stop');
  await page.setViewportSize(preview);
  await reply(page, 'preview', {code: 'quickinput.record.error.space', elapsed: 20000});
  assert.match(await page.textContent('#record-save-error'), /空间不足/);
  await click(page, 'copy');
  await reply(page, 'saving');
  assert.ok(await page.isHidden('#record-save-error'));
  await reply(page, 'preview', {code: 'quickinput.record.error.clipboard'});
  assert.match(await page.textContent('#record-save-error'), /剪贴板/);
  await page.keyboard.press('Control+s');
  assert.equal((await last(page)).action, 'save');
  await reply(page, 'saving');
  await reply(page, 'preview');
  assert.ok(await page.isEnabled('[data-rec="save"]'));
  await click(page, 'restart');
  await click(page, 'confirm');
  await page.setViewportSize(full);
  await reply(page, 'reset');
  await page.mouse.click(405, 290, {button: 'right'});
  assert.ok(await page.isVisible('[data-action="done"]'));
}

async function countdown(page) {
  await page.clock.install();
  await setup(page, 'screen');
  assert.equal(await page.getAttribute('[data-toggle=countdown]', 'aria-pressed'), 'false');
  await toggle(page, 'countdown');
  await click(page, 'start');
  await page.setViewportSize(bar);
  await reply(page, 'starting');
  assert.match(await page.textContent('#record-status'), /秒后/);
  await page.keyboard.press('Escape');
  assert.equal((await last(page)).action, 'reset');
  await page.setViewportSize(full);
  await reply(page, 'reset');
  await click(page, 'start');
  await page.setViewportSize(bar);
  await reply(page, 'starting');
  const x = (await page.locator('#record-status').boundingBox()).x;
  for (const seconds of [3, 2, 1]) {
    assert.equal(await page.textContent('#record-status'), seconds + ' 秒后开始录制');
    assert.ok(await page.isHidden('#record-time'));
    await page.clock.fastForward(1000);
  }
  assert.equal(await page.evaluate(() => window.sent.filter(m => m.action === 'begin').length), 1);
  assert.equal(await checkZeroTime(page, 'mp4'), x);
  await shot(page, 'starting');
  await page.clock.fastForward(1500);
  assert.equal(await checkZeroTime(page, 'mp4'), x);
  await page.setViewportSize(full);
  await reply(page, 'error', {code: 'quickinput.record.error.encoder'});
  assert.match(await page.textContent('#record-error'), /编码/);
  await page.keyboard.press('Escape');
  assert.ok(await page.isVisible('[data-action=done]'));
}

async function delayedStart(page) {
  await page.clock.install();
  await setup(page, 'screen');
  await click(page, 'start');
  await page.setViewportSize(bar);
  await reply(page, 'starting');
  const x = await checkZeroTime(page, 'mp4');
  await page.clock.fastForward(1800);
  assert.equal(await checkZeroTime(page, 'mp4'), x);
  await reply(page, 'recording');
  assert.equal(await page.textContent('#record-time time'), '00:00:00');
  assert.equal((await page.locator('#record-time time').boundingBox()).x, x);
  await page.clock.fastForward(1100);
  assert.equal(await page.textContent('#record-time time'), '00:00:01');
  await reply(page, 'paused', {elapsed: 1100});
  assert.equal((await page.locator('#record-time time').boundingBox()).x, x);
}

async function previewDialog(page) {
  await setup(page, 'screen');
  await page.click('[data-format="gif"]');
  await begin(page);
  await click(page, 'stop');
  await page.setViewportSize({width: 460, height: 332});
  await reply(page, 'preview', {src: '/sample.gif', size: 3200, elapsed: 1000});
  await click(page, 'discard');
  assert.equal((await last(page)).action, 'show_confirm');
  assert.ok(await page.isVisible('#record-confirm-save'));
  assert.equal(await page.evaluate(() => document.activeElement.dataset.rec), 'keep');
  await shot(page, 'confirm-save');
  await page.mouse.click(450, 12);
  assert.equal((await last(page)).action, 'drag');
  await page.keyboard.press('Escape');
  assert.equal((await last(page)).action, 'hide_confirm');
  assert.ok(await page.isHidden('#record-confirm'));
  await click(page, 'restart');
  assert.ok(await page.isHidden('#record-confirm-save'));
  await page.click('#record-question');
  assert.equal((await last(page)).action, 'drag');
  await click(page, 'keep');
  for (const viaKeyboard of [false, true]) {
    await reply(page, 'closeRequested');
    if (viaKeyboard) await page.keyboard.press('Control+s');
    else await page.click('#record-confirm-save');
    assert.equal((await last(page)).action, 'save');
    assert.ok(await page.isHidden('#record-confirm'));
    await reply(page, 'saving');
    await reply(page, 'preview'); // cancelled the system Save As dialog
    assert.ok(await page.isVisible('#record-player img'));
    assert.equal(await page.evaluate(() => window.sent.some(m => m.kind === 'cancel')), false);
  }
  await click(page, 'discard');
  await click(page, 'confirm');
  assert.equal((await last(page)).kind, 'cancel');
}

async function sendRecording(page) {
  await setup(page, 'chat');
  await page.click('[data-format="gif"]');
  await begin(page);
  await click(page, 'stop');
  await page.setViewportSize({width: 460, height: 332});
  const take = {src: '/sample.gif', size: 3200, elapsed: 13000};
  await reply(page, 'preview', take);
  await page.waitForFunction(() => document.querySelector('#record-player img').naturalWidth === 1);
  assert.equal(await page.textContent('[data-rec=send]'), '发送给…');
  const pos = await page.locator('[data-rec=send]').boundingBox();
  await click(page, 'send');
  assert.deepEqual(await last(page), {version: 1, generation: 'one', kind: 'record', action: 'send'});
  const count = await page.evaluate(() => window.sent.length);
  await page.mouse.click(pos.x + 5, pos.y + 5);
  await reply(page, 'sending');
  await reply(page, 'preview', {generation: 'old'});
  await page.keyboard.press('Escape');
  await page.keyboard.press('Control+s');
  await reply(page, 'closeRequested');
  assert.ok(await page.evaluate(() => document.querySelector('#record-preview').inert));
  assert.ok(await page.isHidden('#record-confirm'));
  assert.equal(await page.evaluate(() => window.sent.length), count);
  await reply(page, 'preview'); // Picker cancelled.
  assert.ok(await page.isHidden('#record-save-error'));
  assert.ok(await page.isVisible('#record-player img'));
  await click(page, 'send');
  await reply(page, 'sending');
  await reply(page, 'preview', {code: 'quickinput.record.error.send'});
  assert.match(await page.textContent('#record-save-error'), /发送失败/);
  await click(page, 'send');
  await reply(page, 'sending');
  await reply(page, 'preview', {code: 'quickinput.record.error.send_unknown', sendBlocked: true});
  assert.ok(await page.isDisabled('[data-rec=send]'));
  assert.match(await page.textContent('#record-save-error'), /核对/);
  await reply(page, '', {kind: 'locale', locale: 'en-US', theme: 'frost'});
  assert.match(await page.textContent('#record-save-error'), /unconfirmed/);
  assert.equal(await page.textContent('[data-rec=send]'), 'Send to…');
  assert.ok(await page.evaluate(() => {
    const buttons = [...document.querySelectorAll('#record-preview footer button')];
    const row = buttons[0].getBoundingClientRect().top;
    return buttons.length === 4 && buttons.every(button => {
      const rect = button.getBoundingClientRect();
      return button.getAttribute('aria-label') && rect.top === row && rect.left > 0 && rect.right < innerWidth;
    });
  }));
  await click(page, 'copy');
  await reply(page, 'saving');
  await reply(page, 'preview', {copied: true});
  assert.ok(await page.isDisabled('[data-rec=send]'));
  await click(page, 'save');
  await reply(page, 'saving');
  await reply(page, 'preview');
  assert.ok(await page.isDisabled('[data-rec=send]'));
  await click(page, 'restart');
  await click(page, 'confirm');
  await page.setViewportSize(full);
  await reply(page, 'reset');
  await begin(page);
  await click(page, 'stop');
  await page.setViewportSize(preview);
  await reply(page, 'preview', take);
  assert.ok(await page.isEnabled('[data-rec=send]'));
}

async function movie(page) {
  await setup(page, 'screen');
  await begin(page);
  await click(page, 'stop');
  await page.setViewportSize(preview);
  // Reproduce three initially transparent cells. The first also needs the
  // second pass, while the next two can be redrawn without a new seek.
  await page.evaluate(() => {
    const draw = CanvasRenderingContext2D.prototype.drawImage;
    window.misses = [0, 0, 0];
    CanvasRenderingContext2D.prototype.drawImage = function(video, ...args) {
      if (video instanceof HTMLVideoElement && this.canvas.width === 160 && this.canvas.height === 90) {
        const slot = Math.floor(video.currentTime * 8 / video.duration);
        if (slot < 3 && window.misses[slot] < (slot === 0 ? 3 : 1)) {
          window.misses[slot]++;
          return;
        }
      }
      return draw.call(this, video, ...args);
    };
  });
  await reply(page, 'preview', {src: '/pattern.mp4', elapsed: 2000, size: 2400000});
  await page.waitForFunction(() => document.querySelectorAll('#record-thumbnails canvas').length === 8);
  assert.deepEqual(await page.evaluate(() => window.misses), [3, 1, 1]);
  assert.ok(await page.evaluate(() => [...document.querySelectorAll('#record-thumbnails canvas')]
    .every(c => c.getContext('2d').getImageData(80, 45, 1, 1).data[3] === 255)));
  await shot(page, 'preview');
  assert.equal(await page.inputValue('#record-speed'), '1');
  await page.selectOption('#record-speed', {label: '0.25×'});
  await click(page, 'mute');
  assert.ok(await page.evaluate(() => document.querySelector('video').muted));
  await page.keyboard.press('Space');
  await page.waitForFunction(() => document.querySelector('video').currentTime > 0);
  assert.equal(await page.evaluate(() => document.querySelector('video').playbackRate), 0.25);
  await click(page, 'send');
  assert.equal((await last(page)).action, 'send');
  await page.keyboard.press('Space');
  assert.ok(await page.evaluate(() => document.querySelector('video').paused));
  const stopped = await page.evaluate(() => document.querySelector('video').currentTime);
  await reply(page, 'sending');
  await reply(page, 'preview');
  assert.equal(await page.evaluate(() => document.querySelector('video').currentTime), stopped);
  assert.equal(await page.evaluate(() => document.querySelector('video').playbackRate), 0.25);
  assert.equal(await page.locator('#record-thumbnails canvas').count(), 8);
  await click(page, 'play');
  await click(page, 'halt');
  await page.selectOption('#record-speed', '1.25');
  assert.equal(await page.evaluate(() => document.querySelector('video').playbackRate), 1.25);
  await page.click('#record-timeline input', {position: {x: 380, y: 4}});
  const time = await page.evaluate(() => document.querySelector('video').currentTime);
  assert.ok(time > .8 && time < 1.2);
  await click(page, 'discard');
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(() => document.querySelector('video').currentTime), time);
  await page.mouse.click(1, 1);
  assert.equal((await last(page)).edge, 4);
  await page.setViewportSize({width: 460, height: 332});
  await reply(page, '', {kind: 'locale', locale: 'en-US', theme: 'frost'});
  await click(page, 'copy');
  await reply(page, 'saving');
  assert.ok(await page.isHidden('#record-save-error'));
  await reply(page, 'preview', {copied: true});
  assert.ok(await page.isHidden('#record-save-error'));
  assert.equal(await page.evaluate(() => document.querySelector('video').currentTime), time);
  await shot(page, 'preview-compact');
  assert.ok((await page.locator('#record-player').boundingBox()).height > 100);
}

test('recording UI with the actual capture bridge and synthetic input', {
  skip: (!modulePath || !executablePath) && 'Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE',
}, async t => {
  const {chromium} = await import(pathToFileURL(modulePath).href);
  const browser = await chromium.launch({executablePath, headless: true, chromiumSandbox: true, args: ['--mute-audio']});
  try {
    const edit = async page => {
      await setup(page, 'edit');
      assert.equal(await page.locator('[data-action=record]').count(), 0);
    };
    for (const run of [edit, controls, animated, recover, countdown, delayedStart, previewDialog, sendRecording, movie]) await t.test(run.name, {
      skip: run === movie && !pattern && 'Set ASTERHAND_RECORD_MP4 to the synthetic MP4 from tests/recording',
    }, async () => {
      const page = await browser.newPage({viewport: full});
      page.setDefaultTimeout(5000);
      const errors = [];
      page.on('pageerror', e => errors.push(e.message));
      page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
      try {
        await run(page);
      } finally {
        await page.close();
        assert.deepEqual(errors, []);
      }
    });
  } finally {
    await browser.close();
  }
});
