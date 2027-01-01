import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {clockFixture, domFixture, tick} from './web-fixture.mjs';
import {t} from '../internal/quickinput/assets/i18n.mjs';

const assets = new URL('../internal/quickinput/assets/', import.meta.url);
const read = path => readFile(new URL(path, assets), 'utf8');

test('log title bar uses compact desktop chrome, three adjoining controls and eight resize edges', async () => {
  const html = await read('command-log.html'), css = await read('command-log.css');
  const chrome = await read('../../../web/sharedassets/desktop-chrome.css');
  assert.match(html, /href="\.\.\/\.\.\/\.\.\/web\/sharedassets\/tokens.css"/);
  assert.match(html, /href="\.\.\/\.\.\/\.\.\/web\/sharedassets\/desktop-chrome.css"/);
  assert.match(html, /<header id="log-titlebar" class="desktop-titlebar" data-height="compact">/);
  assert.match(chrome, /\.desktop-titlebar\[data-height="compact"\] \{ --titlebar-height: 36px;/);
  const header = html.slice(html.indexOf('<header'), html.indexOf('</header>'));
  assert.deepEqual([...header.matchAll(/\bid="log-([^"]+)"/g)].map(match => match[1]), [
    'titlebar', 'name', 'state', 'elapsed', 'drag', 'stop', 'menu', 'encoding', 'controls', 'minimize', 'maximize', 'close',
  ]);
  assert.deepEqual([...header.matchAll(/data-action="([^"]+)"/g)].map(match => match[1]), ['minimize', 'maximize_toggle', 'close']);
  assert.match(css, /#log-controls::before\s*\{[^}]*width:1px/);
  assert.match(html, /id="log-resize-grips" class="desktop-resize-grips"/);
  assert.deepEqual([...html.matchAll(/class="grip-([a-z]+)"/g)].map(match => match[1]).sort(),
    ['e', 'n', 'ne', 'nw', 's', 'se', 'sw', 'w']);
  assert.doesNotMatch(await read('command-log.mjs'), /managementipc|desktop-bridge\.mjs/);
});

const run = {
  run_id: 'run-1', sequence: 1, command: {name: 'Demo', kind: 'graph'},
  started_at: '2026-05-01T00:00:00Z', elapsed_seconds: 12.5, phase: 'running',
  nodes: [{node_id: 'a', kind: 'script', name: 'build', phase: 'running'}],
};

function reply(command) {
  if (command.action === 'runs') return {runs: {round_id: 'round-1', latest_run_id: run.run_id, runs: [run]}};
  if (command.action === 'status') return {run};
  const start = command.cursor ?? 100;
  const text = start === 0 ? 'history\nselected output\n' : 'last line\n';
  // Unnamed sources in the merged view use a localized prefix.
  const chunk = {node_id: command.node_id || '', stream: 'stdout', data: Buffer.from(text).toString('base64')};
  return {log: {run, chunks: [chunk], start, next: start + 100, previous: 0, end: start !== 0}};
}

// Exercise the actual entry module and command client with a deterministic host.
async function logWindow(testCase, options = {}) {
  const {document, select} = domFixture(), clock = clockFixture();
  const root = document.documentElement;
  root.style = {setProperty(name, value) { this[name] = value; }};
  const webview = new EventTarget(), window = new EventTarget(), sent = [];
  window.chrome = {webview};
  const send = data => webview.dispatchEvent(new MessageEvent('message', {data}));
  webview.postMessage = message => {
    sent.push(message);
    if (message.kind === 'command') send({kind: 'command_result', id: message.id, response: reply(message.command)});
  };
  const previous = new Map();
  for (const [name, value] of Object.entries({document, window, setTimeout: clock.setTimeout, clearTimeout: clock.clearTimeout})) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    globalThis[name] = value;
  }
  testCase.after(() => {
    window.dispatchEvent(new Event('pagehide'));
    for (const [name, desc] of previous) {
      if (desc) Object.defineProperty(globalThis, name, desc);
      else delete globalThis[name];
    }
  });
  select('#log-encoding').value = 'utf-8';
  await import(new URL('command-log.mjs?' + encodeURIComponent(testCase.name), assets));
  assert.deepEqual(sent, [{version: 1, kind: 'ready', generation: ''}]);
  select('#log-close').fire('click');
  assert.equal(sent.length, 1, 'ignore actions before the host supplies a generation');
  send({kind: 'init', generation: 'g1', command_id: 'cmd', theme: 'star', locale: 'en-US',
    platform: 'windows', chrome: {controls_position: 'right', titlebar_inset_left: 0}, window_state: 'normal', ...options});
  await tick();
  assert.equal(sent[1].kind, 'initialized');
  assert.equal(select('#log-name').textContent, run.command.name);
  assert.equal(select('#log-state').textContent, t('common.command.running'));
  assert.equal(select('#log-elapsed').textContent, t('common.command.elapsed', {seconds: '12.5'}));
  return {select, root, send, sent, clock, window};
}

const press = (button = 0, control = false) => ({button, target: {closest: () => control ? {} : null}});
const actions = sent => sent.filter(message => message.kind === 'window_action');

test('log actions include only the version, kind, generation and local action, and respect window state', async testCase => {
  const {select, root, send, sent, window} = await logWindow(testCase);
  const header = select('#log-titlebar'), maximize = select('#log-maximize');
  assert.equal(root.dataset.controlsPosition, 'right');
  assert.equal(select('#log-controls').hidden, false);
  assert.equal(root.dataset.maximized, 'false');
  assert.equal(select('#log-resize-grips').hidden, false);
  assert.equal(maximize.title, t('common.window.maximize'));
  select('#log-minimize').fire('click');
  maximize.fire('click');
  send({kind: 'window_state', window_state: 'maximized'});
  assert.equal(root.dataset.maximized, 'true');
  assert.equal(select('#log-resize-grips').hidden, true);
  assert.equal(maximize.getAttribute('aria-label'), t('common.window.restore'));
  send({kind: 'window_state', generation: 'old', window_state: 'normal'});
  assert.equal(root.dataset.maximized, 'true');
  header.onmousedown(press()); // Windows drags the native caption region.
  header.ondblclick(press(0, true));
  header.ondblclick(press(1));
  header.ondblclick(press());
  send({kind: 'window_state', window_state: 'normal'});
  assert.equal(select('#log-resize-grips').hidden, false);
  assert.equal(maximize.title, t('common.window.maximize'));
  select('#log-close').fire('click');
  window.dispatchEvent(new Event('pagehide'));
  select('#log-close').fire('click');
  assert.deepEqual(actions(sent), ['minimize', 'maximize_toggle', 'maximize_toggle', 'close']
    .map(action => ({version: 1, generation: 'g1', kind: 'window_action', action})));
});

test('native-left reserves at least 76px and delegates only left-button title drags', async testCase => {
  const {select, root, sent} = await logWindow(testCase, {platform: 'macos',
    chrome: {controls_position: 'native-left', titlebar_inset_left: 42}, window_state: 'maximized'});
  assert.equal(root.dataset.platform, 'macos');
  assert.equal(root.dataset.controlsPosition, 'native-left');
  assert.equal(root.style['--titlebar-inset-left'], '76px');
  assert.equal(select('#log-controls').hidden, true);
  assert.equal(select('#log-resize-grips').hidden, true);
  const header = select('#log-titlebar');
  header.onmousedown(press(2));
  header.onmousedown(press(0, true));
  header.onmousedown(press());
  assert.deepEqual(actions(sent), [{version: 1, generation: 'g1', kind: 'window_action', action: 'start_drag'}]);
});

// Model the DOM resetting selection offsets when an existing Text node changes.
// Replacing the text node itself would invalidate the user's range completely.
function selectBackwards(testCase, span, text) {
  let value = span.textContent;
  const index = value.indexOf(text);
  assert.ok(index >= 0);
  const node = {
    get nodeValue() { return value; },
    set nodeValue(next) { value = next; selection.anchorOffset = selection.focusOffset = 0; },
  };
  span.firstChild = node;
  Object.defineProperty(span, 'textContent', {get: () => value});
  const selection = {
    anchorNode: node, anchorOffset: index + text.length, focusNode: node, focusOffset: index,
    setBaseAndExtent(anchorNode, anchorOffset, focusNode, focusOffset) {
      Object.assign(this, {anchorNode, anchorOffset, focusNode, focusOffset});
    },
  };
  globalThis.getSelection = () => selection;
  testCase.after(() => { delete globalThis.getSelection; });
  return () => {
    assert.equal(selection.anchorNode, node);
    assert.equal(selection.focusNode, node);
    assert.equal(value.slice(selection.focusOffset, selection.anchorOffset), text);
  };
}

test('theme and locale changes preserve split panes, history, selection, encoding and independent follow state', async testCase => {
  const {select, root, send, sent, clock} = await logWindow(testCase);
  const layout = select('#log-columns'), graph = select('#log-graph'), encoding = select('#log-encoding');
  const [all, build] = select('#log-nodes').children;
  build.fire('click');
  await tick();
  assert.equal(graph.dataset.mode, 'selected');
  assert.equal(layout.dataset.mode, 'split');
  encoding.value = 'gbk';
  encoding.fire('change');
  await tick();
  const [combined, script] = layout.children;
  combined.querySelectorAll('.log-pane-earlier')[0].fire('click');
  await tick();
  const [mergedOutput, scriptOutput] = layout.querySelectorAll('.log-pane-output');
  const [mergedSpan] = mergedOutput.querySelectorAll('span');
  const selectionIntact = selectBackwards(testCase, mergedSpan, 'selected output');
  const later = combined.querySelectorAll('.log-pane-later')[0];
  later.focus();
  layout.scrollTop = 91;
  mergedOutput.scrollTop = 57;
  scriptOutput.scrollTop = 33;
  send({kind: 'window_state', window_state: 'maximized'});
  const requestsBefore = sent.length;
  for (const [locale, theme] of [['zh-CN', 'frost'], ['en-US', 'star']]) {
    send({kind: 'theme', theme});
    send({kind: 'locale', locale});
    assert.equal(root.dataset.theme, theme);
    assert.equal(root.lang, locale);
    assert.equal(select('#log-maximize').title, t('common.window.restore'));
    assert.equal(select('#log-minimize').title, t('common.window.minimize'));
    assert.equal(select('#log-close').title, t('common.window.close'));
    assert.equal(select('#log-state').textContent, t('common.command.running'));
    assert.equal(select('#log-elapsed').textContent, t('common.command.elapsed', {seconds: '12.5'}));
    assert.equal(encoding.value, 'gbk');
    assert.equal(layout.children[0], combined);
    assert.equal(layout.children[1], script);
    assert.equal(layout.scrollTop, 91);
    assert.equal(mergedOutput.scrollTop, 57);
    assert.equal(scriptOutput.scrollTop, 33);
    assert.equal(mergedOutput.querySelectorAll('span')[0], mergedSpan);
    assert.ok(mergedSpan.textContent.startsWith(t('common.graph.log_prefix', {name: t('common.graph.unnamed')})));
    selectionIntact();
    assert.equal(all.getAttribute('aria-pressed'), 'true');
    assert.equal(build.getAttribute('aria-pressed'), 'true');
    assert.equal(later.hidden, false);
    assert.equal(later.textContent, t('common.command.later'));
    assert.equal(document.activeElement, later);
    assert.equal(script.querySelectorAll('.log-pane-latest')[0].hidden, true);
  }
  assert.equal(sent.length, requestsBefore, 'appearance changes must not refetch data or reset the reader');
  const changes = [];
  for (const name of ['disabled', 'hidden']) {
    const stop = select('#log-stop'), value = stop[name];
    Object.defineProperty(stop, name, {get: () => value, set: next => changes.push([name, next])});
  }
  await clock.fire(500);
  await tick();
  const reads = sent.slice(requestsBefore).filter(item => item.command?.action === 'read_log');
  assert.deepEqual(reads.map(message => message.command.node_id), ['a'], 'only the following pane may poll');
  assert.deepEqual(changes, [], 'the stop button must stay stable on status refresh');
  selectionIntact();
  later.fire('click');
  await tick();
  assert.equal(sent.at(-1).command.cursor, 100, 'the historical pane resumes from its own next page');
});
