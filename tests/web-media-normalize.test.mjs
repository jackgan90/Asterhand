import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {readFileSync} from 'node:fs';
import path from 'node:path';
import {normalizeWebSearchArgs, normalizeWebFetchArgs, webDigestInput} from '../internal/executor/workspaceplugin/web-normalize.mjs';
import {normalizePDFArgs, normalizeImageArgs} from '../internal/executor/workspaceplugin/media-normalize.mjs';

const webVectors = JSON.parse(readFileSync(new URL('./web-normalize-vectors.json', import.meta.url), 'utf8'));
const mediaVectors = JSON.parse(readFileSync(new URL('./media-normalize-vectors.json', import.meta.url), 'utf8'));

test('web normalization vectors match shared declarative contract and digests', async t => {
  for (const v of webVectors) {
    await t.test(v.name, () => {
      const fn = v.tool === 'web_search' ? normalizeWebSearchArgs : normalizeWebFetchArgs;
      if (v.error) {
        assert.throws(() => fn(v.args), {code: v.error});
        return;
      }
      const canonical = fn(v.args);
      assert.deepEqual(canonical, v.canonical);
      const digestInput = webDigestInput(v.tool, canonical);
      assert.equal(digestInput, v.digestInput);
      assert.equal(createHash('sha256').update(digestInput).digest('hex'), v.digest);
    });
  }
});

test('media normalization vectors match shared declarative contract', async t => {
  for (const v of mediaVectors) {
    await t.test(v.name, () => {
      const fn = v.tool === 'read_pdf' ? normalizePDFArgs : normalizeImageArgs;
      if (v.error) {
        assert.throws(() => fn(v.args, path.posix.normalize), {code: v.error});
        return;
      }
      const normalized = fn(v.args, path.posix.normalize);
      assert.deepEqual(normalized, v.tool === 'read_pdf' ? v.pdf : v.image);
    });
  }
});
