import {t} from './i18n.mjs';
import {imageViewer} from './image-viewer.mjs';
import {isDraftPreview} from './chat-client.mjs';
import {asImage, checkAttachments, fileCard, fileTransfers, isFile} from './chat-files.mjs';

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
  return (action,fields,check) => {
    const generation = client.generation;
    const send = async () => {
      for (let i=0;;i++) {
        // A queued read or busy retry must not inherit the newly selected node.
        if (generation !== client.generation) throw Object.assign(imageError('quickinput.client.closed'), {code:'switched'});
        check?.();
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
  const barEl = document.getElementById('image-draft');
  const pickerEl = document.getElementById('image-picker');
  if (!barEl || !pickerEl || typeof IntersectionObserver === 'undefined') return null;
  const bar = barEl;
  const picker = /** @type {HTMLInputElement} */ (pickerEl);
  const listeners = new AbortController();
  const signal = listeners.signal;
  const input = /** @type {HTMLTextAreaElement | null} */ (document.getElementById('input'));
  // A slow history image must not hold the serial queue for local previews.
  const media = transferClient(client);
  const preview = transferClient(client);
  const call = (action,fields) => (isDraftPreview(action,fields) ? preview : media)(action,fields);
  // A slow remote preview must not delay a local draft update or node change.
  const saveDraft = transferClient(client);
  const transfers = fileTransfers(client,()=>transferClient(client),report);
  const uploadedTo = new WeakMap();
  const stagedImages = new WeakSet();
  const generate = /** @type {HTMLButtonElement | null} */ (document.getElementById('image-generate'));
  const count = document.getElementById('image-draft-count');
  const select = /** @type {HTMLSelectElement | null} */ (document.getElementById('image-quality'));
  const tiles = new Map();
  const viewer = imageViewer(call,imageBlob,report,signal,viewAction);
  let quality = 'auto';
  let slot = '';
  let items = [], busy = false, revision = 0, initial = true, saving = 0, appending = false;
  let imageInput = false;
  const retryTimers = new WeakMap();
  const activeRetryTimers = new Set();
  const thumb = async (el,retry=true) => {
    const active=()=>!signal.aborted && el.isConnected && el.dataset.generation===String(client.generation);
    if (!active() || el.dataset.started) return;
    if (el.dataset.thumbnailFailed) {
      const prev = retryTimers.get(el);
      if (prev !== undefined) { clearTimeout(prev); activeRetryTimers.delete(prev); }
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
      if (retry) {
        const timerID = setTimeout(() => { activeRetryTimers.delete(timerID); void thumb(el,false); }, 1500);
        activeRetryTimers.add(timerID);
        retryTimers.set(el, timerID);
      }
    }
  };
  const observer = new IntersectionObserver(entries=>{
    for (const entry of entries) if (entry.isIntersecting) {
      observer.unobserve(entry.target);
      void thumb(entry.target);
    }
  });
  function imageView(image,gallery,draft=false) {
    // Outbox rows reference the sender's draft until a queue receipt supplies
    // the peer's own attachment IDs. Only persisted/queued items use peer reads.
    const conv = draft || (client.remote && stagedImages.has(image)) ? '' : conversation();
    const generation = client.generation;
    if (isFile(image)) {
      return fileCard(image,draft ? null : file=>{
        if (generation===client.generation) return transfers.save(conv,file);
      });
    }
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'image-tile';
    const img = document.createElement('img');
    // The filename belongs to the button, never to the empty image placeholder.
    button.setAttribute('aria-label',image.name);
    img.alt = '';
    img.dataset.generation = String(generation);
    img.dataset.conv = conv;
    img.dataset.image = image.id;
    button.title = image.name + ' · ' + image.width + ' × ' + image.height;
    button.append(img);
    button.onclick = ()=>{
      if (generation===client.generation) viewer.open(conv,(draft ? items : gallery).filter(item=>!isFile(item)),image);
    };
    if (!draft) observer.observe(img);
    return button;
  }

  // Keep the same slot from the first upload chunk through thumbnail decode.
  function reserveTile(before,generating=false,original=false) {
    const tile = document.createElement('div');
    tile.className = 'draft-tile';
    tile.setAttribute('aria-busy','true');
    tile.setAttribute('role','progressbar');
    const label=original ? 'quickinput.file.upload' : generating ? 'quickinput.image.generating' : 'quickinput.image.processing';
    tile.setAttribute('aria-label',t(label));
    bar.insertBefore(tile,before);
    return tile;
  }

  async function removeItem(image) {
    if (!items.includes(image) || busy || sending() || locked()) return;
    const destination = uploadedTo.get(image);
    if (destination && destination===conversation() && client.remote) {
      // Resolve the local ID on the original pairing before the draft change
      // releases it. A disconnected peer will expire the partial on its own.
      busy=true;
      paint();
      await saveDraft('file_cancel',{conversation_id:destination,transfer:{id:image.id}}).catch(()=>{});
      busy=false;
    }
    if (signal.aborted) return;
    items=items.filter(item=>item!==image);
    sync();
  }

  function appendTile(image,tile) {
    stagedImages.add(image);
    const label = document.createElement('span');
    const remove = document.createElement('button');
    remove.type='button';
    remove.textContent='×';
    remove.onclick=()=>removeItem(image);
    const preview = imageView(image,items,true);
    tile.append(preview,label,remove);
    const entry = {tile,label,remove};
    function ready() {
      tile.removeAttribute('aria-busy');
      tile.removeAttribute('role');
      tile.removeAttribute('aria-label');
    }
    if (isFile(image)) {
      tile.className='draft-tile file-tile';
      ready();
    } else {
      // Let sync() queue the draft update before starting thumbnail reads.
      queueMicrotask(async ()=>{
        await thumb(preview.querySelector('img'));
        ready();
      });
    }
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
      const title = t(isFile(image) ? 'quickinput.file.remove' : 'quickinput.image.remove');
      if (remove.title!==title) remove.title=title;
      remove.disabled=busy || locked();
    }
    if (generate) generate.disabled=busy || locked() || items.length>=4;
    if (select) select.disabled=busy || locked();
    bar.hidden = !items.length && !busy;
    if (count) count.hidden=!items.length;
    if (select) select.hidden=!items.some(item=>!isFile(item));
    transfers.relocalize();
    const total=items.length+' / 4';
    if (count && count.textContent!==total) count.textContent=total;
    if (select && select.value!==quality) select.value=quality;
    changed();
  }
  if (select) select.addEventListener('change',()=>{ if (busy || locked()) { select.value = quality; return; } quality=select.value; sync(); },{signal});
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
    checkAttachments([...items,file]);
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
  async function add(files,prompt='',mode='auto') {
    if (locked()) return;
    if (!files.length && !prompt) return;
    if (busy) return report(imageError('quickinput.node.busy'));
    const sources = files.map(file=>({file,size:file.size,
      kind:mode==='auto' ? asImage(file) ? 'image' : 'file' : mode}));
    try { checkAttachments([...items,...sources,...(prompt?[{size:0}]:[])]); }
    catch (error) { return report(error); }
    const slots=prompt ? [reserveTile(count,true)] : sources.map(source=>reserveTile(count,false,isFile(source)));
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
      for (const source of sources) {
        const file=source.file;
        batch.push(isFile(source) ? await transfers.upload(file,staged) : await uploadImage(call,file,staged));
      }
      checkAttachments([...items,...batch]);
      items.push(...batch);
      batch.forEach((image,index)=>appendTile(image,slots[index]));
    } catch(error) {
      // A later file may fail after earlier uploads or a partial chunk succeeded.
      if (staged.length) void call('image_discard',{image_ids:staged}).catch(()=>{});
      for (const slot of slots) slot.remove();
      busy=false;
      paint();
      input?.focus();
      report(error);
      return;
    }
    busy=false;
    sync();
    input?.focus();
  }
  if (generate) generate.addEventListener('click',()=>{
    if (client.remote || generate.hidden) return;
    const prompt=(input?.value ?? '').trim();
    if (!prompt || new TextEncoder().encode(prompt).length>4096) return report(imageError('err.chatimage.prompt'));
    void add([],prompt);
  },{signal});
  document.getElementById('image-add')?.addEventListener('click',()=>picker.click(),{signal});
  picker.addEventListener('change',()=>{void add([...(picker.files ?? [])],'','image');picker.value='';},{signal});
  const filePicker=/** @type {HTMLInputElement | null} */ (document.getElementById('file-picker'));
  document.getElementById('file-add')?.addEventListener('click',()=>filePicker?.click(),{signal});
  if (filePicker) filePicker.addEventListener('change',()=>{void add([...(filePicker.files ?? [])],'','file');filePicker.value='';},{signal});
  input?.addEventListener('paste',event=>{
    const files = [...(event.clipboardData?.files ?? [])];
    if (!files.length) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    void add(files);
  },{capture:true,signal});
  document.addEventListener('drop',event=>{
    event.preventDefault();
    if (/** @type {HTMLDialogElement | null} */ (document.getElementById('capture-picker'))?.open) return;
    void add([...(event.dataTransfer?.files ?? [])]);
  },{signal});
  return {
    imageView, appendCopy,
    syncLocked() {
      const dis = busy || locked();
      for (const {remove} of tiles.values()) remove.disabled = dis;
      if (select) select.disabled = dis;
      if (generate) generate.disabled = dis || items.length>=4;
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
      transfers.cancelAll();
      viewer.close();
      observer.disconnect();
      imageInput=false;
      if (generate) generate.hidden=true;
    },
    restore(saved,savedQuality,generationEnabled,capabilities){
      if (generate) generate.hidden=client.remote || !generationEnabled;
      imageInput=!!capabilities?.image_input;
      if (!initial) return;
      initial=false;
      if (saved?.length && !items.length) {quality=savedQuality||'auto'; items=saved.slice();show();paint();}
    },
    async checkTarget(attachments) {
      if (imageInput || attachments.every(isFile)) return;
      // The selected model may have changed since the initial handshake.
      const response=await client.call('queue');
      imageInput=!!response.capabilities?.image_input;
      if (!imageInput) throw Object.assign(imageError('err.chatimage.vision'), {code:'model_no_vision'});
    },
    async syncFiles(destination,attachments,unchanged) {
      const files=attachments.filter(isFile);
      if (!client.remote || !files.length) return;
      const generation=client.generation;
      function check() {
        if (generation!==client.generation || signal.aborted || saving || locked() || !unchanged()) {
          throw imageError('quickinput.ui.draft_changed_reselect');
        }
      }
      if (busy || !destination || !files.every(item=>items.includes(item))) throw imageError('quickinput.ui.draft_changed_reselect');
      check();
      busy=true;
      paint();
      try {
        for (const file of files) {
          uploadedTo.set(file,destination);
          await transfers.sync(destination,file,check);
          check();
        }
      } finally {
        busy=false;
        paint();
      }
    },
    clear(){items=[];sync();},
    submitted(ids) {
      if (!ids?.length || !items.some(item=>ids.includes(item.id))) return;
      items=items.filter(item=>!ids.includes(item.id));
      sync();
    },
    paint,dispose(){for(const id of activeRetryTimers)clearTimeout(id);activeRetryTimers.clear();transfers.cancelAll();observer.disconnect();listeners.abort();viewer.close();},
  };
}
