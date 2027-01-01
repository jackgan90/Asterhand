import test from 'node:test';
import assert from 'node:assert/strict';
import {validateRequest} from '../web/platform/admin-transport.mjs';
import {commandView} from '../web/management-commands.mjs';
import {commandDirectory, commandRunStates, commandData} from '../web/local-commands-data.mjs';
import {editingSession, liveEditors} from '../web/sharedassets/live-editors.mjs';
import {createRouter} from '../web/shell/router.mjs';
import {createViewLifecycle} from '../web/shell/view-lifecycle.mjs';
import {createCloseGuard} from '../web/shell/close-guard.mjs';
import {newGraph} from '../web/graph-model.mjs';
import {t as translate} from '../web/sharedweb/i18n.mjs';
import {clockFixture, deferred, descendants, domFixture, tick} from './web-fixture.mjs';

const first = 'aaaaaaaaaaaaaaaa', second = 'bbbbbbbbbbbbbbbb';
function definition(id, name) {
  const graph = newGraph();
  Object.assign(graph.nodes[1], {name:'compile', script:'C:\\build.ps1'});
  return {id, name, graph, revision: id + '-version', description: '', aliases: []};
}

test('editing sessions retain identity across visibility changes and end without a dialog', async () => {
  const editing = editingSession(), bridge = liveEditors();
  const slot = bridge.register({editingSession: editing, target: () => ({kind:'command', command_id:first}), read: () => ({})});
  const list = () => bridge.execute({action:'list'});
  assert.deepEqual(await list(), []);
  editing.begin();
  const [one] = await list();
  assert.deepEqual(await list(), [one]);
  editing.end();
  await assert.rejects(bridge.execute({action:'get', editor:one.draft_id}), {code:'editor_closed'});
  editing.begin();
  const [two] = await list();
  assert.notEqual(one.draft_id, two.draft_id);
  slot.dispose();
  assert.deepEqual(await list(), []);
});

test('10,000 summaries keep one revision, with bounded run requests and no implicit detail loads', async () => {
  const pages = [], batches = [];
  const request = async (op, body) => {
    if (op === 'commands.list_page') {
      const {offset, limit, revision} = body;
      assert.equal(revision, offset ? 'directory' : '');
      pages.push(offset);
      const items = Array.from({length: Math.min(10000-offset, limit)}, (_, index) => ({id:String(offset+index)}));
      return {revision:'directory', items, total:10000, next_offset:offset+items.length<10000 ? offset+items.length : undefined};
    }
    assert.equal(op, 'commands.state');
    assert.ok(body.ids.length <= 256);
    batches.push(body.ids);
    return {runs:Object.fromEntries(body.ids.map(id => [id, {active_count:id === '9999' ? 1 : 0}]))};
  };
  const catalog = await commandDirectory(request);
  assert.equal(catalog.commands.length, 10000);
  assert.equal(pages.length, 50);
  const runs = await commandRunStates(request, catalog.commands.map(item => item.id));
  assert.equal(batches.flat().length, 10000);
  assert.equal(runs['9999'].active_count, 1);
  await assert.rejects(commandDirectory(async (_op, {offset}) => ({
    revision:offset?'changed':'first', items:[{}], total:2, next_offset:1,
  })), {code:'conflict'});
});

test('an uncertain command write keeps the original operation identity for explicit retry', async () => {
  const writes = [];
  const data = commandData({admin:{request:async (op, body) => {
    writes.push({op, body});
    if (writes.length === 1) throw new Error('lost');
    return {command_id:first, revision:'next', receipt:{state:'completed'}};
  }}});
  const command = definition(first, 'build');
  await assert.rejects(data.write(command, false), /lost/);
  await assert.rejects(data.write({...command, name:'other'}, false), {code:'result_unknown'});
  const result = await data.write(command, false);
  assert.equal(result.revision, 'next');
  assert.equal(writes.length, 2);
  assert.deepEqual(writes[0], writes[1]);
  assert.equal(writes[0].body.expected_revision, command.revision);
  assert.equal(data.uncertain, false);
});

