import {t} from './i18n.mjs';

export function describeImage(image) {
  const format = image.format?.toUpperCase();
  return [image.name, format, image.texture,
    image.width && image.width+' × '+image.height,
    image.size && Math.ceil(image.size/1024)+' KiB',
    image.mips && image.mips+' MIP',
    image.faces && 'Cube', image.layers>1 && '× '+image.layers,
    image.depth>1 && 'Z × '+image.depth,
    format==='GIF' && t('quickinput.image.first'),
  ].filter(Boolean).join(' · ');
}

export async function saveOriginal(picker,image,read) {
  const handle = await picker({suggestedName:image.name});
  const blob = await read();
  if (!blob) return;
  const writer = await handle.createWritable();
  try { await writer.write(blob); await writer.close(); }
  catch (error) {await writer.abort().catch(()=>{}); throw error;}
  return true;
}

const faces=['+X','-X','+Y','-Y','+Z','-Z'];
export function textureOptions(image,mip) {
  const range=n=>Array.from({length:n},(_,i)=>i);
  return {
    mip:range(image.mips||1),
    layer:range(image.layers||1),
    face:faces.filter((_,i)=>image.faces & (1<<i)),
    slice:range(Math.max(1,(image.depth||1)>>mip)),
    exposure:image.hdr ? range(33).map(i=>i-16) : [],
  };
}

// The bounding rectangle already includes pan and zoom. Undo the quarter
// turn on integer pixel indices so a mirrored edge never maps to width.
export function sourcePixel(rect,width,height,turns,clientX,clientY) {
  const w=turns%2 ? height : width, h=turns%2 ? width : height;
  if (!rect.width || !rect.height) return;
  const u=Math.floor((clientX-rect.left)*w/rect.width);
  const v=Math.floor((clientY-rect.top)*h/rect.height);
  if (u<0 || v<0 || u>=w || v>=h) return;
  switch (turns) {
    case 1: return [v,height-1-u];
    case 2: return [width-1-u,height-1-v];
    case 3: return [width-1-v,u];
    default: return [u,v];
  }
}

export async function rotatedView(blob,turns) {
  if (!turns) return blob;
  const image=await createImageBitmap(blob);
  const canvas=document.createElement('canvas');
  try {
    const {width:w,height:h}=image;
    canvas.width=turns%2 ? h : w;
    canvas.height=turns%2 ? w : h;
    const ctx=canvas.getContext('2d');
    if (!ctx) throw new Error(t('quickinput.image.export_error'));
    // Exact integer transforms, independent of CSS fit and display DPI.
    if (turns===1) ctx.setTransform(0,1,-1,0,h,0);
    if (turns===2) ctx.setTransform(-1,0,0,-1,w,h);
    if (turns===3) ctx.setTransform(0,-1,1,0,0,w);
    ctx.drawImage(image,0,0);
    const result=await new Promise(resolve=>canvas.toBlob(resolve,'image/png'));
    if (!result) throw new Error(t('quickinput.image.export_error'));
    return result;
  } finally {
    image.close();
    canvas.width=canvas.height=0;
  }
}

