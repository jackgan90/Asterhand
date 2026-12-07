import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import {setImmediate as nextTick} from 'node:timers/promises';
import {parsePdfPageSpec, summarizeToolCall, validateToolDisplaySpec, MAX_SUMMARY_BYTES} from '../internal/executor/chatbridge/tool-display.mjs';
import {normalizePDFArgs, normalizeImageArgs} from '../internal/executor/workspaceplugin/media-normalize.mjs';
import {callScope, createTracker, fileClient} from '../internal/executor/workspaceplugin/files.mjs';
import {createMediaTools, formatMediaResult, runTrackedImageEncode} from '../internal/executor/workspaceplugin/media.mjs';
import {classifyGroupState, formatGroupSummary} from '../internal/quickinput/assets/chat-tool-group.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const mediaCoordinator = {
  runTool(_name, id, _args, signal, execute) {
    return execute({id, signal, tracker: createTracker()});
  },
};

test('PDF page ranges validate every segment and expand only the selected unique pages', () => {
  assert.deepEqual(parsePdfPageSpec('1-99999', 3), {pages: [1, 2, 3], pagesTruncated: true, label: '1-99999'});
  assert.deepEqual(parsePdfPageSpec('2-3, 2, 7, 3, 8', 4), {pages: [2, 3, 7, 8], pagesTruncated: false, label: '2-3,2,7,3,8'});
  assert.deepEqual(parsePdfPageSpec('100000', 1).pages, [100000]);
  for (const bad of ['1-99999,wrong', '1-99999,100001', '6-2', '1.5', '0', '1,,2', '1,'.repeat(51)]) {
    assert.equal(parsePdfPageSpec(bad, 1), null, bad);
  }
  assert.deepEqual(normalizePDFArgs({file_path: 'docs\\notes.pdf', pages: '3-8', max_pages: 2, max_chars: 500}, path.posix.normalize),
    {path: 'docs/notes.pdf', pages: [3, 4], pagesTruncated: true, mode: 'auto', maxPages: 2, maxChars: 500});
  assert.throws(() => normalizePDFArgs({path: 'notes.pdf', password: 'synthetic'}, path.posix.normalize), {code: 'invalid_request'});
});

test('media normalization keeps unique workspace and host paths in order for batch sealing', () => {
  const disk = process.platform === 'win32' ? 'C:' : '';
  const {resolveReadPath, relative} = fileClient({
    workspace: disk + '/workspace', userHome: disk + '/user', endpoint: 'http://127.0.0.1/', token: 'fixture', policy: 'fixture',
  });
  const args = {file_path: 'a\\A.PNG', paths: ['a/a.png', './b.png', '~/c.gif', disk + '/user/C.GIF', '../d.bmp'], detail: 'low', max_side: 256};
  const result = normalizeImageArgs(args, resolveReadPath);
  assert.deepEqual(result, {paths: ['a/A.PNG', 'b.png', disk + '/user/c.gif', disk + '/d.bmp'], detail: 'low', maxSide: 256, byteCap: 307200});
  assert.deepEqual(callScope('read_image', args, relative, resolveReadPath).targets, result.paths.map(path => ({path})));
  assert.equal(callScope('read_pdf', {path: '~\\docs.pdf'}, relative, resolveReadPath).path, disk + '/user/docs.pdf');
  for (const value of ['//server/images/test.png', '\\\\?\\C:\\outside.png', 'https://remote/test.png', 'data:image/png;base64,AAAA', 'C:\\outside.png:stream']) {
    assert.throws(() => normalizeImageArgs({path: value}, resolveReadPath), {code: 'invalid_path'});
  }
  assert.throws(() => normalizeImageArgs({paths: ['a', 'b', 'c', 'd', 'e']}, path.posix.normalize), {code: 'batch_limit'});
});

test('media activity summaries discard URLs and their query parameters', () => {
  for (const value of [
    'https://example.com/report.pdf?token=secret',
    'file:/report.pdf',
    'data:application/pdf;base64,secret',
    'x:a?token=secret',
    'x://host/report.pdf?token=secret',
    './https://host/report.pdf?token=secret',
  ]) {
    for (const tool of ['read_pdf', 'read_image', 'read_file']) {
      const args = tool === 'read_image' ? {path: value, paths: [value]} : {path: value};
      assert.equal(summarizeToolCall(tool, args, 'C:/workspace'), '', tool);
    }
  }
});