function fixture(t) {
  const dom = domFixture(), clock = clockFixture();
  const panel = dom.select('#local-commands'), form = dom.select('#command-form');
  for (const name of ['name','aliases','description','allow_concurrent','notify_on_completion','timeout','timeout_unit']) {
    form.elements[name] = dom.document.createElement('input');
  }
  form.elements.namedItem = name => form.elements[name];
  panel.append(dom.select('#registered-commands'), dom.select('#commands-properties'));
  dom.select('#command-delete').tagName = 'BUTTON';
  form.append(dom.select('#commands-metadata'), dom.select('#command-graph-editor'), dom.select('#command-delete'));
  const previous = {document:globalThis.document, setTimeout:globalThis.setTimeout, clearTimeout:globalThis.clearTimeout};
  Object.assign(globalThis, {document:dom.document, setTimeout:clock.setTimeout, clearTimeout:clock.clearTimeout});
  const calls = [], prompt = [], badges = [], records = new Map([[first,definition(first,'alpha')],[second,definition(second,'beta')]]);
  const runs = {};
  const admin = {request:async (op, body) => {
    validateRequest(op, body);
    calls.push({op, body});
    if (op === 'automation.human_call') {
      const {command_id, expected_revision, ...fields} = body.arguments;
      records.set(command_id, {id:command_id, ...fields, revision:'child-version'});
      return {receipt:{state:'completed', result:{command_id, revision:'child-version'}}};
    }
    if (op === 'commands.list_page') return {revision:'all', items:[...records.values()].map(({graph,...item})=>item), total:records.size};
    if (op === 'commands.get') return structuredClone(records.get(body.id));
    if (op === 'commands.state') return {runs:structuredClone(runs)};
    if (op === 'commands.open_logs') return {opened:true};
    if (op === 'commands.pick_script') return {path:'D:\\tools\\picked.ps1'};
    if (op === 'commands.save' || op === 'commands.delete') {
      const id = body.id ?? body.command.id;
      if (body.command) records.set(id,{...body.command,revision:'new-version'});
      else records.delete(id);
      return {command_id:id,revision:'new-version',receipt:{state:'completed'}};
    }
    throw Error(op);
  }};
  const confirm = () => { const next = deferred(); prompt.push(next); return next.promise; };
  const scope = {active:true};
  const shell = {
    context:() => ({actions:{confirm}, session:()=>scope, listen:(el,event,fn)=>el.addEventListener(event,fn)}),
    badge:(_domain,state)=>badges.push(state),
  };
  const editors = liveEditors(), commands = commandView(shell);
  const reports = [];
  const guard = createCloseGuard({choose:async () => 'save'}, {report:error => reports.push(error)});
  const life = createViewLifecycle({commands,settings:{}}, {
    admin:{request:(...args) => admin.request(...args)}, editors, navigate:target => router.navigate(target), onCloseCheck:guard.register, isPrimaryMod:event=>event.ctrlKey,
  });
  const router = createRouter({...life, commands});
  t.after(() => {
    router.dispose(); life.dispose(); guard.dispose();
    Object.assign(globalThis, previous);
  });
  const show = async command_id => {
    assert.equal(await router.navigate({view:'commands',command_id}),true);
    await tick();
  };
  return {...dom,clock,panel,form,runs,admin,reports,calls,prompt,badges,records,editors,guard,life,router,show,
    graph:()=>descendants(dom.select('#command-graph-editor')),
    callsTo:op=>calls.filter(call=>call.op===op)};
}

function key(target, key, options = {}, type = 'keydown') {
  const event = new Event(type, {cancelable:true});
  Object.assign(event, {key,...options});
  target.dispatchEvent(event);
  return event;
}

