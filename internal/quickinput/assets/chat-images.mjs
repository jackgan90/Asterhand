import {t} from './i18n.mjs';
import {imageViewer} from './image-viewer.mjs';
import {isDraftPreview} from './chat-client.mjs';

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
    const generation = client.generation;
    const send = async () => {
      for (let i=0;;i++) {
        // A queued read or busy retry must not inherit the newly selected node.
        if (generation !== client.generation) throw Object.assign(imageError('quickinput.client.closed'), {code:'switched'});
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

export function chatImages(client,{cache,conversation,show,changed,report,connect,sending,locked = () => false,viewAction}) {
  const bar = document.getElementById('image-draft');
  const picker = document.getElementById('image-picker');
  if (!bar || !picker || typeof IntersectionObserver === 'undefined') return null;
  const listeners = new AbortController();
  const signal = listeners.signal;
  const input = document.getElementById('input');
  // A slow history image must not hold the serial queue for local previews.
  const media = transferClient(client);
  const preview = transferClient(client);
  const call = (action,fields) => (isDraftPreview(action,fields) ? preview : media)(action,fields);
  // A slow remote preview must not delay a local draft update or node change.
  const saveDraft = transferClient(client);
  const stagedImages = new WeakSet();
  const generate = document.getElementById('image-generate');
  const count = document.getElementById('image-draft-count');
  const select = document.getElementById('image-quality');
  const tiles = new Map();
  const viewer = imageViewer(call,imageBlob,report,signal,viewAction);
  let quality = 'auto';
  let slot = '';
  let items = [], busy = false, revision = 0, initial = true, saving = 0, appending = false;
  let imageInput = false;
  const retryTimers = new WeakMap();
  const thumb = async (el,retry=true) => {
    const active=()=>!signal.aborted && el.isConnected && el.dataset.generation===String(client.generation);
    if (!active() || el.dataset.started) return;
    if (el.dataset.thumbnailFailed) {
      clearTimeout(retryTimers.get(el));
      retryTimers.delete(el);
      delete el.dataset.thumbnailFailed;
    }
    el.dataset.started = '1';
    try {
      const {conv, image} = el.dataset;
      const address = {node_id:client.node, role_id:client.role};
      const cached = conv && cache.thumbnail(address, conv, image);
      const blob = cached || await imageBlob(call,conv,image,'thumbnail',active);
      if (!blob || !active()) return;
      const url = URL.createObjectURL(blob);
      try {
        el.src = url;
        await el.decode();
        if (conv && !cached && active()) cache.rememberThumbnail(address, conv, image, blob);
        el.alt = '';
      } finally { URL.revokeObjectURL(url); }
    } catch {
      if (!active()) return;
      el.removeAttribute('src');
      el.alt = t('err.chatimage.missing');
      delete el.dataset.started;
      el.dataset.thumbnailFailed = '1';
      if (retry) retryTimers.set(el,setTimeout(() => void thumb(el,false),1500));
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
    // Outbox rows reference the sender's draft until a queue receipt supplies
    // the peer's own image IDs. Only persisted/queued images use peer reads.
    const conv = draft || (client.remote && stagedImages.has(image)) ? '' : conversation();
    const generation = client.generation;
    img.dataset.generation = String(generation);
    img.dataset.conv = conv;
    img.dataset.image = image.id;
    button.title = image.name + ' · ' + image.width + ' × ' + image.height;
    button.append(img);
    button.onclick = ()=>{
      if (generation===client.generation) viewer.open(conv,draft ? items : gallery,image);
    };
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
    stagedImages.add(image);
    const label = document.createElement('span');
    const remove = document.createElement('button');
    remove.type='button';
    remove.textContent='×';
    remove.onclick=()=>{
      const index = items.indexOf(image);
      if (index<0 || busy || sending() || locked()) return;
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
      remove.disabled=busy || locked();
    }
    generate.disabled=busy || locked() || items.length>=4;
    select.disabled=busy || locked();
    bar.hidden = !items.length && !busy;
    count.hidden=select.hidden=!items.length;
    const total=items.length+' / 4';
    if (count.textContent!==total) count.textContent=total;
    if (select.value!==quality) select.value=quality;
    changed();
  }
  select.addEventListener('change',()=>{ if (busy || locked()) { select.value = quality; return; } quality=select.value; sync(); },{signal});
  function sync() {
    revision++;
    if (!items.length) quality='auto';
    saving++;
    paint();
    void saveDraft('image_draft',{image_ids:items.map(x=>x.id),quality:items.length ? quality : '', ...(slot ? {draft_slot:slot} : {})})
      .catch(report).finally(()=>{ saving--;changed(); });
  }

  // Only a service receipt publishes the reserved tile. A timeout checks the
  // same upload ID in the original slot, without repeating the write.
  async function appendCopy(file, {scope, joined, active}) {
    if (busy || saving || sending() || locked() || !active()) throw imageError('quickinput.node.busy');
    if (items.length>=4 || file.size>maxSize || items.reduce((n,f)=>n+f.size,file.size)>2*maxSize) {
      throw imageError('err.chatimage.limit');
    }
    const target = {node_id:client.node, role_id:client.role};
    const generation=client.generation, originalRevision=revision;
    const previous = items.map(item=>item.id);
    const guard = {id:crypto.randomUUID(),slot,scope,joined,previous,quality};
    const staged=[];
    const tile=reserveTile(count);
    busy=appending=true;
    paint();
    function check() {
      if (signal.aborted || saving || sending() || locked() || !active()) throw imageError('quickinput.capture.changed');
    }
    try {
      const image=await uploadImage((action,fields)=>{
        check();
        return saveDraft(action,{...fields,target,image_append:guard});
      },file,staged);
      check();
      const commit=condition=>saveDraft('image_draft',{target,image_ids:[image.id],image_append:condition});
      let receipt;
      try {
        receipt=await commit(guard);
      } catch(error) {
        if (error.code!=='unknown') throw error;
        receipt=await commit({...guard,receipt:true});
      }
      const files=receipt.draft_images;
      if (!files || files.length!==previous.length+1 || files.at(-1).id!==image.id ||
          previous.some((id,i)=>id!==files[i].id) || receipt.draft_quality!==quality) {
        throw imageError('quickinput.capture.changed');
      }
      // The viewer can close while the final receipt is in flight. It no
      // longer owns the copy. Reflect it only in the unchanged draft.
      if (signal.aborted || generation!==client.generation || slot!==guard.slot || revision!==originalRevision) {
        throw imageError('quickinput.capture.changed');
      }
      items.push(image);
      revision++;
      appendTile(image,tile);
    } catch(error) {
      tile.remove();
      if (staged.length && !signal.aborted) {
        await saveDraft('image_discard',{target,image_ids:staged,image_append:guard}).catch(()=>{});
      }
      throw error;
    } finally {
      busy=appending=false;
      if (!signal.aborted) paint();
    }
  }
  async function add(files,prompt='') {
    if (locked()) return;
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
      if (locked()) throw imageError('quickinput.people.view');
      const batch=[];
      if (prompt) {
        if (client.remote) throw imageError('err.chatimage.generation_disabled');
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
    if (client.remote || generate.hidden) return;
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
    imageView, appendCopy,
    syncLocked() {
      const dis = busy || locked();
      for (const {remove} of tiles.values()) remove.disabled = dis;
      select.disabled = dis;
      generate.disabled = dis || items.length>=4;
    },
    retryFailedThumbnails() {
      // Stable rows survive a history refresh without another intersection.
      for (const el of document.querySelectorAll('img[data-thumbnail-failed]')) void thumb(el);
    },
    get items(){return items.slice();},
    get revision(){return revision;},
    get slot(){return slot;},
    get appending(){return appending;},
    get busy(){return busy || saving>0;},
    get quality(){return quality;},
    bindDraft(id) {slot=id;},
    async claimDraft(id) {
      if (!items.length || id === slot) {slot=id;return;}
      // Moving a prepared draft to its final topic must happen before the
      // send receipt (or a later edit) can release its original file IDs.
      slot=id;
      saving++;
      try {
        await saveDraft('image_draft',{image_ids:items.map(x=>x.id),quality,draft_slot:id});
      } finally {saving--;changed();}
    },
    activate(id, files, savedQuality) {
      viewer.close();
      slot=id;
      initial=false;
      items=files.slice();
      quality=savedQuality || 'auto';
      revision++;
      paint();
    },
    switchTarget() {
      viewer.close();
      observer.disconnect();
      imageInput=false;
      generate.hidden=true;
    },
    restore(saved,savedQuality,generationEnabled,capabilities){
      generate.hidden=client.remote || !generationEnabled;
      imageInput=!!capabilities?.image_input;
      if (!initial) return;
      initial=false;
      if (saved?.length && !items.length) {quality=savedQuality||'auto'; items=saved.slice();show();paint();}
    },
    async checkTarget() {
      if (imageInput) return;
      // The selected model may have changed since the initial handshake.
      const response=await client.call('queue');
      imageInput=!!response.capabilities?.image_input;
      if (!imageInput) throw Object.assign(imageError('err.chatimage.vision'), {code:'model_no_vision'});
    },
    clear(){items=[];sync();},
    submitted(ids) {
      if (!ids?.length || !items.some(item=>ids.includes(item.id))) return;
      items=items.filter(item=>!ids.includes(item.id));
      sync();
    },
    paint,dispose(){observer.disconnect();listeners.abort();viewer.close();},
  };
}
