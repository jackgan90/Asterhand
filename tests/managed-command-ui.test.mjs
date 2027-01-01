import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import vm from 'node:vm';
import {logDecoder} from '../internal/quickinput/assets/log-model.mjs';
import {canLaunch} from '../web/sharedassets/command-run.mjs';

class Element {
  constructor() {
    this.dataset = {}; this.value = 'utf-8'; this.children = [];
    this.attributes = new Map();
    this.scrollTop = 0; this.scrollHeight = 0; this.clientHeight = 0;
    this.style = {removeProperty() {}};
  }
  append(...children) {this.children.push(...children);}
  replaceChildren(...children) {this.children = children;}
  setAttribute(key, value) {this.attributes.set(key, String(value));}
  getAttribute(key) {return this.attributes.get(key) ?? null;}
  removeAttribute(key) {this.attributes.delete(key);}
  addEventListener() {}
  scrollIntoView() {} focus() {}
  querySelector() {return {getBoundingClientRect: () => ({height:20})};}
}
function dom() {
  const elements = new Map();
  const get = id => {if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id);};
  return {get, document:{getElementById:get, createElement:()=>new Element(), createDocumentFragment:()=>new Element(), documentElement:new Element()}};
}
const source = async name => (await fs.readFile(new URL('../internal/quickinput/assets/' + name, import.meta.url), 'utf8')).replace(/^import .*;$/gm, '');
const labels = {canLaunch, summaryLabel:()=>'', applyI18n(){}, setLocale(){}, t:key=>key, getLocale:()=>'', localizeError:()=>'', localizeMessage:()=>'', formatDateTime:()=>'', runLabel:()=>'', reasonLabel:()=>'', runTone:()=>'', nodeState:()=>'unknown'};

test('log status polling continues independently of a pending pane read', async () => {
  const view = dom(), timers = new Map(); let sequence = 0, statusCalls = 0, paneCalls = 0;
  const record = {run_id:'run1234567890abcd', phase:'running', elapsed_seconds:0, command:{name:'test'}};
  const context = vm.createContext({...view, ...labels, logDecoder,
    logReadQueue:()=>()=>new Promise(()=>{}),logPane:()=>{},nodeName:()=>'',nodeLabel:()=>'',
    logGraphView:()=>({required:()=>[record.run_id],metadata(){},refresh(){paneCalls++;return new Promise(()=>{});},setVisible(){},setEncoding(){},relocalize(){}}),
    webview2Bridge:()=>({send(){}, subscribe(){}}),
    commandClient:()=>({call:async action => {if(action==='runs')return {runs:{round_id:'round',latest_run_id:record.run_id,runs:[record]}};assert.equal(action,'status');statusCalls++;return {run:record};}}),
    runBusy:r=>r?.phase !== 'finished', runStoppable:()=>true,
    setTimeout:fn=>{timers.set(++sequence,fn);return sequence;}, clearTimeout:id=>timers.delete(id),
  });
  vm.runInContext(await source('command-log.mjs') + '\nglobalThis.test={refresh,setup(){epoch="1";commandID="command1234567890";}};', context);
  context.test.setup(); await context.test.refresh(); assert.equal(timers.size,1);
  await [...timers.values()][0]();
  await [...timers.values()][0]();
  assert.equal(timers.size,1);assert.equal(statusCalls,3);assert.equal(paneCalls,3);
});

test('keyboard selection refreshes launch availability even when list rendering is cached', async () => {
  const view = dom(); view.get('input').value = '/';
  const context = vm.createContext({...view, ...labels,
    commandClient:()=>({call(){}, dispose(){}}), commandQuery:()=>'', filterCommands:entries=>entries,
    commandResults:()=>({error:()=>'', retain(){}, begin(){}, finish(){}}),
    runBusy:r=>Boolean(r?.phase && r.phase !== 'finished'), runStoppable:r=>r?.phase === 'running',
    setTimeout(){}, clearTimeout(){},
  });
  const code = (await source('command-ui.mjs')).replace('export function commandPanel','function commandPanel')
    .replace('return {changed: textChanged,',
      'return {paint,setup(values){entries=values;ready=true;visible=true;managedAvailable=true;paint();},');
  vm.runInContext(code + '\nglobalThis.factory=commandPanel;',context);
  const panel = context.factory({subscribe(){return ()=>{};}}, {input:view.get('input'), post(){}, changed(){}, sendText(){}});
  panel.setup([{id:'one',name:'running',phase:'running',run_id:'123',execution_mode:'managed',state:'ready'},
    {id:'two',name:'idle',execution_mode:'unmanaged',state:'ready'}]);
  assert.equal(view.get('command-run').disabled,true);
  assert.equal(view.get('input').getAttribute('aria-expanded'),'true');
  assert.equal(panel.key({key:'Escape'}),false,'command mode must leave Escape to the editor hide action');
  assert.equal(view.get('command-panel').hidden,false,'Escape must not independently dismiss the command list');
  panel.key({key:'ArrowDown'}); panel.paint();
  assert.equal(view.get('command-run').disabled,false);
  panel.key({key:'ArrowUp'}); panel.paint();
  assert.equal(view.get('command-run').disabled,true);
  panel.setVisible(false);
  assert.equal(view.get('command-panel').hidden,true);
  panel.prepare();
  assert.equal(view.get('command-panel').hidden,false,'the cached command list participates in the hidden measurement');
  assert.equal(panel.key({key:'ArrowDown'}),false,'measurement alone does not activate the list');
  const input = view.get('input');
  input.setAttribute('aria-controls','chat-role-list');
  input.setAttribute('aria-activedescendant','role-1');
  context.commandQuery = () => null;
  panel.paint();
  assert.equal(view.get('command-panel').hidden,true);
  assert.equal(input.getAttribute('aria-expanded'),'true');
  assert.equal(input.getAttribute('aria-activedescendant'),'role-1');
});

test('log open errors survive automatic refresh and clear on the next explicit operation', async () => {
  const view = dom(); view.get('input').value = '/';
  let rejectOpen = true;
  const entry = {id:'one',name:'managed',state:'ready',execution_mode:'managed',phase:'finished',run_id:'run'};
  const context = vm.createContext({...view, ...labels, localizeError:error=>error.message,
    commandClient:()=>({call:async action=>{
      if(action==='list')return {entries:[entry],managed_available:true};
      if(rejectOpen)throw new Error('Could not open logs');
      return {};
    },dispose(){}}), commandQuery:()=>'',filterCommands:entries=>entries,
    commandResults:()=>({error:()=>'',retain(){}}),runBusy:()=>false,runStoppable:()=>false,
    setTimeout(){},clearTimeout(){},
  });
  const code=(await source('command-ui.mjs')).replace('export function commandPanel','function commandPanel')
    .replace('return {changed: textChanged,',
      'return {control,refresh,setup(){ready=true;visible=true;},');
  vm.runInContext(code+'\nglobalThis.factory=commandPanel;',context);
  const panel=context.factory({subscribe(){return ()=>{};}},{input:view.get('input'),post(){},changed(){},sendText(){}});
  panel.setup(); await panel.refresh();
  const button=new Element();
  await panel.control('logs',entry,button);
  await panel.refresh();
  assert.equal(view.get('command-message').textContent,'Could not open logs');
  assert.equal(view.get('command-message').hidden,false);
  assert.equal(button.disabled,false);
  rejectOpen=false;
  await panel.control('logs',entry,button);
  assert.equal(view.get('command-message').hidden,true);
});