test('deep links from settings preserve a dirty graph, undo history and the route until consent', async t => {
  const h = fixture(t);
  await h.show(first);
  assert.deepEqual(h.callsTo('commands.get').map(call=>call.body.id), [first]);
  const card = h.graph().find(el=>el.dataset.kind==='script');
  key(card,'ArrowRight'); key(card,'ArrowRight',{},'keyup');
  const undo = h.graph().find(el=>el.className==='quiet graph-undo');
  assert.equal(undo.disabled,false);
  assert.equal(h.badges.at(-1).dirty,true);
  await h.router.navigate({view:'settings'});
  const [active] = await h.editors.execute({action:'list'});
  assert.equal(active.target.command_id,first);
  await h.router.navigate({});
  assert.equal(h.router.current().view,'settings');
  const different = () => h.router.navigate({view:'commands',command_id:second});
  const blocked = different(); await tick();
  h.prompt.shift().resolve(false);
  assert.equal(await blocked,false);
  assert.equal(h.router.current().view,'settings');
  assert.equal(undo.disabled,false);
  await h.show(first);
  assert.equal(h.callsTo('commands.get').length,1);
  assert.equal(h.form.dataset.dirty,'true');
  const stale = different(); await tick();
  h.form.elements.description.value='newer revision'; h.form.fire('input');
  h.prompt.shift().resolve(true);
  assert.equal(await stale,false);
  assert.equal(h.router.current().command_id,first);
  const accepted = different(); await tick();
  h.prompt.shift().resolve(true);
  assert.equal(await accepted,true); await tick();
  assert.equal(h.form.elements.name.value,'beta');
  assert.equal(undo.disabled,true);
  assert.equal(h.form.dataset.dirty,'false');
});

test('command focus mode, browse, Ctrl+S, run locks, visibility and close-save share one editor', async t => {
  const h=fixture(t);
  await h.show(first);
  const [ref]=await h.editors.execute({action:'list'});
  assert.equal(h.badges.find(entry => entry.count).count, 2);
  assert.equal(h.select('#commands-metadata').hidden,true);
  h.select('#commands-properties').fire('click');
  assert.equal(h.select('#commands-metadata').hidden,false);
  h.graph().find(el=>el.className?.includes('graph-fullscreen')).onclick();
  assert.equal(h.panel.dataset.focusMode,'true');
  key(h.document,'Escape');
  assert.equal(h.panel.dataset.focusMode,'false');
  const path=h.graph().find(el=>el.className==='command-script-path');
  path.children[1].fire('click'); await tick();
  assert.equal(path.children[0].value,'D:\\tools\\picked.ps1');
  assert.equal(h.callsTo('commands.pick_script').length,1);
  assert.equal(key(h.document,'s',{ctrlKey:true}).defaultPrevented,true); await tick();
  const saved=h.callsTo('commands.save')[0].body;
  assert.equal(saved.expected_revision,ref.target.baseline_revision);
  assert.ok(saved.operation_id);
  assert.equal(h.form.dataset.dirty,'false');
  const [updated]=await h.editors.execute({action:'list'});
  h.life.setVisible(false);
  const count=h.callsTo('commands.state').length;
  await h.clock.fire(1000);
  assert.equal(h.callsTo('commands.state').length,count);
  assert.deepEqual(await h.editors.execute({action:'list'}),[updated]);
  h.runs[first]={run_id:'run',active_count:1,phase:'running'};
  h.life.setVisible(true); await tick();
  assert.equal(h.select('#command-delete').disabled,true);
  key(h.document,'s',{ctrlKey:true}); await tick();
  assert.equal(h.callsTo('commands.save').length,1);
  delete h.runs[first]; await h.clock.fire(1000);
  h.form.elements.description.value='edit'; h.form.fire('input');
  assert.equal(await h.guard.request(),true);
  assert.equal(h.callsTo('commands.save').length,2);
});

test('delete confirmation cannot authorize a newer object revision', async t => {
  const h=fixture(t);
  await h.show(first);
  h.select('#command-delete').fire('click');
  h.records.get(first).revision='competing';
  h.life.changed('commands'); await tick();
  h.prompt.shift().resolve(true); await tick();
  assert.equal(h.callsTo('commands.delete').length,0);
  assert.equal(h.form.elements.name.value,'alpha');
});


test('background editor commit reuses its child ID and handles a replayed receipt', async t => {
  const h = fixture(t);
  await h.show(first);
  h.form.elements.description.value = 'external save';
  h.form.fire('input');
  h.life.setVisible(false);
  const execute = h.editors.execute;
  const [{draft_id:editor}] = await execute({action:'list'});
  const {revision, target} = await execute({action:'get', editor});
  const result = await execute({action:'commit', editor, expected_revision:revision, operation_id:'child'});
  assert.equal(result.state, 'saved');
  const [call] = h.callsTo('automation.human_call');
  assert.equal(call.body.operation, 'commands_patch');
  assert.equal(call.body.operation_id, 'child');
  assert.equal(call.body.arguments.command_id, first);
  assert.equal(call.body.arguments.expected_revision, target.baseline_revision);
  assert.equal(h.form.dataset.dirty, 'false');
  assert.equal((await execute({action:'list'}))[0].target.baseline_revision, 'child-version');
  assert.equal(h.callsTo('commands.save').length, 0);
});