export function imageViewer(call,read,report,signal,viewAction) {
  const dialog = /** @type {HTMLDialogElement} */ (document.getElementById('image-viewer'));
  const grips = /** @type {HTMLElement} */ (document.getElementById('resize-grips'));
  const surface = /** @type {HTMLElement} */ (document.getElementById('image-stage'));
  const pic = /** @type {HTMLImageElement} */ (document.getElementById('image-full'));
  const caption = /** @type {HTMLElement} */ (document.getElementById('image-caption'));
  const zoom = /** @type {HTMLElement} */ (document.getElementById('image-zoom'));
  const channel = /** @type {HTMLSelectElement} */ (document.getElementById('image-channel'));
  const feedback = /** @type {HTMLElement} */ (document.getElementById('image-feedback'));
  const copy = /** @type {HTMLButtonElement} */ (document.getElementById('image-copy'));
  const save = /** @type {HTMLButtonElement} */ (document.getElementById('image-save'));
  for (const c of ['rgba','rgb','r','g','b','a']) channel.add(new Option(c.toUpperCase(),c));
  const controls=/** @type {HTMLElement} */ (document.getElementById('image-views'));
  const attachView=/** @type {HTMLButtonElement} */ (document.getElementById('image-attach-view'));
  const rotate=/** @type {HTMLButtonElement | null} */ (document.getElementById('image-rotate'));
  const edit=/** @type {HTMLButtonElement | null} */ (document.getElementById('image-edit'));
  const pin=/** @type {HTMLButtonElement | null} */ (document.getElementById('image-pin'));
  const forward=/** @type {HTMLButtonElement | null} */ (document.getElementById('image-forward'));
  const buttons=/** @type {HTMLButtonElement[]} */ ([rotate,edit,pin,forward,attachView,copy,save].filter(Boolean));
  /** @type {Record<string, any>} */
  let view={};
  let current,sampleID=0,turns=0,reading=false,exporting=false;
  function configure(image) {
    controls.replaceChildren();
    const labels={mip:'MIP',face:t('quickinput.image.face'),layer:t('quickinput.image.layer'),
      slice:t('quickinput.image.slice'),exposure:t('quickinput.image.exposure')};
    for(const [field,rawOptions] of Object.entries(textureOptions(image,view.mip||0))) {
      /** @type {Array<string | number>} */
      const options = rawOptions;
      if (!options.includes(view[field])) {
        if (field==='face' && options.length) view.face=options[0];
        else delete view[field];
      }
      if(options.length<2)continue;
      const label=document.createElement('label');
      label.textContent=labels[field]+' ';
      const select=document.createElement('select');
      for(const value of options)select.add(new Option(String(value),String(value)));
      select.value=String(view[field]??0);
      select.onchange=()=>{
        view[field]=field==='face'?select.value:Number(select.value);
        if (field==='mip') configure(image);
        feedback.textContent=t('quickinput.image.pixel');
        void display(index,true);
      };
      label.append(select);
      controls.append(label);
    }
  }
  let conv, images=[], index=0, generation=0, url='', drag;
  let scale=1, x=0, y=0, autoFit=true;
  function draw() {
    pic.style.transform = 'translate('+x+'px,'+y+'px) scale('+scale+') rotate('+turns*90+'deg)';
    zoom.textContent = Math.round(scale*100)+'%';
  }
  function fit(native=false,source=pic) {
    if (!source.naturalWidth) return;
    autoFit=!native;
    x=y=0;
    const w=turns%2 ? source.naturalHeight : source.naturalWidth;
    const h=turns%2 ? source.naturalWidth : source.naturalHeight;
    scale = native ? 1 : Math.min(1,surface.clientWidth/w,surface.clientHeight/h);
    draw();
  }
  // The toolbar can wrap as the window narrows. Fit the remaining image area.
  const resize = new window.ResizeObserver(()=>{
    if (autoFit && current && surface.clientWidth && surface.clientHeight) fit();
  });
  function loading(active) {
    reading=active;
    surface.setAttribute('aria-busy',String(active));
    for (const button of buttons) button.disabled=active || exporting || !current;
  }
  function reset() {
    zoom.textContent='';
    pic.alt='';
    feedback.textContent='';
    current=null;
    turns=0;
    for (const button of buttons) button.disabled=true;
    if (url) URL.revokeObjectURL(url);
    url='';
    drag=null;
    pic.removeAttribute('src');
  }
  function close() {
    generation++;
    resize.disconnect();
    if (dialog.open) document.body.append(grips);
    loading(false);
    reset();
    dialog.close();
    images=[];
  }
  async function display(i,change=false) {
    const version = ++generation;
    exporting=false;
    if (!change) reset();
    loading(true);
    index = (i+images.length)%images.length;
    const image = images[index];
    if (!change) {
      channel.value='rgba';
      view={};
      configure(image);
    }
    function describe(meta) {
      if (meta!==image) {
        Object.assign(image,meta);
        configure(image);
      }
      caption.textContent = describeImage(image)+' · '+(index+1)+' / '+images.length;
      caption.title=caption.textContent;
    }
    if (!change) describe(image);
    let pendingURL;
    try {
      const blob = await read(call,conv,image.id,'preview',()=>version===generation,
        {...view,channel:channel.value},meta=>{if(version===generation && !current)describe(meta);});
      if (!blob || version!==generation) return;

      // Keep the displayed frame and its transform until the new pixels are ready.
      const next = new Image();
      pendingURL = URL.createObjectURL(blob);
      next.src = pendingURL;
      await next.decode();
      if (version!==generation) return;
      const sameSize = current && pic.naturalWidth===next.naturalWidth && pic.naturalHeight===next.naturalHeight;
      const previousURL = url;
      current=blob;
      url=pendingURL;
      pendingURL=null;
      pic.src=url;
      pic.alt=image.name;
      if (!sameSize) fit(false,next);
      if (previousURL) URL.revokeObjectURL(previousURL);
      // A channel switch does not invalidate an existing source pixel reading.
      if (!previousURL || feedback.textContent===t('quickinput.image.processing')) {
        feedback.textContent=t('quickinput.image.pixel');
      }
    } catch(error) {
      if (version===generation) {
        reset();
        pic.alt=t('err.chatimage.missing');
        report(error);
      }
    } finally {
      if (pendingURL) URL.revokeObjectURL(pendingURL);
      if (version===generation) loading(false);
    }
  }
  channel.onchange=()=>display(index,true);
  if (rotate) rotate.onclick=()=>{
    if (reading || exporting || !current) return;
    turns=(turns+1)%4;
    sampleID++;
    feedback.textContent=t('quickinput.image.pixel');
    fit();
  };
  async function exportImage(action) {
    if (reading || exporting || !current) return;
    const version=generation, image=images[index];
    const active=()=>version===generation && !signal.aborted;
    const transfer={...view,channel:channel.value,id:image.id,variant:'preview',offset:0};
    const source=conv;
    async function authorize() {
      if (!active()) return false;
      // Refetch the first range under the original conversation's current
      // grant. A cached local frame is not a grant to export a revoked image.
      const {media}=await call('image_read',{conversation_id:source,transfer});
      if (media?.id!==image.id || !media.data) throw new Error(t('err.chatimage.missing'));
      return active();
    }
    exporting=true;
    sampleID++;
    loading(false);
    feedback.textContent=t('quickinput.image.processing');
    try {
      if (action==='save') {
        await saveOriginal(options=>{
          if (!window.showSaveFilePicker) throw new Error(t('quickinput.image.export_error'));
          return window.showSaveFilePicker(options);
        },image,
          ()=>read(call,source,image.id,'original',active));
        if(active())feedback.textContent=t('quickinput.image.saved');
        return;
      }
      const blob=await rotatedView(current,turns);
      if (!await authorize()) return;
      if (action==='copy') {
        await navigator.clipboard.write([new ClipboardItem({'image/png':blob})]);
        if(active())feedback.textContent=t('quickinput.image.copied');
        return;
      }
      const name=action==='attach' ? image.name.replace(/\.[^.]+$/,'').slice(0,28)+'-'+channel.value+'.png' : 'image.png';
      const accepted=await viewAction(action,new File([blob],name,{type:'image/png'}),{active,authorize});
      if (active() && accepted && (action==='attach' || action==='forward')) close();
      if (active()) feedback.textContent=t('quickinput.image.pixel');
    } catch (e) {
      if(active())feedback.textContent=e.name==='AbortError'?'':t(e.messageKey || 'quickinput.image.export_error');
    } finally {
      if(active()) { exporting=false; loading(false); }
    }
  }
  attachView.onclick=()=>exportImage('attach');
  copy.onclick=()=>exportImage('copy');
  save.onclick=()=>exportImage('save');
  if (edit) edit.onclick=()=>exportImage('view');
  if (pin) pin.onclick=()=>exportImage('pin');
  if (forward) forward.onclick=()=>exportImage('forward');
  const move = n=>{if (images.length>1) void display(index+n);};
  dialog.addEventListener('keydown',event=>{
    if (event.key==='Escape') {event.preventDefault();event.stopPropagation();close();}
    if (/** @type {HTMLElement | null} */ (event.target)?.closest?.('select,input')) return;
    if (event.key==='ArrowLeft') move(-1);
    if (event.key==='ArrowRight') move(1);
  },{signal});
  dialog.addEventListener('cancel',event=>{event.preventDefault();close();},{signal});
  /** @type {HTMLElement} */ (document.getElementById('image-close')).onclick=close;
  const prevButton = /** @type {HTMLButtonElement} */ (document.getElementById('image-prev'));
  const nextButton = /** @type {HTMLButtonElement} */ (document.getElementById('image-next'));
  prevButton.onclick=()=>move(-1);
  nextButton.onclick=()=>move(1);
  /** @type {HTMLElement} */ (document.getElementById('image-fit')).onclick=()=>fit();
  zoom.onclick=()=>fit(true);
  surface.onclick=event=>{if(event.target===surface)close();};
  pic.ondblclick=()=>fit(scale!==1);
  surface.onwheel=event=>{
    event.preventDefault();
    autoFit=false;
    scale=Math.min(32,Math.max(.02,scale*(event.deltaY<0?1.2:1/1.2)));
    draw();
  };
  let origin;
  pic.onpointerup=async event=>{
    if(!current || reading || exporting || !origin || Math.hypot(event.clientX-origin[0],event.clientY-origin[1])>3)return;
    const point=sourcePixel(pic.getBoundingClientRect(),pic.naturalWidth,pic.naturalHeight,turns,event.clientX,event.clientY);
    if (!point) return;
    const [x,y]=point;
    const version=generation,seq=++sampleID;
    const {exposure,...part}=view;
    feedback.textContent=t('quickinput.image.processing');
    try {
      const {media}=await call('image_read',{conversation_id:conv,transfer:{
        ...part,id:images[index].id,variant:'pixel',x,y,
      }});
      if(version===generation&&seq===sampleID) {
        const precise=media.sample_format==='float'||media.sample_format==='unorm16'||media.image.hdr;
        const label=media.sample_format==='unorm16'?'RGBA [0–1]':'RGBA';
        feedback.textContent='('+x+', '+y+') · '+label+'  '+
          media.rgba.map(v=>precise?Number(v.toPrecision(6)):Math.round(v*255)).join('   ');
      }
    } catch {if(version===generation&&seq===sampleID)feedback.textContent=t('err.chatimage.missing');}
  };
  pic.onpointerdown=event=>{
    origin=[event.clientX,event.clientY];
    event.preventDefault();
    drag=[event.clientX-x,event.clientY-y];
    pic.setPointerCapture(event.pointerId);
  };
  pic.onpointermove=event=>{
    if (!drag) return;
    x=event.clientX-drag[0];
    y=event.clientY-drag[1];
    if (x || y) autoFit=false;
    draw();
  };
  pic.onlostpointercapture=()=>{drag=null;};
  return {
    open(conversation,gallery,image){
      conv=conversation;images=gallery.slice();
      prevButton.hidden = nextButton.hidden = images.length < 2;
      dialog.showModal();
      // showModal makes everything outside the dialog inert, including the window edges.
      dialog.append(grips);
      resize.observe(surface);
      void display(images.indexOf(image));
    },close,
  };
}
