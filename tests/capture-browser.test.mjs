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
const web = new URL('../web/', import.meta.url);
const csp = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self' blob:";

const fixture = `
import {mountEditor} from './capture.mjs';
import {setLocale} from './i18n.mjs';

const params = new URLSearchParams(location.search);
const mode = params.get('mode');
const canvas = document.createElement('canvas');
canvas.width = mode === 'edit' ? 300 : window.desktop?.width ?? 960;
canvas.height = mode === 'edit' ? 200 : window.desktop?.height ?? 640;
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
  monitors: [{x: -240, y: -100, width: 960, height: 640, dragX: 4, dragY: 6}],
  ...(params.has('windows') ? {
    cursor: {x: 112, y: 115},
    windows: [
      {x: 0, y: 590, width: 960, height: 50, taskbar: true},
      {x: 180, y: 90, width: 590, height: 240},
      {x: 70, y: 60, width: 530, height: 560},
    ],
  } : window.desktop),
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

async function setup(page, mode, canvas = false, windows = false) {
  await page.route('**/*', async route => {
    const file = new URL(route.request().url()).pathname.slice(1);
    if (file === 'web/sharedassets/i18n-runtime.mjs' || file === 'web/sharedassets/tokens.css') {
      const body = await readFile(new URL(file.slice('web/'.length), web));
      const type = file.endsWith('.css') ? 'text/css' : 'text/javascript';
      return route.fulfill({body, contentType: type + '; charset=utf-8', headers: {'Content-Security-Policy': csp}});
    }
    if (!/^(?:capture[-a-z]*|i18n(?:-catalog)?)\.(?:html|css|mjs)$/.test(file)) return route.abort();
    const type = {html: 'text/html', css: 'text/css', mjs: 'text/javascript'}[file.split('.')[1]];
    const body = file === 'capture-bridge.mjs' ? fixture : await readFile(new URL(file, assets));
    await route.fulfill({body, contentType: type + '; charset=utf-8', headers: {'Content-Security-Policy': csp}});
  });
  await page.goto('http://capture.test/capture.html?mode=' + mode + (canvas ? '&canvas' : '') + (windows ? '&windows' : ''));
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
  await page.mouse.click(400, 240, {button: 'right'});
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

async function windowClick(page) {
  await setup(page, 'screen', true, true);
  const frame = page.locator('#frame');
  const back = {x: 70, y: 60, width: 530, height: 560};
  const front = {x: 180, y: 90, width: 590, height: 240};
  assert.deepEqual(await frame.boundingBox(), back);
  assert.equal(await page.locator('#instruction').innerText(), '单击确认 · 拖动框选');
  assert.equal(await page.locator('#readout b').textContent(), '#FF8000');
  assert.equal(await page.locator('#handles').isHidden(), true);
  assert.equal(await page.locator('#dock').isHidden(), true);
  await page.keyboard.press('Enter');
  await page.keyboard.press('Control+c');
  await page.keyboard.press('ArrowRight');
  assert.deepEqual(await page.evaluate(() => window.results), []);
  await page.mouse.move(280, 220);
  await page.waitForFunction(() => document.querySelector('#frame').offsetLeft === 180);
  assert.deepEqual(await frame.boundingBox(), front);
  // The down position wins even if a small tremor crosses a window edge.
  await page.mouse.move(179, 120);
  await page.mouse.down();
  await page.mouse.move(182, 125);
  await page.mouse.up();
  assert.deepEqual(await frame.boundingBox(), back);
  assert.equal(await page.locator('#handles').isVisible(), true);
  assert.equal(await page.locator('#dock').isVisible(), true);
  assert.deepEqual(await page.evaluate(() => window.results), []);
  await page.mouse.move(400, 150);
  await click(page, 'pen');
  await page.mouse.click(340, 200);
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page), {action: 'copy', ...back});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(270, 140)), [255, 65, 65, 255]);
  // The front window's test pattern is still present inside the rear crop.
  assert.deepEqual(await page.evaluate(() => window.pixelAt(110, 60)), [255, 255, 255, 255]);
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+z');
  assert.deepEqual(await frame.boundingBox(), back);
}

async function windowChat(page) {
  await setup(page, 'chat', false, true);
  await page.mouse.move(130, 600); // Taskbar over the rear window.
  await page.waitForFunction(() => document.querySelector('#frame').offsetHeight === 640);
  assert.equal(await page.locator('#dock').isHidden(), true);
  await page.mouse.click(850, 200); // Desktop.
  assert.equal(await page.locator('#dock').isHidden(), true);
  await page.mouse.click(325, 140);
  assert.deepEqual(await page.evaluate(() => window.results), []);
  assert.equal(await page.locator('#target').textContent(), 'Demo (A) · Draft');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'append', x: 180, y: 90, width: 590, height: 240});
}

async function rightClickCancel(page) {
  await setup(page, 'screen', true, true);
  await page.mouse.click(280, 220, {button: 'middle'});
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await page.mouse.down({button: 'right'});
  assert.equal(await page.evaluate(() => window.cancels), 1);
  await page.mouse.up({button: 'right'});
  assert.equal(await page.evaluate(() => window.cancels), 1);
  assert.equal(await page.locator('#dock').isHidden(), true);
  assert.deepEqual(await page.evaluate(() => window.results), []);
}

async function rightClickChat(page) {
  await setup(page, 'chat');
  await page.mouse.move(100, 100);
  await page.mouse.down();
  await page.mouse.move(500, 300);
  await page.mouse.down({button: 'right'});
  await page.mouse.up({button: 'right'});
  await page.mouse.up();
  assert.equal(await page.locator('#dock').isHidden(), true);
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await drag(page, [100, 100], [880, 355]);
  await click(page, 'more');
  await page.mouse.click(250, 200, {button: 'right'});
  assert.equal(await page.locator('#options').isHidden(), true);
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await page.mouse.click(250, 200, {button: 'right'});
  assert.equal(await page.evaluate(() => window.cancels), 1);
  assert.deepEqual(await page.evaluate(() => window.results), []);
}

async function taskbarScreens(page) {
  await page.addInitScript(() => {
    window.desktop = {
      monitors: [
        {x: -240, y: -100, width: 400, height: 500, dragX: 4, dragY: 4, dpi: 96},
        {x: 160, y: 0, width: 560, height: 540, dragX: 6, dragY: 6, dpi: 144},
      ],
      cursor: {x: 8, y: 200},
      windows: [
        {x: 0, y: 0, width: 30, height: 500, taskbar: true},
        {x: 400, y: 595, width: 560, height: 45, taskbar: true},
        {x: 30, y: 0, width: 370, height: 500},
        {x: 430, y: 200, width: 500, height: 230},
      ],
    };
  });
  await setup(page, 'screen', true);
  const frame = page.locator('#frame');
  assert.deepEqual(await frame.boundingBox(), {x: 0, y: 0, width: 400, height: 500});
  await page.mouse.move(180, 200);
  await page.waitForFunction(() => document.querySelector('#frame').offsetLeft === 30);
  assert.deepEqual(await frame.boundingBox(), {x: 30, y: 0, width: 370, height: 500});
  await page.mouse.move(640, 615);
  await page.waitForFunction(() => document.querySelector('#frame').offsetLeft === 400);
  assert.deepEqual(await frame.boundingBox(), {x: 400, y: 100, width: 560, height: 540});
  await page.mouse.click(640, 615);
  assert.equal(await page.locator('#dock').isVisible(), true);
  assert.deepEqual(await page.evaluate(() => window.results), []);
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 400, y: 100, width: 560, height: 540});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(559, 539)), [23, 48, 72, 255]);
}

async function taskbarDrag(page) {
  await setup(page, 'chat', false, true);
  await drag(page, [350, 610], [580, 355]);
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'append', x: 350, y: 355, width: 230, height: 255});
}

async function windowDrag(page) {
  await setup(page, 'screen', false, true);
  await page.mouse.move(350, 135);
  await page.mouse.down();
  await page.mouse.move(430, 149);
  await page.mouse.move(350, 135);
  await page.mouse.up();
  assert.equal(await page.locator('#dock').isHidden(), true);
  await page.mouse.down();
  await page.keyboard.press('Escape');
  await page.mouse.up();
  assert.equal(await page.locator('#dock').isHidden(), true);
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await page.mouse.down();
  await page.evaluate(() => {
    const move = new PointerEvent('pointermove', {bubbles: true, pointerId: 1, clientX: 350, clientY: 135});
    move.getCoalescedEvents = () => [{clientX: 362, clientY: 148}, move];
    document.querySelector('#surface').dispatchEvent(move);
  });
  await page.mouse.up();
  assert.equal(await page.locator('#dock').isHidden(), true);
  await drag(page, [370, 155], [80, 435]);
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 80, y: 155, width: 290, height: 280});
}

async function preciseDrag(page) {
  await setup(page, 'screen', true, true);
  await page.keyboard.down('Shift');
  await drag(page, [281, 110], [282, 111]);
  await page.keyboard.up('Shift');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 281, y: 110, width: 1, height: 1});
}

async function fractionalClick(page) {
  await page.addInitScript(() => {
    window.desktop = {
      width: 2560, height: 1440,
      monitors: [{x: -240, y: -100, width: 2560, height: 1440, dragX: 6, dragY: 6, dpi: 144}],
      cursor: {x: 1500, y: 450},
      windows: [
        {x: 0, y: 0, width: 1500, height: 1440},
        {x: 1500, y: 0, width: 1060, height: 1440},
      ],
    };
  });
  await setup(page, 'screen', true);
  const size = page.locator('#dimensions');
  assert.equal(await size.textContent(), '1060 × 1440 px');
  await page.mouse.click(1000, 300);
  assert.equal(await size.textContent(), '1060 × 1440 px');
  await page.keyboard.press('Enter');
  assert.deepEqual(await result(page), {action: 'copy', x: 1500, y: 0, width: 1060, height: 1440});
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
  await page.mouse.click(310, 303, {button: 'right'});
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await page.keyboard.press('Control+s');
  await page.keyboard.press('Enter');
  await page.evaluate(() => window.release());
  assert.deepEqual(await result(page, 2), {action: 'copy', x: 106, y: 110, width: 801, height: 501});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(500, 193)), [23, 48, 72, 255]);
  assert.equal(await page.evaluate(() => window.results.length), 2);
}

async function edit(page) {
  await setup(page, 'edit');
  await page.mouse.click(480, 320, {button: 'right'});
  assert.equal(await page.evaluate(() => window.cancels), 0);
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

async function markTransformScreen(page) {
  await setup(page, 'screen', true);
  await drag(page, [120, 80], [760, 480]);

  // Draw rectangle; handles stay hidden until selected, hollow interior does not select.
  await click(page, 'rectangle');
  await drag(page, [220, 160], [340, 240]);
  assert.equal(await page.locator('#mark-selection').isHidden(), true);
  await page.mouse.click(280, 200);
  assert.equal(await page.locator('#mark-selection').isHidden(), true);

  // Click rectangle border -> 8 handles appear; drag border (away from n midpoint handle) to move.
  await page.mouse.click(250, 160);
  assert.equal(await page.locator('#mark-selection').isVisible(), true);
  assert.equal(await page.locator('#mark-box').isVisible(), true);
  assert.equal(await page.locator('#mark-handles i:visible').count(), 8);
  await drag(page, [250, 160], [310, 190]);
  const boxMoved = await page.locator('#mark-box').boundingBox();
  assert.ok(Math.abs(boxMoved.x - 280) <= 2 && Math.abs(boxMoved.y - 190) <= 2);
  // Resize east handle wider (+40) and south handle shorter (-30).
  await drag(page, [boxMoved.x + boxMoved.width, boxMoved.y + boxMoved.height / 2],
    [boxMoved.x + boxMoved.width + 40, boxMoved.y + boxMoved.height / 2]);
  await drag(page, [boxMoved.x + (boxMoved.width + 40) / 2, boxMoved.y + boxMoved.height],
    [boxMoved.x + (boxMoved.width + 40) / 2, boxMoved.y + boxMoved.height - 30]);
  const boxResized = await page.locator('#mark-box').boundingBox();
  assert.ok(Math.abs(boxResized.width - 160) <= 2 && Math.abs(boxResized.height - 50) <= 2);

  // Drag rectangle partially outside left crop border (infinite plane): clipped in PNG, restored on crop expand.
  await drag(page, [boxResized.x + 30, boxResized.y], [80, boxResized.y]);
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page), {action: 'copy', x: 120, y: 80, width: 640, height: 400});
  // Visible segment inside crop is red, no handles leak into exported PNG.
  assert.deepEqual(await page.evaluate(() => window.pixelAt(10, 110)), [255, 65, 65, 255]);
  assert.deepEqual(await page.evaluate(() => window.pixelAt(10, 135)), [23, 48, 72, 255]);
  // Expand crop leftward -> previously clipped part of rectangle becomes visible in exported PNG.
  await drag(page, [120, 280], [60, 280]);
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page, 2), {action: 'copy', x: 60, y: 80, width: 700, height: 400});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(20, 110)), [255, 65, 65, 255]);
  // Undo crop expand, then undo move-out -> back inside crop.
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+z');
  const boxUndone = await page.locator('#mark-box').boundingBox();
  assert.ok(Math.abs(boxUndone.x - 280) <= 2);
  await page.keyboard.press('Control+Shift+z');
  const boxRedone = await page.locator('#mark-box').boundingBox();
  assert.ok(boxRedone.x < 120);

  // Esc clears mark selection without cancelling editor; Delete/Backspace deletes with undo/redo.
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('#mark-selection').isHidden(), true);
  assert.equal(await page.evaluate(() => window.cancels), 0);
  await page.keyboard.press('Control+z');
  assert.equal(await page.locator('#mark-selection').isVisible(), true);
  await page.keyboard.press('Delete');
  assert.equal(await page.locator('#mark-selection').isHidden(), true);
  await page.keyboard.press('Control+z');
  assert.equal(await page.locator('#mark-selection').isVisible(), true);
  await page.keyboard.press('Backspace');
  assert.equal(await page.locator('#mark-selection').isHidden(), true);

  // Ellipse: draw, select (8 handles), stretch height.
  await click(page, 'ellipse');
  await drag(page, [220, 160], [340, 240]);
  await page.mouse.click(280, 160);
  assert.equal(await page.locator('#mark-handles i:visible').count(), 8);
  await drag(page, [280, 160], [280, 130]);
  const ellipseBox = await page.locator('#mark-box').boundingBox();
  assert.ok(Math.abs(ellipseBox.height - 110) <= 2);

  // Arrow: draw, select (no box, 2 endpoint handles), move shaft and adjust end handle.
  await click(page, 'arrow');
  await drag(page, [420, 200], [540, 200]);
  await page.mouse.click(480, 200);
  assert.equal(await page.locator('#mark-box').isHidden(), true);
  assert.equal(await page.locator('#mark-handles i:visible').count(), 2);
  await drag(page, [480, 200], [480, 260]);
  await drag(page, [540, 260], [640, 260]);
  await page.keyboard.press('Control+c');
  assert.equal((await result(page, 3)).action, 'copy');
  assert.deepEqual(await page.evaluate(() => window.pixelAt(510, 180)), [255, 65, 65, 255]);

  // Text: insert, commit, move, corner-resize font, double-click re-edit shows scaled font.
  await click(page, 'text');
  await page.mouse.click(200, 320);
  const input = page.locator('textarea');
  await input.fill('ScaleMe');
  await page.mouse.click(680, 420);
  await page.mouse.click(220, 330);
  assert.equal(await page.locator('#mark-handles i:visible').count(), 4);
  const textBox1 = await page.locator('#mark-box').boundingBox();
  await drag(page, [textBox1.x + textBox1.width / 2, textBox1.y + textBox1.height / 2],
    [textBox1.x + textBox1.width / 2 + 40, textBox1.y + textBox1.height / 2 + 20]);
  const textBox2 = await page.locator('#mark-box').boundingBox();
  assert.ok(textBox2.x > textBox1.x + 30);
  await drag(page, [textBox2.x + textBox2.width, textBox2.y + textBox2.height],
    [textBox2.x + textBox2.width * 2, textBox2.y + textBox2.height * 2]);
  const textBox3 = await page.locator('#mark-box').boundingBox();
  assert.ok(textBox3.height > textBox2.height + 10);
  await page.mouse.dblclick(textBox3.x + 15, textBox3.y + 15);
  assert.equal(await input.isVisible(), true);
  assert.ok(parseInt(await input.evaluate(n => n.style.fontSize), 10) > 20);
  await page.keyboard.press('Escape');

  // Pen and mosaic still paint over existing shapes without hijacking selection.
  await click(page, 'pen');
  await page.mouse.click(280, 130);
  assert.equal(await page.locator('#mark-selection').isHidden(), true);
}

async function markTransformEditRotated(page) {
  await setup(page, 'edit');
  await click(page, 'rectangle');
  const frame = await page.locator('#drawing').boundingBox();
  await drag(page, [frame.x + 40, frame.y + 40], [frame.x + 120, frame.y + 90]);
  await click(page, 'rotate');
  // Click on the rotated rectangle border and stretch its visual north edge upward.
  const rotCanvas = await page.locator('#drawing').boundingBox();
  // After 90 deg CW rotation of 300x200 -> 200x300, source [40..120]x[40..90] sits at [110..160]x[40..120].
  const sx = rotCanvas.width / 200;
  const sy = rotCanvas.height / 300;
  const northX = rotCanvas.x + 135 * sx;
  const northY = rotCanvas.y + 40 * sy;
  await page.mouse.click(northX, northY);
  assert.equal(await page.locator('#mark-selection').isVisible(), true);
  assert.equal(await page.locator('#mark-handles i:visible').count(), 8);
  const before = await page.locator('#mark-box').boundingBox();
  await drag(page, [before.x + before.width / 2, before.y], [before.x + before.width / 2, before.y - 20 * sy]);
  const after = await page.locator('#mark-box').boundingBox();
  assert.ok(after.height > before.height + 10);
  await page.keyboard.press('Control+c');
  assert.deepEqual(await result(page), {action: 'copy', x: 0, y: 0, width: 200, height: 300});
  assert.deepEqual(await page.evaluate(() => window.pixelAt(135, 20)), [255, 65, 65, 255]);
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+c');
  assert.equal((await result(page, 2)).action, 'copy');
  // In the 90 deg CW rotated synthetic fixture, y in [0..100] is the #83c1a0 band.
  assert.deepEqual(await page.evaluate(() => window.pixelAt(135, 20)), [131, 193, 160, 255]);
}

test('capture UI renders and exports synthetic pixels under the editor CSP', {
  skip: (!modulePath || !executablePath) && 'Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE',
}, async t => {
  const {chromium} = await import(pathToFileURL(modulePath).href);
  const browser = await chromium.launch({executablePath, headless: true, chromiumSandbox: true});
  try {
    const cases = [screen, screenCanvas, chat, edit, edge, windowClick, windowChat, windowDrag, preciseDrag,
      fractionalClick, taskbarScreens, taskbarDrag, rightClickCancel, rightClickChat,
      markTransformScreen, markTransformEditRotated];
    for (const run of cases) await t.test(run.name, async () => {
      const page = await browser.newPage(run === fractionalClick
        ? {viewport: {width: 1707, height: 960}, deviceScaleFactor: 1.5}
        : {viewport: {width: 960, height: 640}});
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