test('rejecting an oversized command locally leaves manual and editor saves retryable', async () => {
  const oversized = definition(first, 'large');
  oversized.graph.nodes[1].script = 'x'.repeat(1024 * 1024);
  const data = commandData({admin:{request(op, body) {
    validateRequest(op, body);
    return {command_id:first, revision:'next', receipt:{state:'completed'}};
  }}});
  for (const id of ['', 'child']) {
    await assert.rejects(data.write(oversized, false, id), {code:'request_too_large'});
    assert.equal(data.uncertain, false);
  }
  assert.equal((await data.write(definition(first, 'short'), false)).revision, 'next');
});


test('delete uses the selected revision and updates the count without loading another command', async t => {
  const h = fixture(t);
  await h.show(first);
  h.select('#command-delete').fire('click');
  h.prompt.shift().resolve(true); await tick();
  const [deletion] = h.callsTo('commands.delete');
  assert.equal(deletion.body.id, first);
  assert.equal(deletion.body.expected_revision, first + '-version');
  assert.ok(deletion.body.operation_id);
  assert.deepEqual(h.callsTo('commands.get').map(call => call.body.id), [first]);
  assert.deepEqual(h.badges.filter(item => item.count).map(item => item.count), [2, 1]);
  assert.equal(h.select('#commands-metadata').hidden, false);
  assert.equal(h.form.elements.name.value, '');
});

test('filtering the command directory polls visible rows plus the hidden selected command', async t => {
  const h = fixture(t);
  await h.show(first);
  const search = h.select('#commands-search');
  search.value = 'beta';
  search.fire('input'); await tick();
  assert.deepEqual(h.callsTo('commands.state').at(-1).body.ids, [first, second]);
  search.value = 'missing';
  search.fire('input'); await tick();
  assert.deepEqual(h.callsTo('commands.state').at(-1).body.ids, [first]);
  assert.equal(h.form.elements.name.value, 'alpha');
});

function graphFields(h) {
  const find = name => h.graph().find(el => el.className === name);
  return {
    script: find('command-script-path').children[0],
    timeout: descendants(find('graph-more')).find(el => el.type === 'number'),
    error: find('graph-error'), status: h.select('#commands-status'), metadata: h.select('#commands-metadata'),
  };
}

for (const mode of ['new', 'existing']) {
  test(`saving ${mode === 'new' ? 'a new' : 'an existing'} command with no script shows only the inline graph error`, async t => {
    const h = fixture(t);
    await h.show(mode === 'new' ? undefined : first);
    const {script, error, status, metadata} = graphFields(h);
    if (mode === 'new') {
      h.form.elements.name.value = 'new-command';
      h.form.fire('input');
      h.select('#commands-properties').fire('click');
    } else {
      script.value = '';
      script.fire('input');
    }
    assert.equal(metadata.hidden, true);
    h.form.fire('submit');
    await tick();
    const node = mode === 'new' ? translate('web.graph.default_name', {index: 1}) : 'compile';
    assert.equal(error.textContent, translate('err.graph.node', {node}));
    assert.equal(status.textContent, '');
    assert.equal(metadata.hidden, true);
    assert.equal(h.callsTo('commands.save').length, 0);
    script.value = 'D:\\fixed.ps1';
    script.fire('input');
    assert.equal(error.textContent, '');
    assert.equal(status.textContent, translate('web.commands.unsaved_changes'));
  });
}

test('close-save returns to the graph and reports its inline error while metadata stays closed', async t => {
  const h = fixture(t);
  await h.show(first);
  const {script, error, status, metadata} = graphFields(h);
  script.value = '';
  script.fire('input');
  await h.router.navigate({view:'settings'});
  assert.equal(await h.guard.request(), false);
  assert.equal(h.router.current().view, 'commands');
  assert.equal(error.textContent, translate('err.graph.node', {node:'compile'}));
  assert.equal(h.reports[0].message, error.textContent);
  assert.equal(status.textContent, '');
  assert.equal(metadata.hidden, true);
});