test('media activity summaries bound text and show basename for paths outside the workspace', () => {
  const {read_pdf: pdf, read_image: image} = Object.fromEntries(createMediaTools(null, null, false, {}).map(tool => [tool.name, tool]));
  assert.equal(validateToolDisplaySpec(pdf).ok, true);
  assert.equal(validateToolDisplaySpec(image).ok, true);
  assert.equal(validateToolDisplaySpec({...image, parameters: {properties: {path: {}, paths: {type: 'string'}}}}).ok, false);
  assert.equal(summarizeToolCall('read_pdf', {path: 'docs/report.pdf', pages: '1-5'}), 'docs/report.pdf (p.1-5)');
  const summary = summarizeToolCall('read_image', {path: 'a.png', paths: ['A.png', 'b.png', 'c.png', 'd.png', 'C:/outside/secret.png']}, 'C:/workspace');
  assert.equal(summary, 'a.png, b.png, c.png (+2)');
  assert.equal(summarizeToolCall('read_pdf', {path: '~/private/docs/report.pdf', pages: '2'}), 'report.pdf (p.2)');
  assert.equal(summarizeToolCall('read_image', {paths: ['~\\private\\shot.png', 'C:/other/project/photo.jpg']}), 'shot.png, photo.jpg');
  assert.equal(summarizeToolCall('read_file', {file_path: '~/private/docs/report.doccodex'}), 'report.doccodex');
  const long = summarizeToolCall('read_pdf', {path: '图'.repeat(500) + '/report.pdf', pages: '1-5'});
  assert.ok(Buffer.byteLength(long) <= MAX_SUMMARY_BYTES);
  assert.match(long, /report\.pdf \(p\.1-5\)$/);
});

test('cancelled callers retain image encode slots until the SDK promises actually settle', async () => {
  const releases = [];
  const deadline = Date.now() + 3000;
  try {
    for (let i = 0; i < 4; i++) {
      const scope = new AbortController();
      const task = runTrackedImageEncode(() => new Promise(resolve => releases.push(resolve)), scope.signal, deadline);
      await nextTick();
      scope.abort();
      await assert.rejects(task, {code: 'cancelled'});
    }
    await assert.rejects(runTrackedImageEncode(() => assert.fail('submitted above the cap'), undefined, deadline), {code: 'media_encoder_busy'});
    releases.shift()();
    await nextTick();
    assert.equal(await runTrackedImageEncode(() => 'available', undefined, deadline), 'available');
  } finally {
    releases.forEach(resolve => resolve());
  }
});

test('encoding rejections after cancellation release all slots without an unhandled rejection', async () => {
  const unhandled = [];
  const onUnhandled = reason => unhandled.push(reason);
  process.on('unhandledRejection', onUnhandled);
  const scope = new AbortController();
  const deadline = Date.now() + 3000;
  const pending = Array.from({length: 4}, () => Promise.withResolvers());
  const retries = Array.from({length: 4}, () => Promise.withResolvers());
  try {
    const tasks = pending.map(item => runTrackedImageEncode(() => item.promise, scope.signal, deadline));
    await nextTick();
    scope.abort();
    await Promise.all(tasks.map(task => assert.rejects(task, {code: 'cancelled'})));
    await assert.rejects(runTrackedImageEncode(() => assert.fail('submitted before settlement'), undefined, deadline),
      {code: 'media_encoder_busy'});

    pending.forEach(item => item.reject(new Error('encoder rejected after cancellation')));
    await nextTick();
    const next = retries.map(item => runTrackedImageEncode(() => item.promise, undefined, deadline));
    retries.forEach(item => item.resolve('reused'));
    assert.deepEqual(await Promise.all(next), Array(4).fill('reused'));
    assert.deepEqual(unhandled, []);
  } finally {
    pending.forEach(item => item.resolve());
    retries.forEach(item => item.resolve());
    process.off('unhandledRejection', onUnhandled);
  }
});

test('an encode that rejects after the deadline races admission still releases its slot', async t => {
  const pending = Promise.withResolvers();
  let now = 0;
  const clock = t.mock.method(Date, 'now', () => now++);
  try {
    const encode = runTrackedImageEncode(() => pending.promise, undefined, 1);
    await assert.rejects(encode, {code: 'timeout'});
    pending.reject(new Error('late failure after timeout'));
    await nextTick();
  } finally {
    pending.resolve();
    clock.mock.restore();
  }

  const deadline = Date.now() + 3000;
  assert.deepEqual(await Promise.all(Array.from({length: 4}, () =>
    runTrackedImageEncode(() => 'reused', undefined, deadline))), Array(4).fill('reused'));
});

