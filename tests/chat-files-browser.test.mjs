// Generated files and an in-memory WebView2 bridge. No access to the actual
// system clipboard, desktop or selected file system paths.
import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';

const {ASTERHAND_PLAYWRIGHT_MODULE:modulePath,ASTERHAND_BROWSER_EXECUTABLE:executablePath}=process.env;
const origin='https://quickinput.invalid';
const root=new URL('../',import.meta.url);

async function assets(route) {
  const url=new URL(route.request().url());
  const contentType={'.js':'text/javascript','.mjs':'text/javascript','.css':'text/css','.svg':'image/svg+xml',
    '.woff2':'font/woff2','.html':'text/html'}[path.extname(url.pathname)];
  if (url.origin!==origin || !/^\/(?:internal\/quickinput\/assets|web)\//.test(url.pathname) || !contentType) return route.abort();
  await route.fulfill({body:await readFile(new URL(url.pathname.slice(1),root)),contentType});
}

function bridge({locale,theme}) {
  const host=window.chrome.webview=new EventTarget();
  const post=data=>queueMicrotask(()=>host.dispatchEvent(new MessageEvent('message',{data})));
  const target={node_id:'local-fixture-node',role_id:'default'};
  const topic='fixture-conversation';
  const files=new Map();
  let item;
  window.actions=[];
  window.showSaveFilePicker=async ({suggestedName})=>({
    async createWritable() {
      const bytes=[];
      return {
        async write(chunk) { bytes.push(chunk); },
        async close() {
          const data=new Uint8Array(await new Blob(bytes).arrayBuffer());
          window.saved={suggestedName,length:data.length,bytes:data.every((x,i)=>x===i%251)};
        },
      };
    },
  });
  host.postMessage=({kind,chat,id})=>{
    if (kind==='ready') post({kind:'init',generation:'example',revision:1,locale,theme,text:''});
    if (kind==='initialized') post({kind:'focus'});
    if (kind!=='chat') return;
    const queue={entries:[],failures:[],revision:1};
    const response={target,queue,can_send:true};
    window.actions.push(chat.action);
    const tr=chat.transfer;
    const reply={response};
    switch (chat.action) {
      case 'hello': response.nodes=[{...target,name:'Fixture'}];break;
      case 'list': response.conversations=[];break;
      case 'prepare': case 'select': response.conversation={id:topic,state:'ready'};break;
      case 'history': response.page={messages:[]};break;
      case 'file_upload': {
        const id=tr.id || 'file_demo_'+files.size;
        if (!tr.id) files.set(id,{image:{kind:'file',format:'file',id,size:tr.size,name:tr.name},parts:new Map()});
        const file=files.get(id);
        file.parts.set(tr.offset,tr.data);
        response.media={id,next:tr.offset+atob(tr.data).length,image:file.image,done:tr.final};
        break;
      }
      case 'enqueue': {
        const images=chat.image_ids.map(id=>files.get(id).image);
        window.sent=images.map(image=>image.name);
        response.turn={id:'fixture-turn',operation_id:chat.operation_id,conversation_id:topic,delivery:'queued',run:'queued'};
        item=response.queue_item={kind:'send',state:'queued',operation_id:chat.operation_id,conversation_id:topic,turn:response.turn,images};
        reply.clear_sequence=chat.draft_revision;
        reply.clear_image_ids=chat.image_ids;
        break;
      }
      case 'queue_item': response.queue_item=item;break;
      case 'file_read': {
        if (!window.archived) throw new Error('file_read before archive');
        const file=files.get(tr.id);
        const data=file.parts.get(tr.offset);
        const next=tr.offset+atob(data).length;
        response.media={id:tr.id,next,data,done:next===file.image.size};
        break;
      }
    }
    if (item && !window.archived) {
      queue.entries=[item];
      queue.revision=2;
    } else if (item) {
      queue.active={...item.turn,delivery:'accepted',run:'running'};
      queue.revision=3;
    }
    post({kind:'chat_result',id,reply});
  };
}

async function exercise(browser,locale,theme,width) {
  const context=await browser.newContext({locale,viewport:{width,height:660}});
  try {
    await context.route('**/*',assets);
    await context.addInitScript(bridge,{locale,theme});
    const page=await context.newPage();
    const errors=[];
    page.on('pageerror',error=>errors.push(error.message));
    page.setDefaultTimeout(5000);
    await page.goto(origin+'/internal/quickinput/assets/index.html');
    await page.locator('#chat-send:enabled').waitFor();
    const name='example-long-recording-name-with-spaces 01.mp4';
    const chooser=page.waitForEvent('filechooser');
    await page.locator('#file-add').click();
    await (await chooser).setFiles({name,mimeType:'video/mp4',buffer:Buffer.from(Uint8Array.from({length:126777},(_,i)=>i%251))});
    await page.locator('#image-draft .file-card').waitFor();
    for (const event of ['paste','drop']) {
      await page.evaluate(event=>{
        const data=new DataTransfer();
        data.items.add(new File(['note'],event+'.txt'));
        const el=document.querySelector('#input');
        el.dispatchEvent(event==='paste' ? new ClipboardEvent(event,{bubbles:true,clipboardData:data}) :
          new DragEvent(event,{bubbles:true,dataTransfer:data}));
      },event);
      await page.locator('#image-draft .file-card').nth(event==='paste'?1:2).waitFor();
    }
    assert.ok(await page.locator('#image-quality').isHidden());
    assert.ok(await page.locator('.chat-actions').evaluate(n=>n.scrollWidth<=n.clientWidth));
    assert.ok(await page.locator('#image-draft .file-card').first().evaluate(n=>n.scrollWidth<=n.clientWidth));
    await page.locator('#chat-send').click();
    await page.waitForFunction(()=>window.sent);
    await page.locator('#chat-messages .file-card').first().waitFor();
    assert.equal(await page.locator('#chat-messages .file-card button').count(),0);
    await page.evaluate(()=>{window.archived=true;});
    await page.locator('#chat-messages .file-card button').first().click();
    await page.waitForFunction(()=>window.saved);
    const {actions,saved,sent}=await page.evaluate(()=>({actions:window.actions,saved:window.saved,sent:window.sent}));
    assert.deepEqual(sent,[name,'paste.txt','drop.txt']);
    assert.equal(actions.filter(x=>x==='file_upload').length,5);
    assert.equal(actions.filter(x=>x==='file_read').length,3);
    assert.ok(!actions.includes('image_read')&&!actions.includes('file_sync'));
    assert.deepEqual(saved,{suggestedName:name,length:126777,bytes:true});
    assert.deepEqual(errors,[]);
  } finally {await context.close();}
}

test('chat file cards in compact and expanded layouts, file picker, paste, drag and streamed download', {
  skip: !modulePath || !executablePath,
},async()=>{
  const {chromium}=await import(pathToFileURL(modulePath).href);
  const browser=await chromium.launch({executablePath,headless:true,chromiumSandbox:true});
  try {
    await exercise(browser,'en-US','frost',460);
    await exercise(browser,'zh-CN','star',720);
  } finally { await browser.close(); }
});