test('step and command timeouts report the same validation failure in their respective editors', async t => {
  const h = fixture(t);
  await h.show(first);
  const {timeout, error, status, metadata} = graphFields(h);
  timeout.value = '10000000000';
  timeout.fire('input');
  key(h.document, 's', {ctrlKey:true});
  await tick();
  assert.equal(error.textContent, translate('err.localcmd.invalid_timeout'));
  assert.equal(status.textContent, '');
  assert.equal(metadata.hidden, true);
  timeout.value = '30';
  timeout.fire('input');
  h.form.elements.timeout.value = '10000000000';
  h.form.fire('submit');
  await tick();
  assert.equal(error.textContent, '');
  assert.equal(status.textContent, translate('err.localcmd.invalid_timeout'));
  assert.equal(metadata.hidden, false);
  assert.equal(h.callsTo('commands.save').length, 0);
});

test('native step timeout validation before submit stays inline through close-save', async t => {
  const h = fixture(t);
  await h.show(first);
  const {timeout, error, status, metadata} = graphFields(h);
  timeout.value = '0';
  timeout.fire('input');
  h.form.elements.name.validity = h.form.elements.timeout.validity = {valid:true};
  h.form.checkValidity = () => {
    // The DOM fixture does not propagate capture events from descendants.
    const invalid = new Event('invalid', {cancelable:true});
    Object.defineProperty(invalid, 'target', {value:timeout});
    h.select('#command-graph-editor').dispatchEvent(invalid);
    assert.equal(invalid.defaultPrevented, true);
    return false;
  };
  await h.router.navigate({view:'settings'});
  assert.equal(await h.guard.request(), false);
  assert.equal(error.textContent, translate('err.localcmd.invalid_timeout'));
  assert.equal(h.reports[0].message, error.textContent);
  assert.equal(status.textContent, '');
  assert.equal(metadata.hidden, true);
  assert.equal(h.callsTo('commands.save').length, 0);
});

test('server graph errors stay in the command status without opening metadata on close-save', async t => {
  const h = fixture(t);
  await h.show(first);
  const {script, error, status, metadata} = graphFields(h);
  script.value = 'D:\\build.exe';
  script.fire('input');
  const original = h.admin.request;
  for (const [failure, message] of [
    [{messageKey:'err.localcmd.unsupported_ext', messageArgs:{graph_node:'compile'}},
      translate('err.graph.script', {node:'compile', err:translate('err.localcmd.unsupported_ext')})],
    [{message_key:'err.graph.edge'}, translate('err.graph.edge')],
  ]) {
    h.admin.request = async (op, ...args) => {
      if (op === 'commands.save') throw {...failure, status:400};
      return original(op, ...args);
    };
    await h.router.navigate({view:'settings'});
    assert.equal(await h.guard.request(), false);
    assert.equal(h.router.current().view, 'commands');
    assert.equal(status.textContent, message);
    assert.equal(h.reports.at(-1).message, message);
    assert.equal(error.textContent, '');
    assert.equal(metadata.hidden, true);
  }
});

test('close-save reveals the hidden command and reports validation and write errors', async t => {
  const h = fixture(t);
  await h.show(first);
  h.form.elements.name.value = '';
  h.form.fire('input');
  h.form.checkValidity = () => h.form.elements.name.value !== '';
  let revealed;
  h.form.reportValidity = () => {
    revealed = h.router.current().view;
    return h.form.checkValidity();
  };
  await h.router.navigate({view:'settings'});
  assert.equal(await h.guard.request(), false);
  assert.equal(revealed, 'commands');
  assert.equal(h.select('#commands-metadata').hidden, false);
  assert.equal(h.callsTo('commands.save').length, 0);
  assert.ok(h.reports[0].message);
  assert.equal(h.reports[0].message, h.select('#commands-status').textContent);
  h.form.elements.name.value = 'other';
  h.form.fire('input');
  await h.router.navigate({view:'settings'});
  const original = h.admin.request;
  h.admin.request = async (op, ...args) => {
    if (op === 'commands.save') throw Object.assign(new Error('server conflict'), {status:409});
    return original(op, ...args);
  };
  assert.equal(await h.guard.request(), false);
  assert.equal(h.router.current().view, 'commands');
  assert.equal(h.form.elements.name.value, 'other');
  assert.match(h.reports[1].message, /server conflict/);
  assert.equal(h.reports[1].message, h.select('#commands-status').textContent);
});

