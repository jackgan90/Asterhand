import assert from 'node:assert/strict';
import test from 'node:test';
import {createHash} from 'node:crypto';
import {normalizeWebSearchArgs, normalizeWebFetchArgs, webDigestInput} from '../internal/executor/workspaceplugin/web-normalize.mjs';
import {callScope} from '../internal/executor/workspaceplugin/files.mjs';
import {createBatchCoordinator} from '../internal/executor/workspaceplugin/batch.mjs';
import {summarizeToolCall, validateToolDisplaySpec} from '../internal/executor/chatbridge/tool-display.mjs';
import {formatGroupSummary} from '../internal/quickinput/assets/chat-tool-group.mjs';
import {setLocale as setChatLocale} from '../internal/quickinput/assets/i18n.mjs';
import {toolSettings} from '../web/tool-settings.mjs';
import {setLocale as setWebLocale} from '../web/sharedweb/i18n.mjs';
import {domFixture, tick} from './web-fixture.mjs';

test('Web defaults, aliases and validation are identical at the local scope and digest boundaries', () => {
  const alias = {query: ' 中文🦊 ', max_results: 4, freshness: 'week', language: 'zh-Hans', country: 'cn', domain_filter: ['EXAMPLE.com.']};
  const canonical = {query: '中文🦊', count: 4, freshness: 'week', language: 'zh-hans', country: 'CN', domains: ['example.com']};
  assert.deepEqual(normalizeWebSearchArgs(alias), canonical);
  assert.deepEqual(normalizeWebSearchArgs({...alias, count: 2, domains: []}),
    {query: canonical.query, count: 2, freshness: 'week', language: 'zh-hans', country: 'CN'});
  assert.deepEqual(normalizeWebSearchArgs({query: ' α '}), {query: 'α', count: 5});
  const fetch = {url: 'https://example.com/a?b=c', extractMode: 'markdown', maxChars: 16000};
  assert.deepEqual(normalizeWebFetchArgs({url: ' https://example.com/a?b=c '}), fetch);
  assert.deepEqual(normalizeWebFetchArgs({...fetch, extract_mode: 'text', max_chars: 100}), fetch);
  assert.deepEqual(normalizeWebFetchArgs({url: fetch.url, extract_mode: 'text', max_chars: 100}), {...fetch, extractMode: 'text', maxChars: 100});
  for (const fields of [
    {query: ' '}, {query: '中'.repeat(501)}, {query: 42}, {count: 1.5}, {count: 11}, {count: null},
    {language: 'en_US'}, {country: 'USA'}, {freshness: 'tomorrow'}, {domains: ['https://example.com']},
    {domains: Array(11).fill('example.com')}, {domains: ['bad_.example']}, {base_url: 'http://localhost'},
  ]) {
    assert.throws(() => callScope('web_search', {query: 'fixture', ...fields}, () => assert.fail()), {code: 'invalid_request'});
  }
  for (const fields of [
    {url: 'http:///path'}, {url: 'ftp://example.com'}, {url: 'https://u:p@example.com'},
    {url: 'https://@example.com'}, {url: 'https://example.com/a\u0000b'},
    {url: 'https://example.com\\private'}, {url: 'https://example.com/' + 'a'.repeat(2048)},
    {maxChars: 99}, {maxChars: '120'}, {extractMode: 'xml'}, {timeout: 40},
  ]) {
    assert.throws(() => callScope('web_fetch', {url: fetch.url, ...fields}, () => assert.fail()), {code: 'invalid_request'});
  }
  assert.equal(webDigestInput('web_search', canonical), '10:web_search10:中文🦊1:44:week7:zh-hans2:CN11:example.com');
});

test('Web execution seals its normalized identity before grant', async () => {
  const requests = [];
  const coord = createBatchCoordinator({
    workspace: '', relative: () => assert.fail('Web calls have no file scope'), createBridge: () => ({}),
    request: async (action, payload) => {
      requests.push({action, payload});
      return action === 'acquire' ? {granted: true} : {};
    },
  });
  const context = {runId: 'run', sessionKey: 'agent:main:asterhand:conv'};
  const params = {query: ' weather ', max_results: 3, domain_filter: ['EXAMPLE.com.']};
  await coord.beforeToolCall({toolName: 'web_search', toolCallId: 'one', params}, context);
  await coord.runTool('web_search', 'one', params, undefined, async ({run, conversation}) => {
    assert.equal(run, 'run');
    assert.equal(conversation, 'conv');
    assert.deepEqual(requests.map(r => r.action), ['register', 'seal', 'acquire']);
    return {content: []};
  });
  const item = requests.find(r => r.action === 'seal').payload.items[0];
  const expected = createHash('sha256').update(webDigestInput('web_search', normalizeWebSearchArgs(params))).digest('hex');
  assert.equal(item.web_digest, expected);
  assert.equal(item.fingerprint, expected);
  assert.deepEqual(item.targets, []);
  await coord.beforeToolCall({toolName: 'web_fetch', toolCallId: 'two', params: {url: 'file:///private'}}, context);
  await assert.rejects(coord.runTool('web_fetch', 'two', {url: 'file:///private'}, undefined, async () => assert.fail()), {code: 'invalid_request'});
  assert.equal(requests.at(-1).action, 'seal');
  assert.equal(requests.at(-1).payload.items[0].aborted, true);
});

