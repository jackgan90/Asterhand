import {t} from './i18n.mjs';

const chunkBytes = 60 * 1024;
const maxFile = 1024 ** 3;
const fileError = messageKey => Object.assign(new Error(t(messageKey)), {messageKey});
const invalid = () => fileError('err.chatfile.invalid');
const cancelled = () => Object.assign(fileError('quickinput.file.cancelled'), {notDispatched:true});
const transient = error => ['unknown','unavailable','busy','file_offset'].includes(error?.code);

export const isFile = attachment => attachment?.kind === 'file';
export function asImage(file) {
  if (file.name) return /\.(png|jpe?g|bmp|gif|webp|tga|dds|hdr|rgbe|exr)$/i.test(file.name);
  return /^image\/(png|jpeg|bmp|gif|webp)$/i.test(file.type);
}

// Only real images count against the image decode budget. Explicitly attaching
// an image as a file preserves its original bytes even on text-only models.
export function checkAttachments(attachments) {
  if (attachments.length > 4) throw fileError('quickinput.file.count');
  let files = 0, images = 0;
  for (const attachment of attachments) {
    if (isFile(attachment)) {
      files += attachment.size;
      if (attachment.size > maxFile || files > 2 * maxFile) throw fileError('err.chatfile.limit');
    } else {
      images += attachment.size;
      if (attachment.size > 80 * 1024 ** 2 || images > 160 * 1024 ** 2) throw fileError('err.chatimage.limit');
    }
  }
}

function encode(bytes) {
  if (bytes.toBase64) return bytes.toBase64();
  let raw = '';
  for (let i=0; i<bytes.length; i+=8192) raw += String.fromCharCode(...bytes.subarray(i,i+8192));
  return btoa(raw);
}

function decode(data) {
  const uint8 = /** @type {Uint8ArrayConstructor & {fromBase64?: (input: string) => Uint8Array}} */ (Uint8Array);
  if (uint8.fromBase64) return uint8.fromBase64(data);
  return Uint8Array.from(atob(data), ch => ch.charCodeAt(0));
}

function complete(media,file) {
  const image = media?.image;
  if (media?.next !== file.size || !media.done || !isFile(image) ||
      image.id !== media.id || image.size !== file.size) throw invalid();
  return image;
}

// After an ambiguous write ask the same owner for the acknowledged offset.
// Never append blind duplicates, nor reopen the original file by its name.
export async function uploadFile(call,file,staged,progress) {
  let id, offset = 0, probing = false;
  for (;;) {
    progress.update(offset);
    const end = Math.min(offset+chunkBytes,file.size);
    let transfer;
    if (probing) {
      transfer = {id};
    } else {
      let bytes;
      try { bytes = new Uint8Array(await file.slice(offset,end).arrayBuffer()); }
      catch { throw fileError('quickinput.file.read_error'); }
      if (bytes.length !== end-offset) throw fileError('quickinput.file.read_error');
      transfer = {...(id ? {id} : {name:file.name,size:file.size}),offset,data:encode(bytes),final:end===file.size};
    }
    progress.check();
    let media;
    try {
      const request = call('file_upload',{transfer});
      // Capture the first receipt even after cancellation so the batch can
      // discard the staging ID. Later chunks already have a cleanup handle.
      ({media} = await (id ? progress.wait(request) : request));
    } catch (error) {
      if (!id || !transient(error)) throw error;
      await progress.retry();
      probing = true;
      continue;
    }
    if (!media?.id || id && media.id !== id) throw invalid();
    if (!id) staged.push(media.id);
    id = media.id;
    if (media.next !== end && !(probing && media.next === offset)) throw invalid();
    probing = false;
    offset = media.next;
    progress.update(offset);
    if (offset === file.size || media.done) return complete(media,file);
  }
}

// The peer, not the sender's last UI update, owns the resume position. A
// stopped preflight has not enqueued anything and can safely be repeated.
export async function syncFile(call,conversation,file,progress) {
  let offset = 0;
  for (;;) {
    progress.update(offset);
    const {media} = await progress.wait(call('file_sync',{
      conversation_id:conversation,transfer:{id:file.id,offset},
    }));
    if (media?.id !== file.id || !Number.isSafeInteger(media.next) ||
        media.next < 0 || media.next > file.size ||
        (media.next === file.size) !== media.done || !media.done && media.next <= offset) throw invalid();
    offset = media.next;
    progress.update(offset);
    if (media.done) return;
  }
}

export async function downloadFile(call,conversation,file,handle,progress) {
  let offset = 0;
  progress.check();
  const writer = await handle.createWritable();
  try {
    for (;;) {
      progress.update(offset);
      let media;
      try {
        ({media} = await progress.wait(call('file_read',{
          conversation_id:conversation,transfer:{id:file.id,variant:'file',offset},
        })));
      } catch (error) {
        if (!transient(error)) throw error;
        await progress.retry();
        continue;
      }
      progress.check();
      if (media?.id !== file.id) throw invalid();
      const data = decode(media.data ?? '');
      if ((!data.length && file.size) || media.next !== offset+data.length ||
          media.next > file.size || (media.next === file.size) !== media.done) throw invalid();
      if (data.length) await writer.write(data);
      offset = media.next;
      progress.update(offset);
      if (media.done) break;
    }
    await writer.close();
  } catch (error) {
    await writer.abort().catch(()=>{});
    throw error;
  }
}

