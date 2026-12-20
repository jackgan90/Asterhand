// Opt in with ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE.
// Only synthetic pixels and a memory-only output callback are used.
import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile, mkdir} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';

const modulePath = process.env.ASTERHAND_PLAYWRIGHT_MODULE;
const executablePath = process.env.ASTERHAND_BROWSER_EXECUTABLE;
const screenshots = process.env.ASTERHAND_CAPTURE_OUTPUT;
const assets = new URL('../internal/quickinput/assets/', import.meta.url);
const csp = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self' blob:";

const fixture = `
import {mountEditor} from './capture.mjs';
import {setLocale} from './i18n.mjs';

const params = new URLSearchParams(location.search);
const mode = params.get('mode');
const canvas = document.createElement('canvas');
canvas.width = mode === 'edit' ? 300 : 960;
canvas.height = mode === 'edit' ? 200 : 640;
const ctx = canvas.getContext('2d');
ctx.fillStyle = '#173048';
ctx.fillRect(0, 0, canvas.width, canvas.height);
ctx.fillStyle = '#83c1a0';
ctx.fillRect(0, 0, 100, canvas.height);
ctx.fillStyle = '#ff8000';
ctx.fillRect(100, 100, 32, 32);
ctx.fillStyle = '#000000';
ctx.fillRect(132, 100, 100, 40);
ctx.fillStyle = '#ffffff';
for (let i = 132; i < 232; i += 2) ctx.fillRect(i, 100, 1, 40);
if (mode === 'edit') ctx.clearRect(0, 0, 8, 8);
const image = params.has('canvas') ? canvas : new Image();
if (image !== canvas) {
  image.src = URL.createObjectURL(await new Promise(resolve => canvas.toBlob(resolve)));
  await image.decode();
}
setLocale('zh-CN');
window.results = [];
window.cancels = 0;
const editor = await mountEditor({
  image, mode, x: -240, y: -100,
  monitors: [{x: -240, y: -100, width: 960, height: 640}],
  label: 'Demo (A) · Draft',
  cancel: () => window.cancels++,
  output: async (action, blob, origin) => {
    if (window.blockOutput) await new Promise(resolve => { window.release = resolve; });
    const bitmap = await createImageBitmap(blob);
    const result = document.createElement('canvas');
    result.width = bitmap.width;
    result.height = bitmap.height;
    const ctx = result.getContext('2d');
    ctx.drawImage(bitmap, 0, 0);
    bitmap.close();
    window.pixelAt = (x, y) => Array.from(ctx.getImageData(x, y, 1, 1).data);
    window.results.push({action, ...origin, width: result.width, height: result.height});
    throw new DOMException('', 'AbortError');
  },
});
window.appearance = () => {
  setLocale('en-US');
  document.documentElement.dataset.theme = 'frost';
  editor.appearance();
};
window.loaded = true;
`;

async function setup(page, mode, canvas = false) {
  await page.route('**/*', async route => {
    const file = new URL(route.request().url()).pathname.slice(1);
    if (!/^(?:capture[-a-z]*|i18n(?:-catalog)?)\.(?:html|css|mjs)$/.test(file)) return route.abort();
    const type = {html: 'text/html', css: 'text/css', mjs: 'text/javascript'}[file.split('.')[1]];
    const body = file === 'capture-bridge.mjs' ? fixture : await readFile(new URL(file, assets));
    await route.fulfill({body, contentType: type + '; charset=utf-8', headers: {'Content-Security-Policy': csp}});
  });
  await page.goto('http://capture.test/capture.html?mode=' + mode + (canvas ? '&canvas' : ''));
  await page.waitForFunction(() => window.loaded, undefined, {timeout: 4000});
}

async function screenshot(page, name) {
  if (!screenshots) return;
  await mkdir(screenshots, {recursive: true});
  await page.screenshot({path: path.join(screenshots, name + '.png')});
}

const button = (page, key) => page.locator('[data-action="' + key + '"]');
const click = (page, key) => button(page, key).click({timeout: 2500});

