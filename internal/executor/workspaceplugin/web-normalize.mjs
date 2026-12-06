const domainLabel = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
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
  const host = textArg(value, 254).toLowerCase().replace(/\.$/, '');
  if (host.length > 253 || !host.includes('.') || /^\d+(?:\.\d+)+$/.test(host) ||
      host.split('.').some(label => !domainLabel.test(label))) invalid();
  return host;
}

export function normalizeWebSearchArgs(args) {
  checkObject(args, ['query', 'count', 'max_results', 'freshness', 'language', 'country', 'domains', 'domain_filter']);
  const normalized = {
    query: textArg(args.query, 500),
    count: intArg(pick(args, 'count', 'max_results', 5), 1, 10),
  };
  if (Object.hasOwn(args, 'freshness')) {
    if (!['day', 'week', 'month', 'year'].includes(args.freshness)) invalid();
    normalized.freshness = args.freshness;
  }
  if (Object.hasOwn(args, 'language')) {
    if (typeof args.language !== 'string' || !/^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]{2,4})?$/.test(args.language)) invalid();
    normalized.language = args.language.toLowerCase();
  }
  if (Object.hasOwn(args, 'country')) {
    if (typeof args.country !== 'string' || !/^[a-zA-Z]{2}$/.test(args.country)) invalid();
    normalized.country = args.country.toUpperCase();
  }
  const domains = pick(args, 'domains', 'domain_filter', []);
  if (!Array.isArray(domains) || domains.length > 10) invalid();
  if (domains.length) normalized.domains = Array.from(domains, normalizeDomain);
  return normalized;
}

export function normalizeWebFetchArgs(args) {
  checkObject(args, ['url', 'extractMode', 'extract_mode', 'maxChars', 'max_chars']);
  const url = textArg(args.url, 2048);
  const target = parseHttpURL(url);
  if (!target) invalid();
  const extractMode = pick(args, 'extractMode', 'extract_mode', 'markdown');
  if (!['markdown', 'text'].includes(extractMode)) invalid();
  return {url, extractMode, maxChars: intArg(pick(args, 'maxChars', 'max_chars', 16000), 100, 20000)};
}

export function parseHttpURL(value) {
  if (typeof value !== 'string' || !/^https?:\/\/[^/?#]+/i.test(value) || control.test(value) || value.includes('\\')) return null;
  // URL.username/password are empty for an explicit empty userinfo component.
  if (/^https?:\/\/[^/?#]*@/i.test(value)) return null;
  try {
    const parsed = new URL(value);
    return parsed.hostname && parsed.port !== '0' ? parsed : null;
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
