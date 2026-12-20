// Isolated browser pixel checks with an in-memory chat bridge. The page has
// no native capture access and never reads the user's screen or clipboard.
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';

const root=fileURLToPath(new URL('../',import.meta.url));
const origin='https://quickinput.invalid';
const {ASTERHAND_PLAYWRIGHT_MODULE:modulePath,ASTERHAND_BROWSER_EXECUTABLE:executablePath}=process.env;
if (!modulePath || !executablePath) throw Error('Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE.');
const {chromium}=await import(pathToFileURL(modulePath).href);

async function assets(route) {
  const url=new URL(route.request().url());
  const types={'.js':'text/javascript','.mjs':'text/javascript','.css':'text/css','.svg':'image/svg+xml',
    '.woff2':'font/woff2','.html':'text/html'};
  const contentType=types[path.extname(url.pathname)];
  if (url.origin!==origin || !/^\/(?:internal\/quickinput\/assets|web)\//.test(url.pathname) || !contentType) return route.abort();
  await route.fulfill({body:await readFile(path.join(root,url.pathname)),contentType});
}

function bridge({locale,theme}) {
  const host=window.chrome.webview=new EventTarget();
  const post=window.native=data=>queueMicrotask(()=>host.dispatchEvent(new MessageEvent('message',{data})));
  const target={node_id:'local-capture-node',role_id:'default'};
  const send=capture=>post({kind:'capture',capture});
  const images=new Map();
  window.actions=[];
  window.selected=[];
  host.postMessage=({kind,chat,capture,id})=>{
    if (kind==='ready') post({kind:'init',generation:'example',revision:1,locale,theme,text:'original'});
    if (kind==='initialized') post({kind:'focus'});
    if (kind==='capture') {
      window.actions.push(capture);
      if (capture.op==='prefs') send({op:'prefs',id:capture.id,revision:'saved',hide:true});
      if (['view','pin'].includes(capture.op)) {
        send({op:'ack',id:capture.id,offset:atob(capture.data).length});
        if (capture.op==='pin' && window.failPin) send({op:'error',id:capture.id,code:'quickinput.capture.native.pin_limit'});
        else send({op:'end',id:capture.id});
      }
    }
    if (kind!=='chat') return;
    const response={target,queue:{entries:[],failures:[],revision:1},can_send:true};
    if (chat.action==='hello') response.nodes=[{...target,name:'Test node'}];
    if (chat.action==='list') response.conversations=[];
    if (chat.action==='image_upload') {
      const data=chat.transfer.data, size=atob(data).length;
      const id='attachment-'+images.size;
      const image={id,size,name:'example.png',width:9,height:5};
      images.set(id,{id,next:size,data,done:true,image});
      response.media={id,next:size,image};
    }
    if (chat.action==='image_draft' && chat.image_append) {
      response.draft_images=[...chat.image_append.previous,...chat.image_ids].map(id=>images.get(id).image);
      response.draft_quality=chat.image_append.quality;
      window.added=images.get(chat.image_ids[0]).data;
    }
    if (chat.action==='image_read') {
      const tr=chat.transfer;
      response.media=images.get(tr.id);
      if (tr.variant==='pixel') {
        window.selected.push([tr.x,tr.y]);
        response.media={image:response.media.image,rgba:[1,0,0,0.5]};
      }
    }
    post({kind:'chat_result',id,reply:{response}});
  };
}

async function inspect(browser,locale,theme,width) {
  const context=await browser.newContext({locale,viewport:{width,height:244}});
  await context.route('**/*',assets);
  await context.addInitScript(bridge,{locale,theme});
  const page=await context.newPage();
  page.setDefaultTimeout(5000);
  const errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  await page.goto(origin+'/internal/quickinput/assets/index.html');
  const get=id=>page.locator('#'+id);
  await get('capture-options').click();
  assert.ok(await get('capture-hide').isChecked());
  await page.keyboard.press('Escape');
  assert.ok(await get('capture-menu').isHidden());
  await get('input').evaluate(el=>el.setSelectionRange(1,4));
  await get('capture-start').click();
  await page.evaluate(()=>{
    const canvas=document.createElement('canvas');
    canvas.width=9; canvas.height=5;
    const ctx=canvas.getContext('2d');
    ctx.fillStyle='red'; ctx.fillRect(0,0,1,1);
    ctx.fillStyle='blue'; ctx.fillRect(8,4,1,1);
    const data=canvas.toDataURL().split(',')[1];
    const id=window.actions.at(-1).id;
    window.native({kind:'visibility',visible:false,capture:true});
    window.native({kind:'capture',capture:{op:'append',id,total:atob(data).length,data}});
  });
  await page.waitForFunction(()=>window.actions.at(-1).op==='result');
  assert.equal(await page.evaluate(()=>window.actions.at(-1).code),undefined);
  await page.evaluate(()=>{
    window.native({kind:'capture',capture:{op:'end',id:window.actions.at(-1).id}});
    window.native({kind:'visibility',visible:true});
  });
  assert.deepEqual(await get('input').evaluate(el=>[el.selectionStart,el.selectionEnd,el.value]),[1,4,'original']);
  assert.ok(await get('chat-panel').isHidden());
  await page.locator('#image-draft .image-tile').click();
  await get('image-rotate').click();
  const bounds=await get('image-full').boundingBox();
  assert.deepEqual([bounds.width,bounds.height],[5,9]);
  await page.mouse.click(bounds.x+1,bounds.y+1);
  assert.deepEqual(await page.evaluate(()=>window.selected),[[1,3]]);
  await get('image-forward').click();
  await get('capture-picker').waitFor();
  await page.keyboard.press('Escape');
  assert.ok(await get('image-viewer').isVisible());
  await get('image-edit').click();
  await page.waitForFunction(()=>window.actions.at(-1).op==='view');
  await get('image-pin').click();
  await page.waitForFunction(()=>window.actions.at(-1).op==='pin');
  await page.evaluate(()=>{window.failPin=true;});
  await get('image-pin').click();
  await page.waitForFunction(()=>/Pin limit|贴图数量/.test(document.querySelector('#image-feedback').textContent));
  await get('image-attach-view').click();
  await get('image-viewer').waitFor({state:'hidden'});
  const agreement=await page.evaluate(async()=>{
    const [edit,pin]=window.actions.filter(p=>['pin','view'].includes(p.op));
    const blob=new Blob([Uint8Array.from(atob(window.added),c=>c.charCodeAt(0))],{type:'image/png'});
    const bitmap=await createImageBitmap(blob);
    const ctx=new OffscreenCanvas(5,9).getContext('2d');
    ctx.drawImage(bitmap,0,0);
    const pixel=(x,y)=>Array.from(ctx.getImageData(x,y,1,1).data);
    return [edit.data===pin.data && pin.data===window.added,bitmap.width,bitmap.height,pixel(4,0),pixel(0,8),pixel(2,4)];
  });
  assert.deepEqual(agreement,[true,5,9,[255,0,0,255],[0,0,255,255],[0,0,0,0]]);
  assert.deepEqual(errors,[]);
  await context.close();
}

const browser=await chromium.launch({executablePath,headless:true,chromiumSandbox:true});
try {
  await inspect(browser,'en-US','frost',460);
  await inspect(browser,'zh-CN','star',720);
} finally {await browser.close();}
