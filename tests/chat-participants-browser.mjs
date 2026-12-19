// Exercise the actual QuickInput HTML, editor and chat modules in a clean
// browser profile. Only native bridge replies are simulated. No node is used.
import assert from 'node:assert/strict';
import {mkdir, readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.join(repo, 'output', 'playwright', 'chat-participants');
const modulePath = process.env.ASTERHAND_PLAYWRIGHT_MODULE;
const executablePath = process.env.ASTERHAND_BROWSER_EXECUTABLE;
if (!modulePath || !executablePath) throw Error('Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE.');
const {chromium} = await import(pathToFileURL(modulePath).href);
const origin = 'https://quickinput.invalid';
const types = {'.html':'text/html', '.css':'text/css', '.js':'text/javascript', '.mjs':'text/javascript',
  '.woff2':'font/woff2', '.svg':'image/svg+xml'};

async function assets(route) {
  const url = new URL(route.request().url());
  const allowed = url.origin === origin && /^\/(?:internal\/quickinput\/assets|web)\//.test(url.pathname);
  const contentType = types[path.extname(url.pathname)];
  if (!allowed || !contentType) return route.abort();
  const body = await readFile(path.join(repo, url.pathname));
  await route.fulfill({body, contentType});
}

function mockBridge(locale) {
  const host = new EventTarget();
  const post = data => queueMicrotask(() => host.dispatchEvent(new MessageEvent('message', {data})));
  const local = {node_id:'local-b', role_id:'default'}, peer = {node_id:'remote-a', role_id:'default'};
  const nodes = [{...local,name:'Asterhand Dev B'}, {...peer,name:'Asterhand Dev A'}];
  const entries = [
    {id:'incoming', title:'Engine CI', source_node_id:peer.node_id, shared:true},
    {id:'personal', title:'Notes'},
    {id:'outgoing', title:'Translations', source_node_id:local.node_id, shared:true},
  ].map((entry, i) => ({...entry, updated_at:new Date(1797000000000 - 300000 * i).toISOString()}));
  const messages = [
    ['user', peer.node_id, 'Run the engine CI.'],
    ['assistant', local.node_id, 'The build is queued.'],
    ['user', local.node_id, 'I can check the results here.'],
  ].map(([role, author_node_id, text], i) => ({id:String(i), role, author_node_id, author_kind:role, blocks:[{type:'text',text}]}));
  window.chrome.webview = host;
  window.topics = entries;
  window.sent = [];
  window.hides = 0;
  window.native = post;
  window.read = [];
  window.decisions = [];
  const ticket = {approval_id:'remote-review', operation_id:'lesson-op', conversation_id:'ask-remote-a',
    target:peer, source_node_id:local.node_id, kind:'command'};
  entries[0].preview = 'Run the engine CI.';
  entries[0].unread = true;
  entries[0].activity_seq = 7;
  host.postMessage = ({kind, id, chat, height, command}) => {
    if (kind === 'resize') {
      window.layout = {kind:'layout_applied', generation:'example', id, height};
      if (!window.delayResize) post({...window.layout, height:innerHeight});
    }
    if (kind === 'ready') post({kind:'init', generation:'example', revision:1, text:'', locale, theme:'dark'});
    if (kind === 'initialized') post({kind:'focus'});
    if (kind === 'hide') window.hides++;
    if (kind === 'command') {
      if (command.action !== 'list') throw Error('Unexpected command action ' + command.action);
      post({kind:'command_result',id,response:{entries:[{id:'sample',name:'Sample',state:'ready'}]}});
    }
    if (kind !== 'chat') return;
    const {action, target, conversation_id, relation_node_id} = chat;
    const response = {target:target.node_id ? target : local, queue:{entries:[], failures:[], revision:1}, can_send:true};
    if (action === 'hello') response.nodes = nodes;
    if (action === 'image_upload') {
      const {data,name} = chat.transfer;
      window.thumbnail = data;
      const size = atob(data).length;
      response.media = {id:'fixture',next:size,image:{id:'fixture',name,width:1,height:1,size}};
    }
    if (action === 'image_read') {
      response.media = {id:'fixture',data:window.thumbnail,next:atob(window.thumbnail).length,done:true};
    }
    if (action === 'inbox' && target.node_id === local.node_id && entries[0].unread) response.inbox = {unread_count:1,latest:entries[0]};
    if (action === 'inbox' && target.node_id === peer.node_id && entries[2].unread) response.inbox = {unread_count:1,latest:entries[2]};
    if (action === 'results') response.results = {next:0,items:[],has_more:false};
    if (action === 'prepare') response.conversation = {id:'ask-' + target.node_id,state:'ready'};
    if (action === 'list') response.conversations = target.node_id === local.node_id
      ? [...entries.slice(0, 2), ...(window.formerChats ?? [])].filter(row =>
        (!relation_node_id || (row.source_node_id || local.node_id) === relation_node_id) &&
        (!chat.membership || Boolean(row.past_membership) === (chat.membership === 'former')))
      : entries.slice(2);
    if (action === 'connect' || action === 'connection') response.connection = 'connected';
    if (action === 'select' || action === 'history') response.conversation =
      [...entries, ...(window.formerChats ?? [])].find(row => row.id === conversation_id);
    if (action === 'history') response.page = {messages:conversation_id === 'ask-remote-a' ?
      [{id:'hello-question',role:'user',author_kind:'user',author_node_id:local.node_id,blocks:[{type:'text',text:'hello'}]}] : messages};
    if (action === 'pending_approvals') response.pending_approvals = [
      {approval_id:'example-approval', conversation_id:'incoming', tool:'read', source_node_id:peer.node_id},
      ...(window.pending ? [ticket] : []),
    ];
    if (action === 'approval_details' && window.pending && conversation_id === ticket.conversation_id) {
      response.pending_approvals = [{...ticket,details:{id:ticket.approval_id,status:'pending',kind:'command',
        command_preview:'go test ./...', reason:'Verify engine build',can_allow_session:true,can_allow_always:true}}];
    }
    if (action === 'approve_tool') {
      window.decisions.push(chat);
      window.pending = false;
    }
    const receipt = {};
    if (action === 'enqueue') {
      window.sent.push(chat);
      if (conversation_id === 'ask-remote-a') entries.push({id:conversation_id,title:'New lesson',
        preview:chat.text,updated_at:'2026-12-13T11:00:00Z',source_node_id:local.node_id,shared:true});
      receipt.clear_sequence = chat.draft_revision;
      response.turn = {operation_id:chat.operation_id,conversation_id,user_message_id:conversation_id === 'ask-remote-a' ? 'hello-question' : 'followup',delivery:'accepted',run:'completed'};
    }
    const reply = () => post({kind:'chat_result', id, reply:{response,...receipt}});
    if (action === 'mark_read') {
      window.read.push(chat);
      const confirm = () => {entries.find(row => row.id === conversation_id).unread = false; reply();};
      if (window.delayRead) {window.confirmRead = confirm; return;}
      return confirm();
    }
    if (action === 'list' && window.pendingLists) return window.pendingLists.push(reply);
    if (action === 'peer_hello' && target.node_id === peer.node_id && window.slowPeer) {
      window.peerWaiting = true;
      return setTimeout(() => { window.peerWaiting = false; reply(); }, 10_000);
    }
    if (action === 'history' && window.historyGate) return window.historyGate(chat, response, reply);
    reply();
  };
}

async function checkMembership(browser, locale, width) {
  const context = await browser.newContext({locale, viewport:{width,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, locale);
  const page = await context.newPage();
  page.setDefaultTimeout(4500);
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  const get = id => page.locator('#chat-' + id);
  await get('unread').waitFor();
  const oldTitle = locale === 'zh-CN' ? '上次构建结果' : 'Previous build';
  await page.evaluate(title => {
    window.formerChats = [{...window.topics[0], id:'former', title, unread:false,
      access_closed:true, past_membership:true, updated_at:'2026-11-10T09:15:00Z'}];
  }, oldTitle);
  await get('history').click();
  await get('filter').click();
  await get('relation').selectOption('remote-a');
  const rows = page.locator('.chat-conv-item');
  await rows.filter({hasText:oldTitle}).waitFor();
  assert.equal(await rows.count(),3);
  assert.equal(await page.locator('.chat-conv-former').count(),1);
  const name = locale + '-' + width + '-membership';
  await checkLayout(page, name + '-all');
  await get('membership-current').check();
  await page.locator('.chat-conv-former').waitFor({state:'detached'});
  await rows.filter({hasText:'Engine CI'}).waitFor();
  assert.equal(await rows.count(),2);
  await page.mouse.move(width - 15, 250);
  await get('membership-current').press('ArrowRight');
  await page.locator('.chat-conv-former').waitFor();
  assert.equal(await rows.count(),1);
  assert.equal(await get('relation').inputValue(), 'remote-a');
  await checkLayout(page, name);
  const overflow = await page.locator('#chat-membership span, .chat-conv-meta')
    .evaluateAll(els => els.some(el => el.scrollWidth > el.clientWidth + 1));
  assert.equal(overflow, false, name);
  await get('filter').click();
  assert.equal(await get('filter').textContent(), locale === 'zh-CN' ? '只看退组' : 'Former');
  await rows.first().click();
  await page.waitForFunction(title => document.getElementById('chat-conversation-name').textContent === title, oldTitle);
  assert.equal(await get('join').isVisible(),false);
  assert.equal(await get('send').isEnabled(),false);
  assert.deepEqual(await page.evaluate(() => window.sent), []);
  await checkLayout(page, name + '-closed');
  await context.close();
}

async function checkCachedTopic(browser) {
  const context = await browser.newContext({locale:'zh-CN', viewport:{width:700,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, 'zh-CN');
  const page = await context.newPage();
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  await page.locator('#chat-unread').waitFor();
  await page.evaluate(() => {
    window.historyGate = (chat, response, reply) => {
      const text = chat.conversation_id === 'outgoing' ? (window.slowPeer ? 'New reply' : 'Earlier reply') : 'Local notes';
      response.page = {messages:[{id:chat.conversation_id,role:'assistant',blocks:[{type:'text',text}]}]};
      reply();
    };
  });
  await page.locator('#chat-history').click();
  const peer = page.locator('.chat-conv-item').filter({hasText:'Translations'});
  await peer.click();
  const messages = page.locator('#chat-messages');
  await messages.getByText('Earlier reply').waitFor();
  await page.locator('.chat-conv-item').filter({hasText:'Notes'}).click();
  await messages.getByText('Local notes').waitFor();
  const firstFrame = await peer.evaluate(async button => {
    window.slowPeer = true;
    const start = performance.now();
    button.click();
    await new Promise(requestAnimationFrame);
    const row = document.querySelector('#chat-messages article');
    return {ms:performance.now() - start, waiting:window.peerWaiting, text:row?.innerText, height:row?.offsetHeight};
  });
  assert.ok(firstFrame.waiting && firstFrame.height > 0);
  assert.match(firstFrame.text,/Earlier reply/);
  assert.ok(firstFrame.ms < 100, 'cached first frame: ' + firstFrame.ms);
  assert.equal(await page.locator('#chat-connection').getAttribute('data-state'), 'connecting');
  assert.equal(await page.locator('#chat-status').textContent(), '');
  assert.equal(await page.locator('#chat-send').isEnabled(),false);
  await messages.getByText('New reply').waitFor({timeout:15_000});
  assert.equal(await messages.getByText('Earlier reply').count(),0);
  console.log('PASS cached topic, first animation frame (ms)',firstFrame.ms);
  await context.close();
}

// The header count is a separate entry point from the sidebar toggle.
// Keep the filter controls open and stagger the two recipients' replies.
async function checkUnreadButton(browser) {
  const context = await browser.newContext({locale:'zh-CN',viewport:{width:680,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, 'zh-CN');
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  await page.evaluate(() => {
    Object.assign(window.topics[2], {unread:true, activity_seq:8});
    window.native({kind:'focus'});
  });
  const unread = page.locator('#chat-unread').filter({hasText:'2'});
  await unread.waitFor();
  await page.locator('#chat-history').click();
  await page.locator('#chat-filter').click();
  await page.locator('.chat-conv-item').nth(2).waitFor();
  await unread.evaluate(button => {
    const get = id => document.getElementById(id), list = get('chat-conversations');
    const probe = window.headerProbe = {frames:[]};
    const sample = () => {
      const rows = [...list.querySelectorAll('.chat-conv-item strong')];
      const frame = {hint:get('chat-list-status').innerText, options:get('chat-options').offsetHeight,
        titles:rows.map(row => row.textContent), positions:rows.map(row => row.getBoundingClientRect().top),
        empty:rows.length ? '' : list.innerText};
      if (JSON.stringify(frame) !== JSON.stringify(probe.frames.at(-1))) probe.frames.push(frame);
      probe.request = requestAnimationFrame(sample);
    };
    window.pendingLists = [];
    button.addEventListener('click', () => requestAnimationFrame(sample), {once:true});
  });
  for (let i=0; i<2; i++) {
    await unread.click();
    await page.evaluate(async () => {
      for (;;) {
        await new Promise(requestAnimationFrame);
        await new Promise(requestAnimationFrame);
        if (!window.pendingLists.length) break;
        window.pendingLists.pop()();
      }
    });
  }
  const frames = await page.evaluate(() => {
    cancelAnimationFrame(window.headerProbe.request);
    return window.headerProbe.frames;
  });
  assert.deepEqual(frames, [frames[0]], 'The header shortcut should show the filtered list on every frame');
  assert.deepEqual(frames[0].titles, ['Engine CI','Translations']);
  assert.ok(frames[0].options > 0);
  assert.equal(frames[0].hint,'');
  assert.equal(await page.locator('#chat-unread-only').getAttribute('aria-pressed'),'true');
  await context.close();
  console.log('PASS header unread shortcut and repeated click');
}

// Observe every frame, including the ones between the read receipt and the
// inbox-driven refresh. A final screenshot can't catch a temporary jump.
function watchUnreadList(button) {
  const list = button.parentElement, original = [...list.children], index = original.indexOf(button);
  button.scrollIntoView({block:'center'});
  const probe = window.unreadProbe = {frames:[], index};
  const sample = () => {
    const {top,height} = list.getBoundingClientRect();
    const rows = [...list.children];
    const frame = {top,height,scroll:list.scrollTop,positions:rows.map(row => row.getBoundingClientRect().top),
      reused:original.every(row => row === button || row.parentElement === list)};
    if (JSON.stringify(frame) !== JSON.stringify(probe.frames.at(-1))) probe.frames.push(frame);
    probe.request = requestAnimationFrame(sample);
  };
  sample();
  window.delayRead = true;
  window.pendingLists = [];
}

async function checkUnreadLayout(browser) {
  const context = await browser.newContext({locale:'zh-CN',viewport:{width:680,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, 'zh-CN');
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  const unread = page.locator('#chat-unread');
  await unread.waitFor();
  await page.evaluate(() => {
    // Keep the composer editable on both sides of the selection. Joining
    // an incoming shared topic intentionally changes the composer's height.
    Object.assign(window.topics[0], {shared:false, source_node_id:''});
    const time = Date.parse(window.topics[0].updated_at);
    for (let i=-10; i<=10; i++) if (i) window.topics.push({
      id:'peer-' + i, title:'Peer ' + i, shared:true, source_node_id:'local-b', unread:true,
      activity_seq:20+i, updated_at:new Date(time + i*60000).toISOString(),
    });
  });
  await page.locator('#chat-history').click();
  await page.locator('#chat-unread-only').click();
  const rows = page.locator('.chat-conv-item'), item = rows.filter({hasText:'Engine CI'});
  await rows.nth(20).waitFor();
  await item.evaluate(watchUnreadList);
  await item.click();
  await page.waitForFunction(() => !!window.confirmRead);
  const frames = () => page.evaluate(async () => {
    for (let i=0; i<3; i++) await new Promise(requestAnimationFrame);
  });
  await frames();
  assert.equal(await item.count(),1, 'Keep the unread row until the recipient acknowledges the read');
  await page.evaluate(() => window.confirmRead());
  await unread.waitFor({state:'hidden'});
  await page.waitForFunction(() => window.pendingLists.length > 0);
  await frames();
  const beforeRefresh = await item.count();
  await page.evaluate(() => {
    const pending = window.pendingLists;
    window.pendingLists = null;
    for (const reply of pending) reply();
  });
  await frames();
  const {frames:samples,index} = await page.evaluate(() => {
    cancelAnimationFrame(window.unreadProbe.request);
    return window.unreadProbe;
  });
  const [before] = samples, shift = before.positions[index+1] - before.positions[index];
  assert.equal(index,10);
  assert.ok(before.scroll > 0);
  const positions = before.positions.filter((_,i) => i !== index).map((top,i) => i < index ? top : top - shift);
  assert.deepEqual(samples, [before,{...before,positions}], 'Only rows below the read topic should move, exactly once');
  assert.equal(beforeRefresh,0);
  assert.equal(await item.count(),0);
  assert.equal(await rows.count(),20);
  // Switch execution nodes and read the final search result. The search
  // stays in effect, and leaving the unread filter reveals the same topic.
  await page.evaluate(() => {window.delayRead = false;});
  const search = page.locator('#chat-search');
  await search.fill('Peer 10');
  assert.equal(await rows.count(),1);
  await rows.click();
  await page.waitForFunction(() => window.read.some(r => r.target.node_id === 'remote-a' && r.conversation_id === 'peer-10'));
  await rows.waitFor({state:'detached'});
  assert.equal(await search.inputValue(),'Peer 10');
  assert.ok(await page.locator('#chat-conversations').isVisible());
  await page.locator('#chat-unread-only').click();
  assert.equal(await rows.count(),1);
  assert.equal(await rows.getAttribute('aria-current'),'true');
  assert.equal(await rows.getAttribute('data-unread'),null);
  await context.close();
  console.log('PASS scrolled unread list with delayed receipt and refresh');
}

// Hold the native resize and recent topics independently. The choices must
// stay usable even if one of the recipients never answers its directory read.
async function checkCompactPicker(browser) {
  const width = 680;
  const context = await browser.newContext({viewport:{width,height:180}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, 'zh-CN');
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  await page.locator('#chat-unread').waitFor();
  const start = await page.evaluate(() => {
    window.delayResize = true;
    window.pendingLists = [];
    return window.layout;
  });
  await page.setViewportSize({width,height:start.height});
  await page.evaluate(() => window.native(window.layout));
  const frames = () => page.evaluate(async () => {
    const box = el => {
      const {x,y,width,height} = el.getBoundingClientRect();
      return [x,y,width,height];
    };
    const samples = [];
    for (let i=0; i<3; i++) {
      await new Promise(requestAnimationFrame);
      const buttons = [...document.querySelectorAll('.chat-role-row button:first-child')];
      samples.push({input:box(document.querySelector('#input')), top:document.querySelector('main').scrollTop,
        choices:buttons.filter(el => getComputedStyle(el).visibility === 'visible').map(box)});
    }
    return samples;
  });
  const input = page.locator('#input');
  await input.focus();
  const [before] = await frames();
  await page.keyboard.insertText('@');
  await page.waitForFunction(id => window.layout.id !== id && window.pendingLists.length === 2, start.id);
  const pending = await frames();
  const height = await page.evaluate(() => {window.native(window.layout);return window.layout.height;});
  pending.push(...await frames());
  await page.setViewportSize({width,height});
  const first = page.locator('.chat-role-row button:first-child').first();
  await first.waitFor();
  const final = await frames();
  const original = await first.elementHandle();
  await input.press('ArrowDown');
  for (let i=0; i<2; i++) {
    await page.evaluate(() => window.pendingLists.pop()());
    final.push(...await frames());
  }
  for (const frame of pending) assert.deepEqual(frame,before);
  assert.equal(await original.evaluate(button => button.isConnected),true);
  assert.equal(await input.getAttribute('aria-activedescendant'),'role-1');
  assert.equal(await page.locator('.chat-role-row button + button').count(),2);
  assert.equal(final[0].choices.length,2);
  for (const frame of final) assert.deepEqual(frame,final[0]);
  await page.locator('#chat-role-cancel').click();
  assert.equal(await page.locator('#chat-roles').isVisible(),false);
  assert.equal(await input.inputValue(),'');
  await page.waitForFunction(h => window.layout.height === h, start.height);
  await page.setViewportSize({width,height:start.height});
  await page.evaluate(() => window.native(window.layout));

  // The viewport can grow before its acknowledgement. Even an old reply
  // with exactly the right height must not reveal a new set of choices.
  await page.keyboard.insertText('@');
  await page.waitForFunction(h => window.layout.height === h, height);
  const cancelled = await page.evaluate(() => window.layout);
  await page.locator('#chat-role-cancel').evaluate(el => el.click());
  await page.waitForFunction(h => window.layout.height === h, start.height);
  await page.keyboard.insertText('@');
  await page.waitForFunction(h => window.layout.height === h, height);
  await page.setViewportSize({width,height});
  await page.evaluate(old => window.native(old),cancelled);
  for (const frame of await frames()) assert.deepEqual(frame,before);
  await page.evaluate(() => window.native(window.layout));
  await first.waitFor();
  for (const frame of await frames()) assert.deepEqual(frame,final[0]);
  await context.close();
  console.log('PASS compact picker placement and delayed results');
}

async function checkLiteralAndIME(page) {
  const input = page.locator('#input'), picker = page.locator('#chat-roles');
  await input.focus();
  await input.evaluate(el => {
    el.dispatchEvent(new CompositionEvent('compositionstart'));
    el.value = '@Dev A';
    el.dispatchEvent(new InputEvent('input', {isComposing:true}));
  });
  assert.equal(await picker.isVisible(),false);
  await input.evaluate(el => {
    el.dispatchEvent(new CompositionEvent('compositionend'));
    // A confirmation key may arrive immediately after compositionend.
    el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
  });
  await picker.waitFor();
  await page.evaluate(() => {
    window.native({kind:'visibility',visible:false});
    window.native({kind:'visibility',visible:true});
  });
  assert.equal(await input.inputValue(),'@Dev A');
  await page.locator('#chat-role-as-text').click();
  await page.waitForFunction(() => window.sent.length === 2);
  assert.deepEqual(await page.evaluate(() => [window.sent[1].target.node_id,window.sent[1].text]),['local-b','@Dev A']);
  await page.waitForFunction(() => !document.querySelector('#input').value && !document.querySelector('#chat-send').disabled);
  await page.evaluate(async () => (await import('./input.js')).editor.replaceLive('@plain message'));
  assert.equal(await picker.isVisible(),false);
  assert.equal(await input.inputValue(),'@plain message');
}

async function checkInputSyntax(browser, locale, width) {
  const context = await browser.newContext({locale, viewport:{width,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, locale);
  const page = await context.newPage(), errors = [];
  page.on('pageerror', error => errors.push(error.message));
  page.setDefaultTimeout(4500);
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  const get = id => page.locator('#' + id), input = get('input'), picker = get('chat-roles');
  const resume = page.locator('.chat-role-row button + button');
  await get('chat-unread').waitFor();
  for (const expanded of [false, true]) {
    if (expanded) await get('chat-expand').click();
    await input.fill('/sam');
    await page.locator('.command-option').getByText('Sample').waitFor();
    await input.fill('@');
    await picker.waitFor();
    assert.equal(await get('command-panel').isVisible(),false);
    assert.equal(await get('chat-panel').isVisible(),expanded);
    assert.equal(await input.getAttribute('aria-expanded'),'true');
    await input.press('ArrowDown');
    assert.equal(await input.getAttribute('aria-activedescendant'),'role-1');
    await page.locator('#chat-role-cancel').click();
    assert.equal(await input.inputValue(),'/sam');
    assert.equal(await input.getAttribute('aria-expanded'),'true');
    assert.equal(await input.getAttribute('aria-controls'),'command-list');
    await input.fill('user@example.org');
    assert.equal(await picker.isVisible(),false);
    await input.fill('@Dev B');
    await input.press('Shift+Enter');
    assert.equal(await input.inputValue(),'@Dev B\n');
    assert.equal(await picker.isVisible(),false);
    await input.fill('');
  }
  await input.fill('@Dev B');
  await resume.click();
  await get('chat-conversation-name').getByText('Notes').waitFor();
  await input.fill('Keep me');
  const png = await page.evaluate(() => {
    const pixel = document.createElement('canvas');
    pixel.width = pixel.height = 1;
    return pixel.toDataURL().split(',')[1];
  });
  await get('image-picker').setInputFiles({name:'notes.png',mimeType:'image/png',buffer:Buffer.from(png,'base64')});
  const tile = page.locator('#image-draft .image-tile');
  await tile.waitFor();
  await input.fill('@Dev A');
  await get('chat-role-as-text').waitFor();
  assert.equal(await page.locator('.chat-role-hint').isVisible(),true);
  assert.equal(await get('chat-status').isVisible(),false);
  await checkLayout(page, locale + '-' + width + '-chat-mention');
  const bounds = await picker.boundingBox(), editor = await input.boundingBox();
  assert.ok(Math.abs(bounds.y + bounds.height - editor.y) <= 24);
  await input.press('Enter');
  await get('chat-route').filter({hasText:'Dev A'}).waitFor();
  assert.equal(await get('chat-panel').isVisible(),true);
  assert.equal(await input.inputValue(),'');
  assert.equal(await tile.count(),0);
  await input.fill('@Dev B');
  await resume.click();
  await get('chat-conversation-name').getByText('Notes').waitFor();
  assert.equal(await input.inputValue(),'Keep me');
  assert.equal(await tile.getAttribute('aria-label'),'notes.png');
  await input.fill('@Dev A');
  await resume.click();
  await get('chat-conversation-name').getByText('Translations').waitFor();
  await input.fill('@unmatched');
  await input.press('Enter');
  assert.deepEqual(await page.evaluate(() => window.sent),[]);
  await get('chat-role-as-text').click();
  await page.waitForFunction(() => window.sent.length);
  assert.deepEqual(await page.evaluate(() => window.sent.map(r=>[r.target.node_id,r.conversation_id,r.text,r.image_ids || []])),
    [['remote-a','outgoing','@unmatched',[]]]);
  await get('chat-expand').click();
  await get('chat-destination').waitFor();
  await checkLiteralAndIME(page);
  assert.deepEqual(errors,[]);
  await context.close();
}

async function checkLayout(page, name) {
  await page.screenshot({path:path.join(output, name + '.png')});
  const overflow = await page.locator('main, header, #chat-participants, .chat-session-bar, #chat-filters, .chat-actions')
    .evaluateAll(elements => elements.filter(el => el.clientWidth && el.scrollWidth > el.clientWidth + 1).map(el => el.id || el.className || el.tagName));
  assert.deepEqual(overflow, [], name);
}

async function checkSidebar(page, name) {
  const toggle = page.locator('#chat-history'), search = page.locator('#chat-search');
  const current = page.locator('.chat-conv-item[aria-current=true]').filter({hasText:'Engine CI'});
  async function check(open) {
    const label = await page.evaluate(async open =>
      (await import('./i18n.mjs')).t(open ? 'quickinput.nav.hide_list' : 'quickinput.nav.show_list'), open);
    assert.equal(await toggle.getAttribute('aria-expanded'), String(open));
    assert.equal(await toggle.getAttribute('aria-label'), label);
    assert.equal(await toggle.getAttribute('title'), label);
    assert.equal(await page.locator('#chat-sidebar').isVisible(), open);
    const full = await page.locator('#chat-thread').evaluate(el => el.clientWidth === el.parentElement.clientWidth);
    assert.equal(full, !open);
    assert.equal(await page.locator('#input').inputValue(), 'My draft');
    assert.equal(await page.locator('#chat-conversation-name').textContent(), 'Engine CI');
  }
  await search.fill('Engine');
  await current.waitFor();
  await check(true);
  const divider = page.locator('#sidebar-divider');
  const sidebar = page.locator('#chat-sidebar');
  const before = (await sidebar.boundingBox()).width;
  const grip = await divider.boundingBox();
  await page.mouse.move(grip.x + grip.width/2, grip.y + grip.height/2);
  await page.mouse.down();
  await page.mouse.move(grip.x + 58, grip.y + grip.height/2, {steps:6});
  await page.mouse.up();
  assert.ok((await sidebar.boundingBox()).width > before + 48);
  await divider.dblclick();
  assert.equal((await sidebar.boundingBox()).width, before);
  await toggle.click();
  await check(false);
  await checkLayout(page, name + '-focus');
  await toggle.click();
  await current.waitFor();
  await check(true);
  assert.equal(await search.inputValue(), 'Engine');
  assert.equal(await page.locator('#chat-relation').inputValue(), 'remote-a');
  await search.fill('');
}

async function exercise(browser, locale, width) {
  const context = await browser.newContext({locale, viewport:{width,height:760}});
  await context.route('**/*', assets);
  await context.addInitScript(mockBridge, locale);
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(origin + '/internal/quickinput/assets/index.html');
  const get = id => page.locator('#' + id);
  const newChat = async name => {
    await get('chat-new').click();
    await get('chat-role-search').fill(name);
    await get('chat-role-search').press('Enter');
  };
  await get('chat-unread').waitFor();
  await checkLayout(page, locale + '-' + width + '-launcher');
  await get('input').fill('@Dev A');
  await page.locator('.chat-role-row button:first-child').waitFor();
  await checkLayout(page, locale + '-' + width + '-picker');
  await get('input').press('Enter');
  await page.waitForFunction(() => document.getElementById('chat-destination').textContent.includes('Dev A'));
  await get('input').fill('For Dev A only');
  await get('chat-history').click();
  await get('chat-search').fill('Engine');
  await page.locator('.chat-conv-item').first().waitFor();
  assert.equal(await page.locator('.chat-conv-item').count(),1);
  assert.equal(await page.evaluate(() => window.read.length), 0);
  await get('chat-search').fill('');
  await get('chat-filter').click();
  await get('chat-relation').selectOption('remote-a');
  await get('chat-approvals-button').waitFor();
  assert.equal(await page.locator('.chat-conv-item').count(), 2);
  assert.doesNotMatch(await get('chat-conversations').textContent(), /共享|Shared/);
  assert.match(await page.locator('.chat-conv-item').first().textContent(), /待审批|Approval/);
  await checkLayout(page, locale + '-' + width + '-history');
  await page.locator('.chat-conv-item').first().click();
  await page.locator('.chat-author').first().waitFor();
  await checkLayout(page, locale + '-' + width + '-review');
  const details = await get('chat-audience').textContent();
  assert.match(details, /Dev B/);
  assert.doesNotMatch(details, /可见|Visible on|Dev A/);
  assert.equal(await get('chat-private').count(), 0);
  assert.equal(await page.locator('.chat-actions #chat-join').isVisible(), true);
  assert.equal(await get('input').isVisible(), false);
  assert.equal(await get('image-add').isVisible(), false);
  assert.equal(await get('input').isEditable(), false);
  assert.equal(await get('chat-send').isEnabled(), false);
  assert.equal(await get('chat-send').isVisible(), false);
  await get('chat-refresh').click();
  assert.equal(await get('chat-join').isVisible(), true);
  await get('chat-join').press('Enter');
  assert.equal(await get('chat-join').isVisible(), false);
  assert.equal(await get('chat-send').isVisible(), true);
  assert.equal(await get('image-add').isVisible(), true);
  assert.equal(await get('input').isEditable(), true);
  assert.equal(await get('input').evaluate(el => document.activeElement === el), true);
  await get('input').fill('My draft');
  if (width >= 620) await checkSidebar(page, locale + '-' + width);
  await newChat('Dev B');
  assert.match(await get('chat-audience').textContent(), /仅本机|Only on this device/);
  assert.equal(await get('input').inputValue(), '');
  if (width < 620) await get('chat-history').click();
  await page.locator('.chat-conv-item').filter({hasText:'Engine CI'}).click();
  assert.equal(await get('input').isVisible(), true);
  assert.equal(await get('input').inputValue(), 'My draft');
  assert.equal(await get('input').isEditable(),false);
  await get('chat-join').click();
  await get('chat-send').click();
  assert.deepEqual(await page.evaluate(() => window.sent.map(r => [r.target.node_id, r.conversation_id, r.join_shared, r.text])),
    [['local-b', 'incoming', true, 'My draft']]);
  assert.equal(await page.evaluate(() => window.read[0]?.activity_seq), 7);
  await page.evaluate(() => window.native({kind:'quick_input'}));
  await get('chat-destination').waitFor();
  assert.match(await get('chat-destination').textContent(),/Dev B/);
  await get('input').fill('Only for local');
  await get('input').press('Escape');
  assert.equal(await page.evaluate(() => window.hides), 1);
  assert.equal(await get('input').inputValue(), 'Only for local');
  await get('chat-expand').click();
  await get('chat-join').waitFor();
  assert.equal(await get('input').inputValue(), '');
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(() => window.hides), 2);
  if (width >= 620) await get('chat-history').click();
  await newChat('Dev A');
  assert.match(await get('chat-audience').textContent(), /Dev A/);
  assert.doesNotMatch(await get('chat-audience').textContent(), /可见|Visible on|Dev B/);
  await get('input').fill('hello');
  await get('chat-send').click();
  await page.waitForFunction(() => window.sent.length === 2);
  assert.equal(await page.evaluate(() => window.sent[1].target.node_id),'remote-a');
  await newChat('Dev B');
  await get('input').fill('another local draft');
  assert.equal(await get('chat-sidebar').isVisible(), false);
  await get('chat-history').click();
  await page.locator('.chat-conv-item').filter({hasText:'New lesson'}).click();
  await get('chat-messages').getByText('hello',{exact:true}).waitFor();
  assert.equal(await get('input').inputValue(),'');
  await checkLayout(page, locale + '-' + width + '-resume');
  await checkRemoteDecision(page, locale + '-' + width);
  await checkRapidSwitch(page, width);
  if (width >= 620) await checkSidebarReading(page);
  assert.deepEqual(errors, []);
  await context.close();
}

async function checkSidebarReading(page) {
  await page.evaluate(() => {
    for (let i = 0; i < 20; i++) window.topics.push({id:'archive-' + i, title:'Archive ' + i});
    window.historyGate = (_, response, reply) => {
      response.page = {messages:Array.from({length:16}, (_, i) => ({
        id:'long-' + i, role:'assistant', blocks:[{type:'text', text:'Message ' + i + ' ' + 'wrapping text '.repeat(14)}],
      }))};
      reply();
    };
  });
  const toggle = page.locator('#chat-history'), list = page.locator('#chat-conversations');
  const scroll = page.locator('#chat-scroll'), anchor = page.locator('#chat-messages > [data-message-id]').nth(6);
  await page.locator('#chat-relation').selectOption('remote-a');
  await list.getByText('Archive 19', {exact:true}).waitFor();
  await list.evaluate(el => {el.scrollTop = 320;});
  await page.locator('#chat-refresh').click();
  await anchor.waitFor();
  const bottom = () => scroll.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop);
  await toggle.click();
  assert.ok(Math.abs(await bottom()) <= 1);
  await toggle.press('Enter');
  assert.ok(Math.abs(await bottom()) <= 1);
  const input = page.locator('#input');
  await input.fill('@');
  await page.locator('#chat-roles').waitFor();
  assert.ok(Math.abs(await bottom()) <= 1, 'opening assistant choices lost the newest message');
  await page.locator('#chat-role-cancel').click();
  await anchor.evaluate(el => el.scrollIntoView({block:'start'}));
  const top = () => anchor.evaluate(el => el.getBoundingClientRect().top - document.getElementById('chat-scroll').getBoundingClientRect().top);
  const before = await top();
  await input.fill('@Dev A');
  assert.ok(Math.abs(await top() - before) <= 1, 'opening assistant choices moved the reading position');
  await page.locator('#chat-role-cancel').click();
  assert.ok(Math.abs(await top() - before) <= 1, 'cancelling assistant selection moved the reading position');
  for (const expanded of [false, true]) {
    await toggle.click();
    assert.equal(await toggle.getAttribute('aria-expanded'), String(expanded));
    assert.ok(Math.abs(await top() - before) <= 1, 'the first visible message moved');
  }
  assert.equal(await list.evaluate(el => el.scrollTop), 320);
}

// Keep the old local and peer reads in flight until the new local topic has
// seen host backpressure. Complete the peer read after the new page renders.
function holdPreviousTopics() {
  const status = document.getElementById('chat-connection');
  const probe = window.switchProbe = {held:new Map(), busy:0, unavailable:false};
  new MutationObserver(changes => {
    if (status.dataset.state === 'unavailable' || changes.some(c => c.oldValue === 'unavailable')) probe.unavailable = true;
  }).observe(status, {attributes:true,attributeFilter:['data-state'],attributeOldValue:true});
  window.historyGate = (chat, response, reply) => {
    const topic = chat.conversation_id;
    if (topic === 'incoming' || topic === 'outgoing') {
      probe.held.set(topic, reply);
      return;
    }
    if (topic === 'personal') {
      if (probe.held.size === 2) {
        probe.busy++;
        response.page = response.conversation = undefined;
        response.error = {code:'busy',message_key:'err.quickinput.chat_busy_retry'};
      } else {
        response.page = {messages:[{id:'note',role:'assistant',blocks:[{type:'text',text:'Personal note loaded'}]}]};
      }
    }
    reply();
  };
  probe.release = topic => {
    const deliver = probe.held.get(topic);
    probe.held.delete(topic);
    deliver();
  };
}

async function checkRapidSwitch(page, width) {
  const openList = async () => {
    if (width < 620) await page.locator('#chat-history').click();
  };
  await openList();
  if (!await page.locator('#chat-relation').isVisible()) await page.locator('#chat-filter').click();
  await page.locator('#chat-relation').selectOption('');
  await page.evaluate(holdPreviousTopics);
  const choose = title => page.locator('.chat-conv-item').filter({hasText:title}).click();
  await choose('Engine CI');
  await page.waitForFunction(() => window.switchProbe.held.has('incoming'));
  await openList();
  await choose('Translations');
  await page.waitForFunction(() => window.switchProbe.held.has('outgoing'));
  await openList();
  await choose('Notes');
  await page.waitForFunction(() => window.switchProbe.busy > 0);
  await page.locator('#chat-connection[data-state="connected"]').waitFor();
  await page.locator('#chat-send:enabled').waitFor();
  assert.equal(await page.locator('#chat-status').textContent(), '');
  await page.locator('#input').fill('Keep this draft');
  await page.evaluate(() => window.switchProbe.release('incoming'));
  const notes = page.locator('#chat-messages').getByText('Personal note loaded',{exact:true});
  await notes.waitFor();
  await page.evaluate(() => window.switchProbe.release('outgoing'));
  assert.equal(await notes.isVisible(), true);
  assert.equal(await page.locator('#chat-conversation-name').textContent(), 'Notes');
  assert.equal(await page.locator('#chat-connection').getAttribute('data-state'), 'connected');
  assert.equal(await page.locator('#input').inputValue(), 'Keep this draft');
  assert.equal(await page.locator('#chat-send').isEnabled(), true);
  assert.deepEqual(await page.evaluate(() => [window.switchProbe.unavailable, window.sent.length, window.decisions.length]),
    [false,2,1]);
}

async function checkRemoteDecision(page, name) {
  await page.evaluate(() => {
    window.pending = true;
    window.native({kind:'chat_changed'});
  });
  const card = page.locator('#chat-remote-approvals .tool-approval-card');
  await card.waitFor();
  assert.match(await card.innerText(), /Dev A/);
  assert.match(await card.innerText(), /go test/);
  assert.deepEqual(await card.locator('button').evaluateAll(rows => rows.map(row => row.dataset.decision)), ['allow_once','deny']);
  await checkLayout(page, name + '-approve');
  await card.locator('[data-decision="allow_once"]').click();
  await card.waitFor({state:'detached'});
  const decisions = await page.evaluate(() => window.decisions);
  assert.equal(decisions.length, 1);
  const [{target, conversation_id, operation_id, approval_id, decision}] = decisions;
  assert.equal(target.node_id,'remote-a');
  assert.deepEqual([conversation_id,operation_id,approval_id,decision],['ask-remote-a','lesson-op','remote-review','allow_once']);
}

await mkdir(output, {recursive:true});
const browser = await chromium.launch({executablePath, headless:true, chromiumSandbox:true});
try {
  await checkCachedTopic(browser);
  await checkUnreadButton(browser);
  await checkUnreadLayout(browser);
  await checkCompactPicker(browser);
  await checkMembership(browser, 'zh-CN', 1120);
  for (const locale of ['zh-CN','en-US']) for (const width of [680, 480]) {
    await checkMembership(browser, locale, width);
    await checkInputSyntax(browser, locale, width);
    await exercise(browser, locale, width);
    console.log('PASS', locale, width);
  }
} finally {
  await browser.close();
}
