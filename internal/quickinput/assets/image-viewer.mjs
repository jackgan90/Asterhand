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

export function imageViewer(call,read,report,signal,attach) {
  const dialog = document.getElementById('image-viewer');
  const surface = document.getElementById('image-stage');
  const pic = document.getElementById('image-full');
  const caption = document.getElementById('image-caption');
  const zoom = document.getElementById('image-zoom');
  const channel = document.getElementById('image-channel');
  const feedback = document.getElementById('image-feedback');
  const copy = document.getElementById('image-copy');
  const save = document.getElementById('image-save');
  for (const c of ['rgba','rgb','r','g','b','a']) channel.add(new Option(c.toUpperCase(),c));
  const controls=document.getElementById('image-views');
  const attachView=document.getElementById('image-attach-view');
  let current,view={},sampleID=0;
  function configure(image) {
    controls.replaceChildren();
    const labels={mip:'MIP',face:t('quickinput.image.face'),layer:t('quickinput.image.layer'),
      slice:t('quickinput.image.slice'),exposure:t('quickinput.image.exposure')};
    for(const [field,options] of Object.entries(textureOptions(image,view.mip||0))) {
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
  let scale=1, x=0, y=0;
  function draw() {
    pic.style.transform = 'translate('+x+'px,'+y+'px) scale('+scale+')';
    zoom.textContent = Math.round(scale*100)+'%';
  }
  function fit(native=false,source=pic) {
    if (!source.naturalWidth) return;
    x=y=0;
    scale = native ? 1 : Math.min(1,surface.clientWidth/source.naturalWidth,surface.clientHeight/source.naturalHeight);
    draw();
  }
  function loading(active) {
    surface.setAttribute('aria-busy',String(active));
    for (const button of [attachView,copy]) {
      if (active) button.setAttribute('aria-disabled','true');
      else button.removeAttribute('aria-disabled');
    }
  }
  function reset() {
    zoom.textContent='';
    pic.alt='';
    feedback.textContent='';
    current=null;
    attachView.disabled=true;
    copy.disabled=true;
    save.disabled=true;
    if (url) URL.revokeObjectURL(url);
    url='';
    drag=null;
    pic.removeAttribute('src');
  }
  function close() {
    generation++;
    loading(false);
    reset();
    dialog.close();
    images=[];
  }
  async function display(i,change=false) {
    const version = ++generation;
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
      attachView.disabled=false;
      copy.disabled=false;
      save.disabled=false;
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
  async function exportImage(button) {
    const version=generation, image=images[index];
    button.disabled=true;
    feedback.textContent=t('quickinput.image.processing');
    try {
      if (button===copy) {
        await navigator.clipboard.write([new ClipboardItem({'image/png':current})]);
      } else {
        await saveOriginal(options=>window.showSaveFilePicker(options),image,
          ()=>read(call,conv,image.id,'original',()=>version===generation));
      }
      if(version===generation)feedback.textContent=t(button===copy?'quickinput.image.copied':'quickinput.image.saved');
    } catch (e) {
      if(version===generation)feedback.textContent=e.name==='AbortError'?'':t('quickinput.image.export_error');
    } finally {if(version===generation)button.disabled=false;}
  }
  attachView.onclick=()=>{
    if (!current || surface.ariaBusy==='true') return;
    const name=images[index].name.replace(/\.[^.]+$/,'').slice(0,28)+'-'+channel.value+'.png';
    const file=new File([current],name,{type:'image/png'});
    close();
    void attach(file);
  };
  copy.onclick=()=>{if (surface.ariaBusy!=='true') return exportImage(copy);};
  save.onclick=()=>exportImage(save);
  const move = n=>{if (images.length>1) void display(index+n);};
  dialog.addEventListener('keydown',event=>{
    if (event.key==='Escape') {event.preventDefault();event.stopPropagation();close();}
    if (event.target.closest('select,input')) return;
    if (event.key==='ArrowLeft') move(-1);
    if (event.key==='ArrowRight') move(1);
  },{signal});
  dialog.addEventListener('cancel',event=>{event.preventDefault();close();},{signal});
  document.getElementById('image-close').onclick=close;
  const prevButton = document.getElementById('image-prev');
  const nextButton = document.getElementById('image-next');
  prevButton.onclick=()=>move(-1);
  nextButton.onclick=()=>move(1);
  document.getElementById('image-fit').onclick=()=>fit();
  zoom.onclick=()=>fit(true);
  surface.onclick=event=>{if(event.target===surface)close();};
  pic.ondblclick=()=>fit(scale!==1);
  surface.onwheel=event=>{
    event.preventDefault();
    scale=Math.min(32,Math.max(.02,scale*(event.deltaY<0?1.2:1/1.2)));
    draw();
  };
  let origin;
  pic.onpointerup=async event=>{
    if(!current || surface.ariaBusy==='true' || !origin || Math.hypot(event.clientX-origin[0],event.clientY-origin[1])>3)return;
    const rect=pic.getBoundingClientRect();
    const x=Math.floor((event.clientX-rect.left)*pic.naturalWidth/rect.width);
    const y=Math.floor((event.clientY-rect.top)*pic.naturalHeight/rect.height);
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
  pic.onpointermove=event=>{if(drag){x=event.clientX-drag[0];y=event.clientY-drag[1];draw();}};
  pic.onlostpointercapture=()=>{drag=null;};
  return {
    open(conversation,gallery,image){
      conv=conversation;images=gallery.slice();
      prevButton.hidden = nextButton.hidden = images.length < 2;
      dialog.showModal();
      void display(images.indexOf(image));
    },close,
  };
}
