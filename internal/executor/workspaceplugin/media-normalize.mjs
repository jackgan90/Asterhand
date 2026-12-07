import {parsePdfPageSpec} from './tool-display.mjs';

const imageDetails = Object.freeze({
  low: {maxSide: 1024, byteCap: 300 * 1024},
  auto: {maxSide: 1600, byteCap: 750 * 1024},
  high: {maxSide: 2048, byteCap: Math.floor(1.2 * 1024 * 1024)},
});

function invalid(code = 'invalid_request') {
  throw Object.assign(new Error('Workspace: ' + code), {code});
}

function checkArgs(args, fields) {
  if (!args || typeof args !== 'object' || Array.isArray(args) ||
      Object.keys(args).some(key => !fields.includes(key))) invalid();
}

function pick(args, key, alias, fallback) {
  if (Object.hasOwn(args, key)) return args[key];
  return alias && Object.hasOwn(args, alias) ? args[alias] : fallback;
}

function integer(value, min, max) {
  if (!Number.isInteger(value) || value < min || value > max) invalid();
  return value;
}

function mediaPath(value, resolveReadPath) {
  if (typeof value !== 'string' || !value.trim() || /[\x00-\x1f\x7f]/u.test(value)) invalid('invalid_path');
  const slashed = value.replaceAll('\\', '/');
  const pathWithoutDrive = slashed.replace(/^[a-z]:\//i, '');
  if (slashed.startsWith('//') || pathWithoutDrive.includes(':')) {
    invalid('invalid_path');
  }
  const normalized = resolveReadPath(slashed);
  if (!normalized || normalized === '.') invalid('invalid_path');
  return normalized;
}

export function normalizePDFArgs(args, resolveReadPath) {
  checkArgs(args, ['path', 'file_path', 'pages', 'maxPages', 'max_pages', 'mode', 'maxChars', 'max_chars']);
  const path = mediaPath(pick(args, 'path', 'file_path'), resolveReadPath);
  const maxPages = integer(pick(args, 'maxPages', 'max_pages', 10), 1, 20);
  const maxChars = integer(pick(args, 'maxChars', 'max_chars', 24000), 500, 40000);
  const mode = pick(args, 'mode', null, 'auto');
  if (!['auto', 'text', 'images'].includes(mode)) invalid();
  const selection = Object.hasOwn(args, 'pages')
    ? parsePdfPageSpec(args.pages, maxPages)
    : {pages: [], pagesTruncated: false};
  if (!selection) invalid();
  return {path, maxPages, maxChars, mode, pages: selection.pages, pagesTruncated: selection.pagesTruncated};
}

export function normalizeImageArgs(args, resolveReadPath) {
  checkArgs(args, ['path', 'file_path', 'paths', 'detail', 'maxSide', 'max_side']);
  const detail = pick(args, 'detail', null, 'auto');
  if (typeof detail !== 'string' || !Object.hasOwn(imageDetails, detail)) invalid();
  const source = pick(args, 'paths', null, []);
  if (!Array.isArray(source)) invalid();
  const paths = new Map();
  const add = value => {
    const rel = mediaPath(value, resolveReadPath);
    const key = rel.toLowerCase();
    if (!paths.has(key)) paths.set(key, rel);
    if (paths.size > 4) invalid('batch_limit');
  };
  if (Object.hasOwn(args, 'path') || Object.hasOwn(args, 'file_path')) add(pick(args, 'path', 'file_path'));
  for (const value of source) add(value);
  if (paths.size === 0) invalid('batch_limit');
  const defaults = imageDetails[detail];
  const maxSide = integer(pick(args, 'maxSide', 'max_side', defaults.maxSide), 256, 2048);
  return {paths: [...paths.values()], detail, maxSide, byteCap: defaults.byteCap};
}
