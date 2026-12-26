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
  window.hideRequests=0;
  window.selected=[];
  window.edges=[];
  host.postMessage=({kind,chat,capture,id,edge})=>{
    if (kind==='hide') window.hideRequests++;
    if (kind==='size_edge') window.edges.push(edge);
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
      const image=chat.transfer.name==='large.png' ? {id,size,name:'large.png',width:900,height:600}
        : {id,size,name:'example.png',width:9,height:5};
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

async function checkEdges(page) {
  const {width,height}=page.viewportSize();
  const x=width/2, y=height/2, right=width-2, bottom=height-2;
  await page.evaluate(()=>{window.edges=[];});
  for (const [a,b] of [[2,y],[right,y],[x,2],[2,2],[right,2],[x,bottom],[2,bottom],[right,bottom]]) {
    await page.mouse.click(a,b);
  }
  assert.deepEqual(await page.evaluate(()=>window.edges),[1,2,3,4,5,6,7,8]);
}

async function checkViewerEscape(page,compact,count) {
  assert.ok(await page.locator('#image-viewer').isVisible());
  await page.keyboard.down('Escape');
  assert.ok(await page.locator('#image-viewer').isHidden());
  // Holding Escape must not also hide the window once focus leaves the dialog.
  await page.keyboard.down('Escape');
  await page.keyboard.up('Escape');
  assert.equal(await page.evaluate(()=>window.hideRequests),0);
  assert.equal(await page.locator('#chat-panel').isHidden(),compact);
  assert.equal(await page.locator('#image-draft .image-tile').count(),count);
  assert.equal(await page.locator('#input').inputValue(),'original');
  await checkEdges(page);
}

async function checkViewerSize(page) {
  // Use the regular file input to open the expanded chat with a large image.
  await page.evaluate(async()=>{
    const canvas=document.createElement('canvas');
    canvas.width=900; canvas.height=600;
    const png=await new Promise(resolve=>canvas.toBlob(resolve));
    const files=new DataTransfer();
    files.items.add(new File([png],'large.png',{type:'image/png'}));
    const picker=document.querySelector('#image-picker');
    picker.files=files.files;
    picker.dispatchEvent(new Event('change'));
  });
  await page.setViewportSize({width:700,height:480});
  await page.locator('#chat-panel').waitFor();
  await page.locator('#image-draft .image-tile').nth(2).click();
  const pic=page.locator('#image-full');
  await page.waitForFunction(()=>document.querySelector('#image-full').naturalWidth===900);
  await checkEdges(page);
  const src=await pic.getAttribute('src');
  const before=await pic.boundingBox();
  // The browser fixture records the sizing request. Simulate the host's new client area.
  await page.mouse.move(698,478);
  await page.mouse.down();
  await page.setViewportSize({width:1060,height:840});
  await page.mouse.up();
  await page.waitForFunction(()=>document.querySelector('#image-full').getBoundingClientRect().width===900);
  assert.ok(before.width<900);
  await checkToolbarSelection(page);
  await page.locator('#image-rotate').click();
  await page.setViewportSize({width:540,height:460});
  await page.waitForFunction(()=>{
    const box=document.querySelector('#image-full').getBoundingClientRect();
    return Math.abs(box.height-document.querySelector('#image-stage').clientHeight)<1 && box.height>box.width;
  });
  await page.locator('#image-zoom').click();
  await page.setViewportSize({width:720,height:540});
  assert.equal((await pic.boundingBox()).height,900);
  await page.mouse.move(300,220);
  await page.mouse.wheel(0,-100);
  await page.waitForFunction(()=>document.querySelector('#image-zoom').textContent==='120%');
  await page.mouse.down();
  await page.mouse.move(340,250,{steps:3});
  await page.mouse.up();
  await page.setViewportSize({width:850,height:660});
  const stage=await page.locator('#image-stage').boundingBox();
  const moved=await pic.boundingBox();
  assert.equal(Math.round(moved.height),1080);
  assert.equal(Math.round(moved.x+moved.width/2-stage.x-stage.width/2),40);
  assert.equal(Math.round(moved.y+moved.height/2-stage.y-stage.height/2),30);
  await page.locator('#image-fit').click();
  await page.setViewportSize({width:640,height:480});
  await page.waitForFunction(()=>{
    const image=document.querySelector('#image-full').getBoundingClientRect();
    const area=document.querySelector('#image-stage').getBoundingClientRect();
    return Math.abs(image.top-area.top)<1 && Math.abs(image.bottom-area.bottom)<1;
  });
  assert.equal(await pic.getAttribute('src'),src);
  await checkViewerEscape(page,false,3);
  await page.locator('#input').press('Escape');
  assert.equal(await page.evaluate(()=>window.hideRequests),1);
}

async function checkToolbarSelection(page) {
  const start=await page.locator('#image-fit').boundingBox();
  const end=await page.locator('#image-save').boundingBox();
  for (const x of [start.x+12,start.x-3]) {
    await page.mouse.move(x,start.y+start.height/2);
    await page.mouse.down();
    await page.mouse.move(end.x+end.width-8,end.y+end.height/2,{steps:8});
    await page.mouse.up();
    assert.equal(await page.evaluate(()=>getSelection().toString().trim()),'');
  }
  await page.locator('#image-caption').dblclick({position:{x:10,y:9}});
  assert.match(await page.evaluate(()=>getSelection().toString()),/large/);
}

async function checkRecordingPicker(page,locale) {
  const get=id=>page.locator('#capture-'+id);
  const emit=capture=>page.evaluate(capture=>window.native({kind:'capture',capture}),capture);
  const session={id:'record-capture',token:'token'};
  const offer={op:'record_offer',...session,total:1024,format:'mp4'};
  await emit(offer);
  await get('picker').waitFor();
  assert.equal(await get('picker-title').textContent(),locale==='zh-CN'?'发送录屏':'Send recording');
  assert.equal(await get('topic').inputValue(),'new');
  assert.equal(await get('topic').locator('option').count(),1);
  assert.equal(await get('caption').inputValue(),'');
  assert.ok(await get('picker').evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight));
  const size=page.viewportSize();
  await page.setViewportSize({width:size.width,height:148});
  assert.ok(await get('picker').evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight));
  await page.setViewportSize(size);
  await get('caption').fill('Only the recording');
  await page.keyboard.press('Enter');
  assert.equal(await page.evaluate(()=>window.actions.at(-1).op),'record_ready');
  await page.keyboard.press('Escape');
  await page.waitForFunction(()=>window.actions.at(-1).op==='record_cancel');
  await emit({...session,op:'record_result',code:'cancel'});
  await get('picker').waitFor({state:'hidden'});
  assert.equal(await page.evaluate(()=>window.hideRequests),0);
  const next={...session,token:'retry'};
  await emit({...offer,...next,format:'gif'});
  await get('picker').waitFor();
  assert.equal(await get('caption').inputValue(),'');
  await get('caption').fill('Review this GIF');
  await get('accept').click();
  assert.deepEqual(await page.evaluate(()=>window.actions.at(-1)),{
    op:'record_send',...next,node_id:'local-capture-node',role_id:'default',scope:'',conversation_id:'',text:'Review this GIF',
  });
  await emit({...next,op:'record_progress',offset:256,total:1024});
  assert.match(await get('notice').textContent(),/25%/);
  assert.ok(await get('accept').isDisabled());
  await emit({...next,op:'record_result',code:'err.chatfile.invalid'});
  await get('picker').waitFor({state:'hidden'});
  assert.equal(await page.locator('#input').inputValue(),'original');
  assert.equal(await page.locator('#image-draft .image-tile').count(),1);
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
  await checkRecordingPicker(page,locale);
  await page.locator('#image-draft .image-tile').click();
  await checkEdges(page);
  assert.ok(await get('image-viewer').isVisible());
  await get('image-rotate').click();
  const bounds=await get('image-full').boundingBox();
  assert.deepEqual([bounds.width,bounds.height],[5,9]);
  await page.mouse.click(bounds.x+1,bounds.y+1);
  assert.deepEqual(await page.evaluate(()=>window.selected),[[1,3]]);
  await get('image-forward').click();
  await get('capture-picker').waitFor();
  assert.ok(await get('capture-caption').isHidden());
  await page.keyboard.press('Escape');
  await get('capture-picker').waitFor({state:'hidden'});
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
  await page.locator('#image-draft .image-tile').first().click();
  await get('image-channel').focus();
  await checkViewerEscape(page,true,2);
  await checkViewerSize(page);
  assert.deepEqual(errors,[]);
  await context.close();
}

const browser=await chromium.launch({executablePath,headless:true,chromiumSandbox:true});
try {
  await inspect(browser,'en-US','frost',460);
  await inspect(browser,'zh-CN','star',720);
} finally {await browser.close();}