test('media reports fit the UTF-8 envelope and store image bytes only in content', () => {
  const image = {type: 'image', mimeType: 'image/png', data: 'abcde-fixture'};
  const result = formatMediaResult({page_count: 1, text: '📄\\"界\u0000'.repeat(20000)}, [image]);
  assert.ok(Buffer.byteLength(result.content[0].text) <= 48 * 1024);
  assert.equal(result.details.truncated, true);
  assert.deepEqual(JSON.parse(result.content[0].text), result.details);
  assert.doesNotMatch(JSON.stringify(result.details), /abcde-fixture/);
  assert.equal(result.content[1], image);
});

test('vision controls encoding and both output size and dimensions are checked', async () => {
  let reads = 0;
  let jpeg = 0;
  let png = 0;
  const client = {
    relative: path.posix.normalize,
    request(action, payload) {
      assert.equal(action, 'media/read');
      reads++;
      return Promise.resolve({data: Buffer.from(payload.path).toString('base64'), mime_type: 'image/png'});
    },
  };
  const sdk = {
    buildImageResizeSideGrid(side, start) {
      assert.equal(side, 256);
      assert.equal(start, 256);
      return [side];
    },
    async getImageMetadata(buffer) {
      const sample = buffer.toString();
      return {width: sample === 'large.png' ? 5001 : sample === 'jpg' ? 256 : 800,
        height: sample === 'large.png' ? 5000 : 192};
    },
    async optimizeImageToPng(_buffer, _cap, options) {
      png++;
      assert.deepEqual(options.sides, [256]);
      return {buffer: Buffer.from('png-too-wide')};
    },
    async optimizeImageToJpeg(_buffer, cap, options) {
      jpeg++;
      assert.equal(options.imageCompression.models[0].maxSidePx, 256);
      assert.ok(cap <= 750 * 1024);
      return {buffer: Buffer.from('jpg')};
    },
  };
  const [, textTool] = createMediaTools(client, mediaCoordinator, false, sdk);
  const text = await textTool.execute('id', {path: 'shot.png'});
  assert.equal(text.details.warning, 'model_no_vision');
  assert.equal(text.content.length, 1);
  assert.equal(jpeg + png, 0);
  const [, visionTool] = createMediaTools(client, mediaCoordinator, true, sdk);
  const vision = await visionTool.execute('id', {paths: ['shot.png', 'SHOT.PNG'], maxSide: 256});
  assert.equal(vision.content[1].mimeType, 'image/jpeg');
  assert.equal(vision.details.images[0].output.width, 256);
  await assert.rejects(visionTool.execute('id', {path: 'large.png'}), {code: 'image_too_large'});
  assert.equal(reads, 3);
  assert.equal(jpeg, 1);
  assert.equal(png, 1);
});

test('a PNG with a valid header and missing pixel data fails after both encoders reject it', async () => {
  // PNG signature and a valid 1×1 RGBA IHDR, without any image data chunks.
  const damaged = Buffer.from('89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c489', 'hex');
  const attempts = [];
  const rejectDecode = format => buffer => {
    attempts.push(format);
    assert.deepEqual(buffer, damaged);
    throw Object.assign(new Error('Native image decoder rejected the input'), {code: 'RASTERMILL_UNDECODABLE'});
  };
  const client = {
    relative: path.posix.normalize,
    request: async () => ({data: damaged.toString('base64'), mime_type: 'image/png'}),
  };
  const sdk = {
    getImageMetadata: async buffer => ({width: buffer.readUInt32BE(16), height: buffer.readUInt32BE(20)}),
    buildImageResizeSideGrid: side => [side],
    optimizeImageToPng: rejectDecode('png'),
    optimizeImageToJpeg: rejectDecode('jpeg'),
  };
  const [, image] = createMediaTools(client, mediaCoordinator, true, sdk);
  await assert.rejects(image.execute('id', {path: 'damaged.png'}), {code: 'invalid_image'});
  assert.deepEqual(attempts, ['png', 'jpeg']);
});