async function drag(page, from, to) {
  await page.mouse.move(...from);
  await page.mouse.down();
  await page.mouse.move(...to, {steps: 4});
  await page.mouse.up();
}

async function result(page, n = 1) {
  await page.waitForFunction(count => window.results.length >= count, n, {timeout: 3000});
  return page.evaluate(() => window.results.at(-1));
}

async function screen(page, canvas = false) {
  await setup(page, 'screen', canvas);
  await page.mouse.move(102, 111);
  await page.locator('#lens').waitFor({timeout: 2500});
  assert.equal(await page.locator('#readout b').textContent(), '#FF8000');
  assert.equal(await page.locator('#readout span').textContent(), '-138, 11');
  await screenshot(page, canvas ? 'canvas-lens' : 'lens');
  await drag(page, [680, 390], [100, 60]);
  await click(page, 'mosaic');
  await drag(page, [148, 112], [210, 112]);
  await click(page, 'arrow');
  await click(page, 'solid');
  await drag(page, [250, 220], [430, 220]);
  await click(page, 'pen');
  await page.mouse.click(180, 112);
  await screenshot(page, canvas ? 'canvas-paint' : 'paint');
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page), {action: 'copy', x: 100, y: 60, width: 580, height: 330});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(0, 50)), [255, 128, 0, 255]);
  assert.deepEqual(await page.evaluate(() => window.pixelAt(56, 52)), [128, 128, 128, 255]);
  assert.deepEqual(await page.evaluate(() => window.pixelAt(80, 52)), [255, 65, 65, 255]);
  assert.deepEqual(await page.evaluate(() => window.pixelAt(200, 160)), [255, 65, 65, 255]);
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+s');
  assert.equal((await result(page, 2)).action, 'save');
  assert.deepEqual(await page.evaluate(() => window.pixelAt(80, 52)), [128, 128, 128, 255]);
  await page.keyboard.press('Control+Shift+z');
  await drag(page, [100, 60], [130, 80]);
  await page.keyboard.press('Control+t');
  assert.deepEqual(await result(page, 3), {action: 'pin', x: 130, y: 80, width: 550, height: 310});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(50, 32)), [255, 65, 65, 255]);
  await click(page, 'more');
  await click(page, 'choose');
  assert.equal((await result(page, 4)).action, 'choose');
}

async function screenCanvas(page) {
  await screen(page, true);
}

async function chat(page) {
  await setup(page, 'chat');
  await drag(page, [100, 100], [880, 355]);
  assert.equal(await page.locator('#target').textContent(), 'Demo (A) · Draft');
  await click(page, 'text');
  await page.mouse.click(150, 170);
  const input = page.locator('textarea');
  await input.fill('示例');
  await page.keyboard.press('Enter');
  await page.keyboard.insertText('Second');
  await page.keyboard.press('Control+a');
  const selected = await input.evaluate(n => [n.selectionStart, n.selectionEnd]);
  await page.evaluate(() => window.appearance());
  assert.equal(await input.inputValue(), '示例\nSecond');
  assert.deepEqual(await input.evaluate(n => [n.selectionStart, n.selectionEnd]), selected);
  assert.equal(await button(page, 'append').textContent(), 'Add to current draft');
  await input.dispatchEvent('compositionstart');
  await page.keyboard.press('Escape');
  assert.equal(await input.isVisible(), true);
  await input.dispatchEvent('compositionend');
  await click(page, 'bold');
  assert.equal(await input.isVisible(), true);
  const range = page.locator('#style-tools input').first();
  await range.focus();
  await page.keyboard.press('ArrowRight');
  assert.equal(await input.evaluate(n => n.style.fontSize), '17px');
  await input.focus();
  const border = await page.locator('#writing').boundingBox();
  await drag(page, [border.x + 1, border.y + 1], [border.x + 31, border.y + 11]);
  assert.equal((await page.locator('#writing').boundingBox()).x, border.x + 30);
  await screenshot(page, 'text-frost');
  await click(page, 'ellipse');
  await drag(page, [350, 160], [480, 270]);
  await click(page, 'rectangle');
  await drag(page, [510, 160], [630, 270]);
  await click(page, 'rectangle');
  await page.mouse.dblclick(186, 186);
  assert.equal(await input.inputValue(), '示例\nSecond');
  await input.fill('cancelled replacement');
  await page.keyboard.press('Escape');
  await click(page, 'append');
  assert.equal((await result(page)).action, 'append');
  assert.equal(await page.evaluate(() => {
    for (let x = 80; x < 145; x++) for (let y = 81; y < 120; y++) if (window.pixelAt(x,y)[0] > 128) return true;
    return false;
  }), true);
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(() => window.cancels), 1);
}