test('Web activity summaries redact secrets and group both tools in each locale', () => {
  const search = summarizeToolCall('web_search', {query: 'example api_key=hunter Bearer hunter2'});
  assert.match(search, /\[REDACTED\]/);
  assert.doesNotMatch(search, /hunter/);
  const url = summarizeToolCall('web_fetch', {url: 'https://user:pass@example.com/docs/token/hidden?q=secret#fragment'});
  assert.equal(url, 'example.com/docs/token/[REDACTED]');
  const encoded = summarizeToolCall('web_fetch', {url: 'https://example.com/docs/%74oken/hidden/api%5Fkey/private'});
  assert.equal(encoded, 'example.com/docs/token/[REDACTED]/api_key/[REDACTED]');
  const tool = {name: 'web_fetch', display: {kind: 'url', urlParam: 'url'}, parameters: {properties: {url: {type: 'string'}}}};
  assert.equal(validateToolDisplaySpec(tool).ok, true);
  assert.equal(validateToolDisplaySpec({...tool, parameters: {properties: {query: {}}}}).ok, false);
  for (const [locale, running, done] of [
    ['zh-CN', ['正在搜索网页', '正在读取网页'], ['已搜索网页', '已读取网页']],
    ['en-US', ['Searching the web', 'Reading webpage'], ['Searched the web', 'Read webpage']],
  ]) {
    setChatLocale(locale);
    for (const [i, name] of ['web_search', 'web_fetch'].entries()) {
      assert.match(formatGroupSummary([{tool: name, state: 'started'}]), new RegExp(running[i]));
      assert.equal(formatGroupSummary([{tool: name, state: 'completed'}]), done[i]);
    }
  }
});

test('human settings switch providers, clear and discard secrets, reload conflicts, and localize', async t => {
  const dom = domFixture(), previous = globalThis.document;
  globalThis.document = dom.document;
  t.after(() => { globalThis.document = previous; });
  const get = name => dom.select('#web-search-' + name);
  const section = get('settings'), input = get('key'), provider = get('provider'), status = get('status'), url = get('url');
  const writes = [];
  const off = {supported: true, authorized: false, ready: false, policy_revision: 'permission'};
  let permission = {...off, authorized: true, ready: true};
  let search = {provider: 'builtin', revision: 'r1', configured: true};
  const endpoint = '/api/workspace/web-search';
  const controller = toolSettings({
    confirm: async message => {
      assert.match(message, /Tavily/);
      return true;
    },
    api: async path => path === endpoint ? search : permission,
    post: async (path, payload) => {
      if (path !== endpoint) return permission = off;
      writes.push(payload);
      if (payload.expected_revision !== search.revision) throw {code: 'revision_conflict'};
      return search = {
        provider: payload.provider, revision: 'r' + (writes.length + 1), configured: true,
        has_key: Boolean(payload.api_key), endpoint_configured: Boolean(payload.base_url),
      };
    },
    listen: (element, event, fn) => element.addEventListener(event, fn), session: () => ({active: true}),
  });
  const dialog = dom.select('#settings');
  setWebLocale('en-US');
  // Match node-settings.mjs: tools.open() runs before dialog("#settings") calls showModal().
  assert.equal(Boolean(dialog.open), false);
  await controller.open();
  dialog.showModal();
  assert.equal(section.hidden, false);
  assert.equal(provider.disabled, false);
  assert.equal(get('save').disabled, false);
  assert.equal(provider.value, 'builtin');
  assert.doesNotMatch(status.textContent, /updating|正在更新/i);
  provider.value = 'tavily';
  provider.fire('change');
  input.value = 'fixture-only-key';
  get('save').fire('click');
  await tick();
  assert.deepEqual(writes[0], {expected_revision: 'r1', provider: 'tavily', api_key: 'fixture-only-key'});
  assert.equal(input.value, '');
  assert.match(status.textContent, /encrypted/i);
  setWebLocale('zh-CN');
  controller.relocalize();
  assert.match(status.textContent, /本机加密/);
  get('clear').fire('click');
  await tick();
  assert.deepEqual(writes[1], {expected_revision: 'r2', provider: 'tavily', clear_api_key: true});
  provider.value = 'searxng';
  provider.fire('change');
  assert.equal(get('key-box').hidden, true);
  assert.equal(get('url-box').hidden, false);
  url.value = 'http://127.0.0.1:8080';
  get('save').fire('click');
  await tick();
  assert.deepEqual(writes[2], {expected_revision: 'r3', provider: 'searxng', base_url: 'http://127.0.0.1:8080'});
  search = {provider: 'builtin', revision: 'other'};
  get('save').fire('click');
  await tick();
  assert.equal(provider.value, 'builtin');
  assert.match(status.textContent, /已变更/);
  const enabled = dom.select('#assistant-tools-enabled');
  enabled.checked = false;
  enabled.fire('change');
  await tick();
  // Web Search is a node-level service and remains visible even when the default role disables tools.
  assert.equal(section.hidden, false);
  dialog.close();
  assert.equal(input.value, '');
});
