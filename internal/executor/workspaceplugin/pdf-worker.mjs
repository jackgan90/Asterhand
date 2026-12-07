const KiB = 1024;
const MiB = 1024 * KiB;
const maxPDFBytes = 20 * MiB;
const jsonLimit = 12 * MiB;
const envelopeBytes = 64 * KiB;
const maxPagePNGBytes = 2.5 * MiB;
const maxTotalPNGBytes = 8.5 * MiB;

async function readFrame() {
  const chunks = [];
  let total = 0;
  for await (const chunk of process.stdin) {
    total += chunk.length;
    if (total > maxPDFBytes + 4096 + 4) throw new Error('PDF frame exceeds limit');
    chunks.push(chunk);
  }
  const frame = Buffer.concat(chunks, total);
  const size = frame.readUInt32BE(0);
  if (size === 0 || size > 4096 || 4 + size >= total || total - 4 - size > maxPDFBytes) {
    throw new Error('Invalid PDF frame');
  }
  return {
    options: JSON.parse(new TextDecoder('utf-8', {fatal: true}).decode(frame.subarray(4, size + 4))),
    data: frame.subarray(size + 4),
  };
}

function cleanMetadata(metadata) {
  const result = {};
  for (const [key, value] of Object.entries(metadata)) {
    const text = value instanceof Date ? value.toJSON() : value;
    if (typeof text === 'string') {
      result[key] = Array.from(text.slice(0, 512).replace(/[\p{Cc}\p{Cf}]/gu, '')).slice(0, 256).join('');
    }
  }
  return result;
}

function renderScale(width, height, maxSide, maxPixels) {
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return 0;
  const initial = Math.min(2, maxSide / Math.max(width, height), Math.sqrt(maxPixels / (width * height)));
  const fits = scale => {
    const w = Math.ceil(width * scale);
    const h = Math.ceil(height * scale);
    return w <= maxSide && h <= maxSide && w * h <= maxPixels;
  };
  if (fits(initial)) return initial;
  let lo = 0;
  let hi = initial;
  for (let i = 0; i < 32; i++) {
    const mid = (lo + hi) / 2;
    if (fits(mid)) lo = mid;
    else hi = mid;
  }
  return lo;
}

function appendPageText(result, chunk, maxChars) {
  const remaining = maxChars - result.text.length;
  // The JSON representation can be larger than the source text.
  let hi = Math.min(chunk.length, remaining);
  let lo = 0;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    const value = result.text + chunk.slice(0, mid);
    if (Buffer.byteLength(JSON.stringify(value)) <= 48 * KiB) lo = mid;
    else hi = mid - 1;
  }
  if (lo < chunk.length) {
    result.truncated = true;
    if (/[\uD800-\uDBFF]/u.test(chunk[lo - 1] ?? '')) lo--;
  }
  result.text += chunk.slice(0, lo);
}

async function renderPages(doc, candidates, result) {
  let rawBytes = 0;
  let encodedBytes = 0;
  for (const number of candidates.slice(0, 4)) {
    const page = doc.page(number);
    const rawLimit = Math.min(maxPagePNGBytes, maxTotalPNGBytes - rawBytes);
    const encodedLimit = jsonLimit - 1 - envelopeBytes - encodedBytes;
    if (rawLimit <= 0 || encodedLimit <= 0) break;
    let rawBudgetExceeded = false;
    for (const [maxSide, maxPixels] of [[1600, 1_600_000], [1024, 700_000]]) {
      const scale = renderScale(page.width, page.height, maxSide, maxPixels);
      if (scale <= 0) break;
      const png = await page.png({scale, background: 'white', compress: true});
      const base64Bytes = 4 * Math.ceil(png.byteLength / 3);
      if (png.byteLength > rawLimit || base64Bytes > encodedLimit) {
        rawBudgetExceeded = png.byteLength > maxTotalPNGBytes - rawBytes || base64Bytes > encodedLimit;
        continue;
      }
      rawBytes += png.byteLength;
      const data = Buffer.from(png.buffer, png.byteOffset, png.byteLength).toString('base64');
      encodedBytes += Buffer.byteLength(data);
      result.rendered_pages.push({page: number, data});
      rawBudgetExceeded = false;
      break;
    }
    if (rawBudgetExceeded) break;
  }
}

async function describePDF(doc, options) {
  const {max_pages: maxPages, mode, max_chars: maxChars, model_has_vision: vision} = options;
  const pages = options.pages ?? [];
  const count = doc.pageCount;
  const selected = pages.length ? pages.filter(n => n <= count) : Array.from({length: Math.min(count, maxPages)}, (_, i) => i + 1);
  const result = {
    page_count: count,
    metadata: cleanMetadata(doc.metadata),
    pages: selected,
    text: '',
    rendered_pages: [],
    unrendered_scanned_pages: [],
    model_supports_vision: vision,
    truncated: options.pages_truncated || (pages.length ? selected.length < pages.length : count > maxPages),
  };
  if (mode === 'images' && !vision) {
    result.warning = 'model_no_vision';
    return result;
  }
  const candidates = [];
  for (const number of selected) {
    if (mode === 'images') {
      candidates.push(number);
    } else {
      const text = doc.page(number).text();
      appendPageText(result, '--- Page ' + number + ' ---\n' + text + '\n', maxChars);
      if (mode === 'auto' && text.replace(/\s/gu, '').length < 60) candidates.push(number);
    }
  }
  if (vision) await renderPages(doc, candidates, result);
  else if (candidates.length) result.warning = 'model_no_vision';
  const rendered = new Set(result.rendered_pages.map(page => page.page));
  result.unrendered_scanned_pages = candidates.filter(number => !rendered.has(number));
  if (vision && result.unrendered_scanned_pages.length) result.truncated = true;
  return result;
}

function memoryFailure(error) {
  return /out of memory|allocation failed|malloc failed|unable to grow|memory\.grow|heap limit|cannot enlarge memory/i.test(String(error?.message));
}

async function main() {
  const {options, data} = await readFrame();
  let library;
  try {
    library = await import(process.env.ASTERHAND_CLAWPDF_URL);
  } catch (error) {
    return {error: memoryFailure(error) ? 'pdf_memory_limit' : 'pdf_runtime_unavailable'};
  }
  let engine;
  let doc;
  try {
    engine = await library.createEngine({maxRenderPixels: 6_000_000});
    doc = await engine.open(data);
    return await describePDF(doc, options);
  } catch (error) {
    if (error instanceof library.PdfPasswordError) return {error: 'pdf_password_required'};
    if (memoryFailure(error)) return {error: 'pdf_memory_limit'};
    return {error: 'pdf_parse_failed'};
  } finally {
    try {
      doc?.destroy();
    } finally {
      await engine?.destroy();
    }
  }
}

try {
  const output = JSON.stringify(await main());
  process.stdout.write(Buffer.byteLength(output) < jsonLimit ? output : '{"error":"pdf_parse_failed"}');
} catch {
  process.stdout.write('{"error":"pdf_parse_failed"}');
}
