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
  function fit(native=false) {
    x=y=0;
    scale = native ? 1 : Math.min(1,surface.clientWidth/pic.naturalWidth,surface.clientHeight/pic.naturalHeight);
    draw();
  }
  function reset() {
    generation++;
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
    reset();
    dialog.close();
    images=[];
  }
  async function display(i,change=false) {
    reset();
    const version = generation;
    index = (i+images.length)%images.length;
    const image = images[index];
    if (!change) {channel.value='rgba';view={};}
    configure(image);
    function describe(meta) {
      if (meta!==image) {
        Object.assign(image,meta);
        configure(image);
      }
      caption.textContent = describeImage(image)+' · '+(index+1)+' / '+images.length;
      caption.title=caption.textContent;
    }
    describe(image);
    pic.alt = t('quickinput.image.processing');
    zoom.textContent = '';
    try {
      const blob = await read(call,conv,image.id,'preview',()=>version===generation,
        {...view,channel:channel.value},meta=>{if(version===generation)describe(meta);});
      if (!blob || version!==generation) return;
      current=blob;
      attachView.disabled=false;
      copy.disabled=false;
      feedback.textContent=t('quickinput.image.pixel');
      save.disabled=false;
      url = URL.createObjectURL(blob);
      pic.onload = ()=>{if(version===generation) fit();};
      pic.src = url;
      pic.alt = image.name;
    } catch(error) {if (version===generation) {pic.alt=t('err.chatimage.missing');report(error);}}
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
    if (!current) return;
    const name=images[index].name.replace(/\.[^.]+$/,'').slice(0,28)+'-'+channel.value+'.png';
    const file=new File([current],name,{type:'image/png'});
    close();
    void attach(file);
  };
  copy.onclick=()=>exportImage(copy);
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
  document.getElementById('image-prev').onclick=()=>move(-1);
  document.getElementById('image-next').onclick=()=>move(1);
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
    if(!current || !origin || Math.hypot(event.clientX-origin[0],event.clientY-origin[1])>3)return;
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
      if(version===generation&&seq===sampleID)feedback.textContent='('+x+', '+y+') · RGBA  '+
        media.rgba.map(v=>media.image.hdr?Number(v.toPrecision(6)):Math.round(v*255)).join('   ');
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
      dialog.showModal();
      void display(images.indexOf(image));
    },close,
  };
}
