import {t} from './i18n.mjs';

export function imageViewer(call,read,report,signal) {
  const dialog = document.getElementById('image-viewer');
  const surface = document.getElementById('image-stage');
  const pic = document.getElementById('image-full');
  const caption = document.getElementById('image-caption');
  const zoom = document.getElementById('image-zoom');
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
  async function display(i) {
    reset();
    const version = generation;
    index = (i+images.length)%images.length;
    const image = images[index];
    caption.textContent = image.name+' · '+image.width+' × '+image.height+' · '+(index+1)+' / '+images.length;
    pic.alt = t('quickinput.image.processing');
    zoom.textContent = '';
    try {
      const blob = await read(call,conv,image.id,'preview',()=>version===generation);
      if (!blob || version!==generation) return;
      url = URL.createObjectURL(blob);
      pic.onload = ()=>{if(version===generation) fit();};
      pic.src = url;
      pic.alt = image.name;
    } catch(error) {if (version===generation) {pic.alt=t('err.chatimage.missing');report(error);}}
  }
  const move = n=>{if (images.length>1) void display(index+n);};
  dialog.addEventListener('keydown',event=>{
    if (event.key==='Escape') {event.preventDefault();event.stopPropagation();close();}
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
  pic.onpointerdown=event=>{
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