test('external command writes refresh summaries without refilling a draft or reloading the directory on open logs', async t => {
  const h = fixture(t);
  h.runs[first] = {run_id:'run', phase:'finished', result:'success'};
  await h.show(first);
  h.form.elements.description.value = 'unsaved';
  h.form.fire('input');
  const before = h.callsTo('commands.list_page').length;
  h.select('#command-logs').fire('click');
  await tick();
  assert.equal(h.callsTo('commands.open_logs').length, 1);
  assert.equal(h.callsTo('commands.list_page').length, before);
  const third = 'cccccccccccccccc';
  h.records.set(third, definition(third, 'gamma'));
  h.records.get(first).revision = 'another-window';
  h.life.changed('commands');
  await tick();
  assert.equal(h.callsTo('commands.list_page').length, before + 1);
  assert.equal(h.callsTo('commands.get').length, 1);
  assert.ok(h.callsTo('commands.state').at(-1).body.ids.includes(third));
  assert.equal(h.form.elements.description.value, 'unsaved');
  assert.equal(h.form.dataset.dirty, 'true');
});

function holdNext(h, operation) {
  const gate = deferred(), original = h.admin.request;
  h.admin.request = async (op, ...args) => {
    const reply = original(op, ...args);
    if (op === operation) {
      h.admin.request = original;
      await gate.promise;
    }
    return reply;
  };
  return gate.resolve;
}

test('a deep link to a cached command replays the directory change queued behind settings', async t => {
  const h = fixture(t);
  await h.show(first);
  await h.router.navigate({view:'settings'});
  const third = 'cccccccccccccccc';
  h.records.set(third, definition(third, 'gamma'));
  h.life.changed('commands');
  h.life.changed('commands');
  const release = holdNext(h, 'commands.get');
  assert.equal(await h.router.navigate({view:'settings', command_id:second}), true);
  assert.equal(h.callsTo('commands.get').at(-1).body.id, second);
  assert.equal(h.callsTo('commands.list_page').length, 1);
  release();
  await tick();
  assert.equal(h.callsTo('commands.list_page').length, 2);
  assert.deepEqual(h.callsTo('commands.get').map(call => call.body.id), [first, second]);
  assert.equal(h.select('#registered-commands').children.length, 3);
  assert.ok(h.callsTo('commands.state').at(-1).body.ids.includes(third));
  assert.equal(h.router.current().command_id, second);
  assert.equal(h.form.elements.name.value, 'beta');
});

test('command changes during browse and save coalesce until the editor is unlocked and visible', async t => {
  const h = fixture(t);
  await h.show(first);
  const path = h.graph().find(el => el.className === 'command-script-path');
  const releasePicker = holdNext(h, 'commands.pick_script');
  path.children[1].fire('click');
  h.life.changed('commands');
  h.life.changed('commands');
  assert.equal(h.callsTo('commands.list_page').length, 1);
  releasePicker();
  await tick();
  assert.equal(h.callsTo('commands.list_page').length, 2);
  assert.equal(path.children[0].value, 'D:\\tools\\picked.ps1');
  assert.equal(h.form.dataset.dirty, 'true');

  for (const changedWhileHidden of [false, true]) {
    const before = h.callsTo('commands.list_page').length;
    const releaseSave = holdNext(h, 'commands.save');
    h.form.elements.description.value += 'edit';
    h.form.fire('input');
    key(h.document, 's', {ctrlKey:true});
    h.life.changed('commands');
    h.life.setVisible(false);
    if (changedWhileHidden) h.life.changed('commands');
    releaseSave();
    await tick();
    assert.equal(h.callsTo('commands.list_page').length, before);
    h.life.setVisible(true);
    await tick();
    assert.equal(h.callsTo('commands.list_page').length, before + 1);
    assert.equal(h.router.current().command_id, first);
    assert.equal(h.form.dataset.dirty, 'false');
    assert.equal(h.form.elements.name.value, 'alpha');
  }
});
