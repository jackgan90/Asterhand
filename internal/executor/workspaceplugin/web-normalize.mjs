import {readFileSync} from 'node:fs';

const {web: rules} = JSON.parse(readFileSync(new URL('./normalize-rules.json', import.meta.url), 'utf8'));
export const webRules = Object.freeze(rules);

const searchRules = rules.web_search;
const fetchRules = rules.web_fetch;
const urlRules = rules.url;

const searchAllowedFields = [...searchRules.canonicalKeys, ...Object.values(searchRules.aliases)];
const fetchAllowedFields = [...fetchRules.canonicalKeys, ...Object.values(fetchRules.aliases)];
const domainLabel = new RegExp(searchRules.domains.labelPattern);
const languagePattern = new RegExp(searchRules.languagePattern);
const countryPattern = new RegExp(searchRules.countryPattern);
const schemePrefix = new RegExp(`^(?:${urlRules.schemes.join('|')}):\\/\\/[^/?#]+`, 'i');
const userinfoPrefix = new RegExp(`^(?:${urlRules.schemes.join('|')}):\\/\\/[^/?#]*@`, 'i');
const control = /[\p{Cc}]/u;

function invalid() {
  throw Object.assign(new Error('Invalid Web tool arguments'), {code: 'invalid_request'});
}

function checkObject(args, fields) {
  if (!args || typeof args !== 'object' || Array.isArray(args) ||
      Object.keys(args).some(key => !fields.includes(key))) invalid();
}

function pick(args, name, alias, fallback) {
  if (Object.hasOwn(args, name)) return args[name];
  if (alias && Object.hasOwn(args, alias)) return args[alias];
  return fallback;
}

function textArg(value, max) {
  if (typeof value !== 'string') invalid();
  const text = value.toWellFormed().trim();
  if (!text || [...text].length > max) invalid();
  return text;
}

function intArg(value, min, max) {
  if (!Number.isInteger(value) || value < min || value > max) invalid();
  return value;
}

function normalizeDomain(value) {
  const host = textArg(value, searchRules.domains.maxInputRunes).toLowerCase().replace(/\.$/, '');
  if (host.length > searchRules.domains.maxHostLength || !host.includes('.') || /^\d+(?:\.\d+)+$/.test(host) ||
      host.split('.').some(label => !domainLabel.test(label))) invalid();
  return host;
}

export function normalizeWebSearchArgs(args) {
  checkObject(args, searchAllowedFields);
  const normalized = {
    query: textArg(args.query, searchRules.queryMaxRunes),
    count: intArg(pick(args, 'count', searchRules.aliases.count, searchRules.count.default), searchRules.count.min, searchRules.count.max),
  };
  if (Object.hasOwn(args, 'freshness')) {
    if (!searchRules.freshnessEnum.includes(args.freshness)) invalid();
    normalized.freshness = args.freshness;
  }
  if (Object.hasOwn(args, 'language')) {
    if (typeof args.language !== 'string' || !languagePattern.test(args.language)) invalid();
    normalized.language = args.language.toLowerCase();
  }
  if (Object.hasOwn(args, 'country')) {
    if (typeof args.country !== 'string' || !countryPattern.test(args.country)) invalid();
    normalized.country = args.country.toUpperCase();
  }
  const domains = pick(args, 'domains', searchRules.aliases.domains, []);
  if (!Array.isArray(domains) || domains.length > searchRules.domains.maxItems) invalid();
  if (domains.length) normalized.domains = Array.from(domains, normalizeDomain);
  return normalized;
}

export function normalizeWebFetchArgs(args) {
  checkObject(args, fetchAllowedFields);
  const url = textArg(args.url, urlRules.maxRunes);
  const target = parseHttpURL(url);
  if (!target) invalid();
  const extractMode = pick(args, 'extractMode', fetchRules.aliases.extractMode, fetchRules.extractMode.default);
  if (!fetchRules.extractMode.enum.includes(extractMode)) invalid();
  return {
    url,
    extractMode,
    maxChars: intArg(pick(args, 'maxChars', fetchRules.aliases.maxChars, fetchRules.maxChars.default), fetchRules.maxChars.min, fetchRules.maxChars.max),
  };
}

export function parseHttpURL(value) {
  if (typeof value !== 'string' || !schemePrefix.test(value) || control.test(value) || value.includes('\\')) return null;
  // URL.username/password are empty for an explicit empty userinfo component.
  if (userinfoPrefix.test(value)) return null;
  try {
    const parsed = new URL(value);
    if (!parsed.hostname) return null;
    if (parsed.port !== '') {
      const port = Number(parsed.port);
      if (!Number.isInteger(port) || port < urlRules.minPort || port > urlRules.maxPort) return null;
    }
    return parsed;
  } catch {
    return null;
  }
}

export function webDigestInput(tool, params) {
  const fields = tool === 'web_search'
    ? [params.query, String(params.count), params.freshness ?? '', params.language ?? '', params.country ?? '', ...(params.domains ?? [])]
    : [params.url, params.extractMode, String(params.maxChars)];
  const encoder = new TextEncoder();
  return [tool, ...fields].map(field => encoder.encode(field).length + ':' + field).join('');
}
