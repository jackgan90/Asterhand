import {t} from './i18n.mjs';
import {imageViewer} from './image-viewer.mjs';

const chunkBytes = 24 * 1024;
const maxSize = 80 * 1024 * 1024;
const imageError = key => Object.assign(new Error(t(key)), {messageKey:key});

export async function uploadImage(call,file,staged) {
  if (!file.size || file.size > maxSize) throw imageError('err.chatimage.limit');
  let id, offset = 0;
  while (offset < file.size) {
    const end = Math.min(offset+chunkBytes,file.size);
    const bytes = new Uint8Array(await file.slice(offset,end).arrayBuffer());
    const data = btoa(String.fromCharCode(...bytes));
    const {media} = await call('image_upload', {transfer:{
      ...(id ? {id} : {name:file.name || 'image.png'}), offset,data,final:end === file.size,
    }});
    if (!media?.id || media.next !== end || (id && id !== media.id)) throw imageError('err.chatimage.invalid');
    if (!id) staged?.push(media.id);
    id = media.id;
    offset = end;
    if (offset === file.size && media.image) return media.image;
  }
  throw imageError('err.chatimage.invalid');
}

export async function imageBlob(call,conversation,id,variant,active = () => true,view = {},metadata) {
  const chunks = [];
  let offset = 0;
  while (active()) {
    const {media} = await call('image_read', {
      conversation_id:conversation,transfer:{...view,id,variant,offset},
    });
    const data = Uint8Array.from(atob(media.data),c => c.charCodeAt(0));
    if (!data.length || media.id !== id || media.next !== offset + data.length ||
        media.next > 128*1024*1024) throw imageError('err.chatimage.invalid');
    if (offset===0 && media.image) metadata?.(media.image);
    chunks.push(data);
    if (media.done) return new Blob(chunks,{type:variant === 'original' ? 'application/octet-stream' : 'image/png'});
    offset = media.next;
  }
}

// Share a bounded number of slots with non-media reads without blocking send/stop.
function transferClient(client) {
  let tail = Promise.resolve();
  return (action,fields) => {
    const send = async () => {
      for (let i=0;;i++) {
        try { return await client.call(action,fields); }
        catch (error) {
          if (i>=12 || (!error.notDispatched && error.code !== 'busy')) throw error;
          await new Promise(resolve => setTimeout(resolve,60));
        }
      }
    };
    const request = tail.then(send);
    tail = request.catch(()=>{});
    return request;
  };
}