test('unavailable image processors surface a service error without a JPEG retry', async () => {
  const client = {
    relative: path.posix.normalize,
    request: async () => ({data: 'YQ==', mime_type: 'image/png'}),
  };
  for (const code of ['RASTERMILL_IMAGE_PROCESSOR_UNAVAILABLE', 'IMAGE_PROCESSOR_UNAVAILABLE']) {
    let jpegAttempts = 0;
    const sdk = {
      getImageMetadata: async () => ({width: 256, height: 192}),
      buildImageResizeSideGrid: side => [side],
      optimizeImageToPng: async () => { throw Object.assign(new Error('processor unavailable'), {code}); },
      optimizeImageToJpeg: async () => { jpegAttempts++; },
    };
    const [, image] = createMediaTools(client, mediaCoordinator, true, sdk);
    await assert.rejects(image.execute('id', {path: 'image.png'}), {
      code: 'service_unavailable', message: 'Workspace: service_unavailable',
    });
    assert.equal(jpegAttempts, 0);
  }
});

test('image output over its byte or dimension budget is omitted with truncation', async () => {
  const client = {
    relative: path.posix.normalize,
    request: async () => ({data: 'YQ==', mime_type: 'image/png'}),
  };
  const sdk = {
    getImageMetadata: async () => ({width: 800, height: 600}),
    buildImageResizeSideGrid: side => [side],
    optimizeImageToPng: async (_buffer, cap) => ({buffer: Buffer.alloc(cap + 1)}),
    optimizeImageToJpeg: async () => ({buffer: Buffer.from('image too wide')}),
  };
  const [, image] = createMediaTools(client, mediaCoordinator, true, sdk);
  const result = await image.execute('id', {path: 'large.png', maxSide: 256});
  assert.equal(result.details.truncated, true);
  assert.equal(result.content.length, 1);
});

test('PDF recompression consumes the original 25-second budget and the result reports the mode', async t => {
  const largePNG = Buffer.alloc(751 * 1024).toString('base64');
  let now = 0;
  let finishParse = 24000;
  let finishEncode = 24500;
  const signal = new AbortController().signal;
  t.mock.method(Date, 'now', () => now);
  const client = {
    relative: path.posix.normalize,
    async request(action, payload, timeout, actualSignal) {
      assert.equal(action, 'media/read_pdf');
      assert.equal(payload.pdf_options.mode, 'images');
      assert.equal(timeout, 25000);
      assert.equal(actualSignal, signal);
      now = finishParse;
      return {rendered_pages: [{page: 1, data: largePNG}], unrendered_scanned_pages: []};
    },
  };
  const sdk = {
    async optimizeImageToJpeg() {
      now = finishEncode;
      return {buffer: Buffer.from('jpeg')};
    },
    getImageMetadata: async () => ({width: 256, height: 192}),
  };
  const [pdf] = createMediaTools(client, mediaCoordinator, true, sdk);
  const args = {path: 'report.pdf', mode: 'images'};
  const result = await pdf.execute('id', args, signal);
  assert.equal(result.details.mode, 'images');
  assert.equal(JSON.parse(result.content[0].text).mode, 'images');
  assert.equal(result.content[1].mimeType, 'image/jpeg');

  now = 0;
  finishParse = 24999;
  finishEncode = 25001;
  await assert.rejects(pdf.execute('id', args, signal), {code: 'timeout'});
});

test('PDF bridge uses the remaining deadline and maps its transport TimeoutError', async t => {
  let now = 0;
  t.mock.method(Date, 'now', () => now++);
  const client = {
    relative: path.posix.normalize,
    async request(action, _payload, timeout) {
      assert.equal(action, 'media/read_pdf');
      assert.equal(timeout, 24999);
      throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
    },
  };
  const [pdf] = createMediaTools(client, mediaCoordinator, false, {});
  await assert.rejects(pdf.execute('id', {path: 'report.pdf'}), {code: 'timeout', message: 'Workspace: timeout'});
});

test('media tool groups localize each state in both languages', () => {
  for (const [locale, running, done] of [
    ['zh-CN', ['正在读取 PDF', '正在查看图片'], ['已读取 PDF', '已查看图片']],
    ['en-US', ['Reading PDF', 'Viewing image'], ['Read PDF', 'Viewed image']],
  ]) {
    setLocale(locale);
    for (const [i, tool] of ['read_pdf', 'read_image'].entries()) {
      assert.ok(formatGroupSummary([{tool, state: 'started'}]).includes(running[i]));
      assert.equal(formatGroupSummary([{tool, state: 'completed'}]), done[i]);
      for (const state of ['failed', 'cancelled']) {
        assert.notEqual(formatGroupSummary([{tool, state}]), done[i]);
        assert.notEqual(classifyGroupState([{tool, state}]).state, 'completed');
      }
    }
  }
});
