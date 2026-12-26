import {readFileSync} from 'node:fs';
import {parsePdfPageSpec} from './tool-display.mjs';

const {media: rules} = JSON.parse(readFileSync(new URL('./normalize-rules.json', import.meta.url), 'utf8'));
export const mediaRules = Object.freeze(rules);

const pdfRules = rules.read_pdf;
const imageRules = rules.read_image;
const pdfAllowedFields = [...pdfRules.canonicalKeys, ...Object.values(pdfRules.aliases)];
const imageAllowedFields = [...imageRules.canonicalKeys, ...Object.values(imageRules.aliases)];
const imageDetails = Object.freeze(imageRules.details);
const pdfPageLimits = Object.freeze({
  minMaxPages: pdfRules.maxPages.min,
  maxMaxPages: pdfRules.maxPages.max,
  ...pdfRules.pageSpec,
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

export function parsePDFPageSpec(value, maxPages = pdfRules.maxPages.max) {
  const parsed = parsePdfPageSpec(value, maxPages, pdfPageLimits);
  return parsed ? {pages: parsed.pages, pagesTruncated: parsed.pagesTruncated} : null;
}

export function normalizePDFArgs(args, resolveReadPath) {
  checkArgs(args, pdfAllowedFields);
  const path = mediaPath(pick(args, 'path', pdfRules.aliases.path), resolveReadPath);
  const maxPages = integer(pick(args, 'maxPages', pdfRules.aliases.maxPages, pdfRules.maxPages.default), pdfRules.maxPages.min, pdfRules.maxPages.max);
  const maxChars = integer(pick(args, 'maxChars', pdfRules.aliases.maxChars, pdfRules.maxChars.default), pdfRules.maxChars.min, pdfRules.maxChars.max);
  const mode = pick(args, 'mode', null, pdfRules.mode.default);
  if (!pdfRules.mode.enum.includes(mode)) invalid();
  const selection = Object.hasOwn(args, 'pages')
    ? parsePDFPageSpec(args.pages, maxPages)
    : {pages: [], pagesTruncated: false};
  if (!selection) invalid();
  return {path, maxPages, maxChars, mode, pages: selection.pages, pagesTruncated: selection.pagesTruncated};
}

export function normalizeImageArgs(args, resolveReadPath) {
  checkArgs(args, imageAllowedFields);
  const detail = pick(args, 'detail', null, imageRules.detailDefault);
  if (typeof detail !== 'string' || !Object.hasOwn(imageDetails, detail)) invalid();
  const source = pick(args, 'paths', null, []);
  if (!Array.isArray(source)) invalid();
  const paths = new Map();
  const add = value => {
    const rel = mediaPath(value, resolveReadPath);
    const key = rel.toLowerCase();
    if (!paths.has(key)) paths.set(key, rel);
    if (paths.size > imageRules.maxPaths) invalid('batch_limit');
  };
  if (Object.hasOwn(args, 'path') || Object.hasOwn(args, imageRules.aliases.path)) add(pick(args, 'path', imageRules.aliases.path));
  for (const value of source) add(value);
  if (paths.size === 0) invalid('batch_limit');
  const defaults = imageDetails[detail];
  const maxSide = integer(pick(args, 'maxSide', imageRules.aliases.maxSide, defaults.maxSide), imageRules.maxSide.min, imageRules.maxSide.max);
  return {paths: [...paths.values()], detail, maxSide, byteCap: defaults.byteCap};
}