async function edge(page) {
  await setup(page, 'screen');
  await drag(page, [905, 610], [906, 611]);
  assert.equal(await page.locator('#dimensions').textContent(), '1 × 1 px');
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 906, y: 610, width: 1, height: 1});
  const dock = await page.locator('#dock').boundingBox();
  assert.ok(dock.x + dock.width <= 960 && dock.y + dock.height <= 640);
  const grip = await page.locator('#grip').boundingBox();
  await drag(page, [grip.x + 3, grip.y + 2], [15, 15]);
  assert.ok((await page.locator('#dock').boundingBox()).y < 20);
  await page.mouse.move(892, 596);
  await page.mouse.down();
  await page.mouse.move(100, 100);
  await page.keyboard.press('Escape');
  await page.mouse.up();
  assert.equal(await page.locator('#dimensions').textContent(), '1 × 1 px');
  await drag(page, [892, 596], [92, 96]);
  await click(page, 'pen');
  await page.mouse.move(810, 303);
  await page.mouse.wheel(0, -100);
  await page.waitForFunction(() => document.querySelector('#style-tools input').value === '3');
  await page.mouse.down();
  await page.mouse.move(310, 303);
  await page.keyboard.press('Escape');
  await page.mouse.up();
  await page.evaluate(() => { window.blockOutput = true; });
  await page.keyboard.press('Control+c');
  await page.waitForFunction(() => window.release !== undefined);
  await page.keyboard.press('Control+s');
  await page.keyboard.press('Enter');
  await page.evaluate(() => window.release());
  assert.deepEqual(await result(page, 2), {action: 'copy', x: 106, y: 110, width: 801, height: 501});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(500, 193)), [23, 48, 72, 255]);
  assert.equal(await page.evaluate(() => window.results.length), 2);
}

async function edit(page) {
  await setup(page, 'edit');
  await click(page, 'rotate');
  await click(page, 'crop');
  const frame = await page.locator('#frame').boundingBox();
  assert.equal(frame.width, 200);
  assert.equal(frame.height, 300);
  await drag(page, [frame.x, frame.y], [frame.x + 50, frame.y + 20]);
  await screenshot(page, 'crop');
  await page.keyboard.press('Escape');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 0, y: 0, width: 200, height: 300});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(199, 0)), [0, 0, 0, 0]);
  assert.deepEqual(await page.evaluate(() => window.pixelAt(95, 104)), [255, 128, 0, 255]);
  await click(page, 'crop');
  await drag(page, [frame.x, frame.y], [frame.x + 50, frame.y + 20]);
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page, 2), {action: 'copy', x: 20, y: 0, width: 150, height: 280});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(45, 84)), [255, 128, 0, 255]);
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page, 3), {action: 'copy', x: 0, y: 0, width: 200, height: 300});
}

test('capture UI renders and exports synthetic pixels under the editor CSP', {
  skip: (!modulePath || !executablePath) && 'Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE',
}, async t => {
  const {chromium} = await import(pathToFileURL(modulePath).href);
  const browser = await chromium.launch({executablePath, headless: true, chromiumSandbox: true});
  try {
    for (const run of [screen, screenCanvas, chat, edit, edge]) await t.test(run.name, async () => {
      const page = await browser.newPage({viewport: {width: 960, height: 640}});
      page.setDefaultTimeout(4000);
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