export function fileSize(bytes) {
  const index = [1,2,3].filter(i => bytes >= 1024 ** i).length;
  return (index ? (bytes / 1024 ** index).toFixed(1) : bytes) + ' ' + ['B','KiB','MiB','GiB'][index];
}

export function fileCard(file,save) {
  const card = document.createElement('div');
  card.className = 'file-card';
  const info = document.createElement('div');
  const title = document.createElement('bdi');
  title.textContent = title.title = file.name;
  const meta = document.createElement('small');
  meta.textContent = fileSize(file.size);
  info.append(title,meta);
  card.append(info);
  if (save) {
    const button = document.createElement('button');
    button.type = 'button';
    button.setAttribute('data-i18n-role','file-save');
    button.textContent = t('quickinput.file.save');
    button.onclick = () => save(file);
    card.append(button);
  }
  return card;
}

function transferRow(file,key,container) {
  const row = document.createElement('div');
  row.className = 'file-transfer';
  const label = document.createElement('strong');
  const name = document.createElement('bdi');
  name.textContent = name.title = file.name;
  const bar = document.createElement('progress');
  bar.max = 100;
  const value = document.createElement('small');
  const retry = document.createElement('button');
  const cancel = document.createElement('button');
  retry.type = cancel.type = 'button';
  retry.hidden = true;
  row.append(label,name,bar,value,retry,cancel);
  container.append(row);
  function relocalize() {
    label.textContent = t(retry.hidden ? key : 'quickinput.file.interrupted');
    bar.setAttribute('aria-label',label.textContent);
    retry.textContent = t('quickinput.file.retry');
    cancel.textContent = t('quickinput.nav.cancel');
  }
  relocalize();
  const controller = new AbortController();
  const signal = controller.signal;
  cancel.onclick = () => controller.abort(cancelled());
  function wait(promise) {
    return new Promise((resolve,reject) => {
      const stop = () => reject(signal.reason);
      signal.addEventListener('abort',stop,{once:true});
      promise.then(resolve,reject).finally(()=>signal.removeEventListener('abort',stop));
      if (signal.aborted) stop();
    });
  }
  return {
    relocalize, wait, check:()=>signal.throwIfAborted(), cancel:cancel.onclick,
    close() { row.remove(); },
    update(offset) {
      signal.throwIfAborted();
      const percent = file.size ? Math.floor(100*offset/file.size) : 100;
      if (value.textContent === percent+'%') return;
      bar.value = percent;
      value.textContent = percent+'%';
    },
    async retry() {
      signal.throwIfAborted();
      retry.hidden = false;
      relocalize();
      await wait(new Promise(resolve=>{retry.onclick=resolve;}));
      retry.hidden = true;
      relocalize();
    },
  };
}

// A transfer row stays outside the history viewport. Progress and cancellation
// remain available while messages stream in, scroll away or are re-rendered.
export function fileTransfers(client,makeCall,report) {
  const rows = new Set();
  const container = document.getElementById('file-transfers');
  let saving = false;
  async function run(file,key,task,beforeSend) {
    const progress = transferRow(file,key,container);
    rows.add(progress);
    // A cancelled range can still be travelling. Do not hold the next
    // transfer behind that request, nor allow a queued retry after cancel.
    const send = makeCall();
    const call = (action,fields)=>send(action,fields,()=>{
      progress.check();
      beforeSend?.();
    });
    try { return await task(call,progress); }
    finally { rows.delete(progress); progress.close(); }
  }
  return {
    upload:(file,staged)=>run(file,'quickinput.file.upload',(call,p)=>uploadFile(call,file,staged,p)),
    sync:(conversation,file,check)=>run(file,'quickinput.file.send',(call,p)=>syncFile(call,conversation,file,p),check),
    cancelAll() { for (const row of rows) row.cancel(); },
    relocalize() { for (const row of rows) row.relocalize(); },
    async save(conversation,file) {
      if (saving) return report(fileError('quickinput.node.busy'));
      saving = true;
      const generation = client.generation;
      try {
        const picker = window.showSaveFilePicker;
        if (!picker) throw fileError('quickinput.file.save_error');
        const handle = await picker({suggestedName:file.name});
        if (generation !== client.generation) return;
        await run(file,'quickinput.file.download',(call,p)=>downloadFile(call,conversation,file,handle,p));
      } catch (error) {
        if (error.name === 'AbortError' || error.messageKey === 'quickinput.file.cancelled' || error.code === 'switched') return;
        report(error.messageKey ? error : fileError('quickinput.file.save_error'));
      } finally { saving = false; }
    },
  };
}