export function chatImages(client,{conversation,show,changed,report,connect,sending}) {
  const bar = document.getElementById('image-draft');
  const picker = document.getElementById('image-picker');
  if (!bar || !picker || typeof IntersectionObserver === 'undefined') return null;
  const listeners = new AbortController();
  const signal = listeners.signal;
  const input = document.getElementById('input');
  const call = transferClient(client);
  const generate = document.getElementById('image-generate');
  const count = document.getElementById('image-draft-count');
  const select = document.getElementById('image-quality');
  const tiles = new Map();
  const viewer = imageViewer(call,imageBlob,report,signal,file=>add([file]));
  let quality = 'auto';
  let items = [], busy = false, revision = 0, initial = true;
  const thumb = async el => {
    if (!el.isConnected || el.dataset.started) return;
    el.dataset.started = '1';
    try {
      const blob = await imageBlob(call,el.dataset.conv,el.dataset.image,'thumbnail',()=>el.isConnected);
      if (!blob || !el.isConnected) return;
      const url = URL.createObjectURL(blob);
      try {
        el.src = url;
        await el.decode();
      } finally { URL.revokeObjectURL(url); }
    } catch {
      el.removeAttribute('src');
      el.alt = t('err.chatimage.missing');
    }
  };
  const observer = new IntersectionObserver(entries=>{
    for (const entry of entries) if (entry.isIntersecting) {
      observer.unobserve(entry.target);
      void thumb(entry.target);
    }
  });
  function imageView(image,gallery,draft=false) {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'image-tile';
    const img = document.createElement('img');
    // The filename belongs to the button, never to the empty image placeholder.
    button.setAttribute('aria-label',image.name);
    img.alt = '';
    const conv = draft ? '' : conversation();
    img.dataset.conv = conv;
    img.dataset.image = image.id;
    button.title = image.name + ' · ' + image.width + ' × ' + image.height;
    button.append(img);
    button.onclick = ()=>viewer.open(conv,draft ? items : gallery,image);
    if (!draft) observer.observe(img);
    return button;
  }

  // Keep the same slot from the first upload chunk through thumbnail decode.
  function reserveTile(before,generating=false) {
    const tile = document.createElement('div');
    tile.className = 'draft-tile';
    tile.setAttribute('aria-busy','true');
    tile.setAttribute('role','progressbar');
    tile.setAttribute('aria-label',generating ? t('quickinput.image.generating') : t('quickinput.image.processing'));
    bar.insertBefore(tile,before);
    return tile;
  }

  function appendTile(image,tile) {
    const label = document.createElement('span');
    const remove = document.createElement('button');
    remove.type='button';
    remove.textContent='×';
    remove.onclick=()=>{
      const index = items.indexOf(image);
      if (index<0 || busy || sending()) return;
      items.splice(index,1);
      sync();
    };
    const preview = imageView(image,items,true);
    tile.append(preview,label,remove);
    const entry = {tile,label,remove};
    // Let sync() queue the draft update before starting thumbnail reads.
    queueMicrotask(async ()=>{
      await thumb(preview.querySelector('img'));
      tile.removeAttribute('aria-busy');
      tile.removeAttribute('role');
      tile.removeAttribute('aria-label');
    });
    tiles.set(image,entry);
    return entry;
  }

  function paint() {
    // Draft edits only append or remove items. Keep surviving images mounted
    // so neither a pending upload nor a quality change reloads a thumbnail.
    for (const [image,entry] of tiles) {
      if (items.includes(image)) continue;
      entry.tile.remove();
      tiles.delete(image);
    }
    for (const [index,image] of items.entries()) {
      // A restored draft can arrive while a new paste is connecting.
      const {label,remove} = tiles.get(image) ?? appendTile(image,reserveTile(bar.children[index]));
      const number = String(index+1);
      if (label.textContent!==number) label.textContent=number;
      const title = t('quickinput.image.remove');
      if (remove.title!==title) remove.title=title;
      remove.disabled=busy;
    }
    generate.disabled=busy || items.length>=4;
    bar.hidden = !items.length && !busy;
    count.hidden=select.hidden=!items.length;
    const total=items.length+' / 4';
    if (count.textContent!==total) count.textContent=total;
    if (select.value!==quality) select.value=quality;
    changed();
  }
  select.addEventListener('change',()=>{ quality=select.value; sync(); },{signal});
  function sync() {
    revision++;
    paint();
    if (!items.length) quality='auto';
    void call('image_draft',{image_ids:items.map(x=>x.id),quality:items.length ? quality : ''}).catch(report);
  }
  async function add(files,prompt='') {
    if (!files.length && !prompt) return;
    if (busy || items.length+files.length+(prompt?1:0)>4 ||
        [...files,...items].reduce((n,f)=>n+f.size,0)>2*maxSize) return report(imageError('err.chatimage.limit'));
    const slots=Array.from({length:files.length+(prompt?1:0)},()=>reserveTile(count,Boolean(prompt)));
    busy=true;
    show();
    paint();
    const staged=[];
    try {
      await connect();
      const batch=[];
      if (prompt) {
        const {media}=await client.call('image_generate',{image_prompt:prompt});
        if (!media?.image) throw imageError('err.chatimage.generation_failed');
        staged.push(media.image.id);
        batch.push(media.image);
      }
      for (const file of files) batch.push(await uploadImage(call,file,staged));
      if ([...items,...batch].reduce((n,f)=>n+f.size,0)>2*maxSize || items.length+batch.length>4) throw imageError('err.chatimage.limit');
      items.push(...batch);
      batch.forEach((image,index)=>appendTile(image,slots[index]));
    } catch(error) {
      // A later file may fail after earlier uploads or a partial chunk succeeded.
      if (staged.length) void call('image_discard',{image_ids:staged}).catch(()=>{});
      for (const slot of slots) slot.remove();
      busy=false;
      paint();
      input.focus();
      report(error);
      return;
    }
    busy=false;
    sync();
    input.focus();
  }
  generate.addEventListener('click',()=>{
    const prompt=input.value.trim();
    if (!prompt || new TextEncoder().encode(prompt).length>4096) return report(imageError('err.chatimage.prompt'));
    void add([],prompt);
  },{signal});
  document.getElementById('image-add').addEventListener('click',()=>picker.click(),{signal});
  picker.addEventListener('change',()=>{void add([...picker.files]);picker.value='';},{signal});
  input.addEventListener('paste',event=>{
    const files = [...(event.clipboardData?.files ?? [])];
    if (!files.length) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    void add(files);
  },{capture:true,signal});
  document.addEventListener('drop',event=>{
    event.preventDefault();
    void add([...(event.dataTransfer?.files ?? [])]);
  },{signal});
  return {
    imageView,
    get items(){return items.slice();},
    get revision(){return revision;},
    get busy(){return busy;},
    get quality(){return quality;},
    restore(saved,savedQuality,generationEnabled){
      generate.hidden=!generationEnabled;
      if (!initial) return;
      initial=false;
      if (saved?.length && !items.length) {quality=savedQuality||'auto'; items=saved.slice();show();paint();}
    },
    clear(){items=[];sync();},
    submitted(sent) {
      items=items.filter(item=>!sent.includes(item));
      sync();
    },
    paint,dispose(){observer.disconnect();listeners.abort();viewer.close();},
  };
}
