import test from 'node:test';
import assert from 'node:assert/strict';
import {spawnSync} from 'node:child_process';
import {mkdtemp, rm, rmdir, writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';

const worker = fileURLToPath(new URL('../internal/executor/workspaceplugin/pdf-worker.mjs', import.meta.url));
const fixture = Buffer.from(`
export class PdfPasswordError extends Error {}
export async function createEngine({maxRenderPixels}) {
  if (maxRenderPixels !== 6_000_000) throw new Error('unexpected render limit');
  return {
    async open(input) {
      if (input.toString() === '%PDF-encrypted') throw new PdfPasswordError();
      return {
        pageCount: 5,
        metadata: {title: 'A\\u0000\\u202e' + '书'.repeat(300)},
        page(number) {
          if (number < 1) throw new Error('page must be 1-based');
          return {
            width: 1800,
            height: 1800,
            text: () => input.toString() === '%PDF-long-text' ? '界"\\\\'.repeat(15000) : ' ',
            async png({scale, background, compress}) {
              const side = Math.ceil(1800 * scale);
              const lower = side <= 1024;
              if (background !== 'white' || compress !== true || side > 1600 ||
                  side * side > (lower ? 700000 : 1600000)) throw new Error('unexpected render dimensions');
              process.stderr.write('page ' + number + ' ' + (lower ? 'lower' : 'first') + '\\n');
              const bytes = number === 1 && !lower ? 2.6 : number === 4 && lower ? 1.1 : 2.5;
              return Buffer.alloc(Math.floor(bytes * 1024 * 1024), number);
            },
          };
        },
        destroy() { process.stderr.write('doc.destroy\\n'); },
      };
    },
    async destroy() { process.stderr.write('engine.destroy\\n'); },
  };
}
`).toString('base64');

function runPDF(options, input = '%PDF-fixture', moduleURL = 'data:text/javascript;base64,' + fixture) {
  const header = Buffer.from(JSON.stringify({max_pages: 10, mode: 'auto', max_chars: 40000, ...options}));
  const length = Buffer.alloc(4);
  length.writeUInt32BE(header.length);
  const processResult = spawnSync(process.execPath, [worker], {
    env: {...process.env, ASTERHAND_CLAWPDF_URL: moduleURL},
    input: Buffer.concat([length, header, Buffer.from(input)]),
    maxBuffer: 16 << 20,
    timeout: 10000,
    windowsHide: true,
  });
  assert.ifError(processResult.error);
  assert.equal(processResult.status, 0, processResult.stderr.toString());
  assert.ok(processResult.stdout.length < 12 << 20);
  return {result: JSON.parse(processResult.stdout), diagnostic: processResult.stderr.toString()};
}

test('PDF worker respects rounded pixels, retries one lower tier and stops at the aggregate PNG budget', () => {
  const {result, diagnostic} = runPDF({mode: 'images', model_has_vision: true, pages: [1, 2, 3, 4, 5]});
  assert.deepEqual(result.rendered_pages.map(page => page.page), [1, 2, 3]);
  assert.deepEqual(result.unrendered_scanned_pages, [4, 5]);
  assert.equal(result.truncated, true);
  assert.match(diagnostic, /page 1 first\npage 1 lower\n/);
  assert.match(diagnostic, /page 4 first\npage 4 lower\n/);
  assert.doesNotMatch(diagnostic, /page 5/);
  assert.match(diagnostic, /doc\.destroy\nengine\.destroy\n$/);
  assert.equal(result.metadata.title, 'A' + '书'.repeat(255));
});

test('PDF worker skips rendering without vision and bounds escaped UTF-8 page text', () => {
  const images = runPDF({mode: 'images', model_has_vision: false, pages: [1]});
  assert.equal(images.result.warning, 'model_no_vision');
  assert.deepEqual(images.result.rendered_pages, []);
  assert.doesNotMatch(images.diagnostic, /page 1/);
  const text = runPDF({mode: 'text', model_has_vision: true, pages: [2]}, '%PDF-long-text');
  assert.match(text.result.text, /^--- Page 2 ---\n/);
  assert.ok(Buffer.byteLength(JSON.stringify(text.result.text)) <= 48 << 10);
  assert.equal(text.result.truncated, true);
  assert.deepEqual(text.result.rendered_pages, []);
});

test('PDF worker reports the public password error and destroys its engine', () => {
  const {result, diagnostic} = runPDF({pages: [1]}, '%PDF-encrypted');
  assert.deepEqual(result, {error: 'pdf_password_required'});
  assert.equal(diagnostic, 'engine.destroy\n');
});

test('the production PDF worker maps a PDFium malloc failure from the runtime module', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'asterhand-pdf-worker-'));
  const module = join(directory, 'clawpdf.mjs');
  t.after(async () => {
    await rm(module, {force: true});
    await rmdir(directory);
  });
  await writeFile(module, "export class PdfPasswordError extends Error {}\n" +
    "export function createEngine() { throw new Error('PDFium malloc failed for 16777216 bytes'); }\n");
  const {result} = runPDF({pages: [1]}, '%PDF-fixture', pathToFileURL(module).href);
  assert.deepEqual(result, {error: 'pdf_memory_limit'});
});
