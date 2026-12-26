// Synthetic-only controller test. No user desktop, playback or microphone.
import {strict as assert} from 'node:assert';
import {execFileSync, spawn} from 'node:child_process';
import {existsSync, mkdtempSync, writeFileSync, readFileSync} from 'node:fs';
import {createInterface} from 'node:readline';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {once} from 'node:events';

const dir = fileURLToPath(new URL('../../out/recording-engine/',import.meta.url));
const cwd = mkdtempSync(join(dir, 'synthetic-'));
const exe = join(dir, 'engine-synthetic.exe');
const opts = {cwd,windowsHide:true,timeout:20000};
console.log(cwd);
execFileSync(exe,['--test-clock'],opts);
execFileSync(exe,['--test-layouts'],opts);

async function record(name, fps, action, audio=false, width=640, height=360, cursor=1) {
  const file=join(cwd,name);
  const system=audio==='mix'||audio==='system';
  const mic=audio==='mix'||audio==='mic';
  const args=['--record','0','0',String(width),String(height),String(fps),
    name.endsWith('gif')?'gif':'mp4',String(cursor),system?'1':'0',mic?'1':'0',file];
  const proc=spawn(exe,args,{...opts,stdio:['pipe','pipe','inherit']});
  const closed=once(proc,'close');
  const events=[];
  const reader=createInterface({input:proc.stdout});
  const send=line=>{if(proc.exitCode===null) proc.stdin.write(line+'\n');};
  reader.on('line',line=>{
    events.push(line);
    if(line==='ready') {
      if(action==='eof') proc.stdin.end();
      else if(action==='cancel') send('cancel');
      else if(action==='pause') setTimeout(()=>send('pause'),360);
      else setTimeout(()=>send('stop'),400);
    }
    if(line==='paused') setTimeout(()=>send('resume'),300);
    if(line==='resumed') setTimeout(()=>send('stop'),380);
  });
  const [code]=await closed;
  console.log(name,code,events);
  if(action==='invalid'||action==='exists'){
    assert.equal(code,1);
    assert.deepEqual(events,[action==='invalid'?'error invalid':'error write']);
    return;
  }
  assert.equal(events[0],'ready');
  if(action==='eof'||action==='cancel'){
    assert.equal(code,2);
    assert.equal(existsSync(file),false);
    return;
  }
  assert.equal(code,0);
  assert.equal(events.at(-1),'done');
  if(action==='pause'){
    assert(events.includes('paused') && events.indexOf('paused')<events.indexOf('resumed'));
  }
  const elapsed=events.filter(s=>s.startsWith('time ')).map(s=>Number(s.substring(5)));
  assert.deepEqual(elapsed,[...elapsed].sort((a,b)=>a-b));
  const duration=elapsed.at(-1)/1000;
  const streams=JSON.parse(execFileSync('ffprobe.exe',['-v','error','-of','json','-show_streams',file],opts)).streams;
  const video=streams.find(s=>s.codec_type==='video');
  assert.equal(video.codec_name,name.endsWith('gif')?'gif':'h264');
  assert.equal(video.width,Math.min(1280,width));
  assert.equal(video.height,width<=1280?height:Math.round(height*1280/width));
  assert(Math.abs(Number(video.duration)-duration)<.012);
  assert.equal(Number(video.nb_frames),Math.round(duration*fps));
  assert.equal(streams.length,audio?2:1);
  const gif=video.codec_name==='gif';
  if(!gif) assert.equal(video.avg_frame_rate,fps+'/1');
  const pts=JSON.parse(execFileSync('ffprobe.exe',['-v','error','-of','json','-select_streams','v:0',
    '-show_entries','packet=pts_time',file],opts)).packets.map(p=>Number(p.pts_time)).sort((a,b)=>a-b);
  assert.equal(pts.length,Number(video.nb_frames));
  // GIF delays have centisecond precision. Check cumulative timing at every frame.
  assert(pts.every((t,i)=>Math.abs(t-(gif?Math.round(i*100/fps)/100:i/fps))<.001));
  execFileSync('ffmpeg.exe',['-nostdin','-v','error','-xerror','-i',file,'-f','null','-'],opts);
  if(cursor===2){
    const pixels=execFileSync('ffmpeg.exe',['-nostdin','-v','error','-i',file,
      '-vf','crop=64:64:0:0','-frames:v','3','-pix_fmt','rgb24','-f','rawvideo','pipe:1'],opts);
    const center=Math.floor(48*video.width/width);
    for(let frame=0;frame<3;frame++){
      const offset=frame*64*64*3;
      const p=offset+3*(center*64+center);
      assert(pixels[p]>60 && pixels[p+1]>45 && pixels[p+2]<60,'missing cursor highlight');
      assert(pixels[offset]<20 && pixels[offset+1]<20 && pixels[offset+2]<20,'outside cursor highlight');
    }
  }
  if(audio){
    const sound=streams.find(s=>s.codec_type==='audio');
    assert.equal(sound.codec_name,'aac');
    assert(Math.abs(Number(sound.duration)-duration)<.03);
    const raw=execFileSync('ffmpeg.exe',['-v','error','-i',file,'-vn','-ar','48000','-ac','2','-f','s16le','pipe:1'],opts);
    assert(raw.length>=duration*48000*4-4);
    for(const start of [.1,duration-.21]){
      // System source carries 880 Hz on the left, mic produces 440 Hz in both channels.
      const amplitude=(frequency,channel)=>{
        let a=0,b=0;
        for(let i=0;i<4800;i++){
          const x=raw.readInt16LE((Math.floor(start*48000)+i)*4+channel*2);
          a+=x*Math.cos(2*Math.PI*i*frequency/48000);
          b+=x*Math.sin(2*Math.PI*i*frequency/48000);
        }
        return Math.hypot(a,b)/2400;
      };
      for(const channel of [0,1]){
        const level=amplitude(440,channel);
        assert(mic?level>4000:level<1500);
      }
      assert(system?amplitude(880,0)>6000:amplitude(880,0)<1500);
      assert(amplitude(880,1)<1500);
    }
  }
}
await record('混音.mp4',60,'pause','mix');
await record('system.mp4',30,'pause','system');
await record('mic.mp4',30,'pause','mic');
await record('animated.gif',15,'pause',false,1600,900,2);
for(const fps of [10,20,30]) await record('animation-'+fps+'.gif',fps,'stop');
await record('fast.mp4',120,'stop');
await record('small.mp4',120,'stop',false,64,64,2);
await record('crop.mp4',30,'stop',false,814,402);
await record('odd.mp4',30,'invalid',false,639);
await record('sound.gif',10,'invalid','mix');
await record('rate.mp4',25,'invalid');
await record('cancel.gif',30,'cancel');
await record('eof.mp4',30,'eof');
const existing=join(cwd,'existing.mp4');
writeFileSync(existing,'keep');
await record('existing.mp4',30,'exists');
assert.equal(readFileSync(existing,'utf8'),'keep');
console.log('Synthetic recording checks passed.');
