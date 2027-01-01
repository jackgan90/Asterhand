// Load the bundled markup and styles without starting the app or touching the clipboard.
import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';

const {ASTERHAND_PLAYWRIGHT_MODULE:modulePath, ASTERHAND_BROWSER_EXECUTABLE:executablePath}=process.env;
const desktop=new URL('../internal/quickinput/assets/',import.meta.url);
const web=new URL('../web/',import.meta.url);
const pages=['index.html','command-log.html','notification.html','worker-action.html','capture.html','web/index.html','web/management.html'];

test('button labels stay out of text selections on every UI surface',{
  skip:(!modulePath || !executablePath) && 'Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE',
},async t=>{
  const {chromium}=await import(pathToFileURL(modulePath).href);
  const browser=await chromium.launch({executablePath,headless:true,chromiumSandbox:true});
  t.after(()=>browser.close());
  for (const file of pages) await t.test(file,async t=>{
    const page=await browser.newPage({javaScriptEnabled:false});
    t.after(()=>page.close());
    const root=file.startsWith('web/') ? web : desktop;
    await page.route('**/*',async route=>{
      const {pathname}=new URL(route.request().url());
      if (pathname === '/icons/chevron.svg' || pathname === '/web/icons/chevron.svg') {
        return route.fulfill({body: await readFile(new URL('icons/chevron.svg', web)), contentType: 'image/svg+xml'});
      }
      const match=/^\/(web\/)?((?:sharedassets\/)?[a-z-]+\.(html|css))$/.exec(pathname);
      if (!match) return route.abort();
      const body=await readFile(new URL(match[2],match[1] ? web : root));
      await route.fulfill({body,contentType:'text/'+match[3]+'; charset=utf-8'});
    });
    await page.goto('https://controls.invalid/'+file);
    const {selectable,content}=await page.evaluate(()=>{
      const parent=document.querySelector('#editor') || document.body;
      const dynamic=document.createElement('button');
      const label=document.createElement('span');
      label.textContent='Action';
      dynamic.append(label);
      parent.append(dynamic);
      const buttons=[...document.querySelectorAll('button, [role="button"], select, summary'),label];
      const content=document.querySelectorAll('textarea, #image-caption, #image-feedback, #chat-messages, #log-columns');
      const name=el=>el.id || el.outerHTML.slice(0,80);
      const canSelect=el=>getComputedStyle(el).userSelect!=='none';
      return {selectable:buttons.filter(canSelect).map(name),content:[...content].filter(el=>!canSelect(el)).map(name)};
    });
    assert.deepEqual(selectable,[]);
    assert.deepEqual(content,[]);
  });
});
