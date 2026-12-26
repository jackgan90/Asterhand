// The default mode never opens an audio device, creates a window or captures a display.
import {spawn,execFileSync} from 'node:child_process';
import {createInterface} from 'node:readline';
import {once} from 'node:events';
import {fileURLToPath} from 'node:url';
import {mkdtempSync,writeFileSync} from 'node:fs';
import {join} from 'node:path';
import assert from 'node:assert/strict';
import {verify} from './verify.mjs';

const mode=process.argv[2] ?? '--synthetic';
if (process.argv.length>3 || !['--synthetic','--desktop','--desktop-audio'].includes(mode)) throw Error('Unexpected option');
const live=mode!=='--synthetic';
const root=fileURLToPath(new URL('../../out/recording/',import.meta.url));
const cwd=mkdtempSync(join(root,live?'desktop-':'pattern-'));
const opts={cwd,windowsHide:true,timeout:90000};
console.log(cwd);
const rows=[], gpu=[];
const log=()=>writeFileSync(join(cwd,'results.json'),JSON.stringify({mode,rows,gpu},null,2)+'\n');
const monitor=live && spawn('nvidia-smi.exe',['--query-gpu=index,utilization.gpu,utilization.encoder,memory.used',
    '--format=csv,noheader,nounits','-lms','500'],{cwd,windowsHide:true,timeout:95000});
if (monitor) {
    monitor.on('error',()=>console.warn('nvidia-smi unavailable'));
    createInterface({input:monitor.stdout}).on('line',line=>{
        const [index,usage,encoder,memoryMiB]=line.split(',').map(Number);
        gpu.push({at:Date.now(),index,usage,encoder,memoryMiB});
    });
}
try {
    const proc=spawn(join(root,'probe.exe'),[mode],{...opts,stdio:['ignore','pipe','inherit']});
    const complete=once(proc,'close');
    const reader=createInterface({input:proc.stdout});
    reader.on('line',line=>{
        const data={at:Date.now(),kind:line.split(' ')[0]};
        for(const [,key,value] of line.matchAll(/(\w+)=("[^"]*"|\S+)/g)) {
            data[key]=Number.isFinite(Number(value))?Number(value):value.replaceAll('"','');
        }
        if (data.kind==='error') data.detail=line;
        rows.push(data);
        console.log(line);
    });
    const [code]=await complete;
    assert.equal(code,0,'native probe failed or timed out');
} finally {
    if (monitor && monitor.exitCode===null) monitor.kill();
    log();
}

function verifyPattern() {
    const run=(exe,args)=>execFileSync(exe,args,{...opts,maxBuffer:16*1024*1024});
    const ff=(args)=>run('ffmpeg.exe',['-nostdin','-v','error','-i','pattern.mp4',...args]);
    const info=file=>JSON.parse(run('ffprobe.exe',['-v','error','-show_streams','-of','json',file])).streams;
    const streams=info('pattern.mp4');
    const video=streams.find(s=>s.codec_name==='h264'),audio=streams.find(s=>s.codec_name==='aac');
    assert.equal(video.nb_frames,'120');
    assert.equal(video.width,1920);
    assert.equal(video.height,1080);
    assert.equal(audio.sample_rate,'48000');
    assert(Math.abs(video.duration-2)<.001 && Math.abs(audio.duration-2)<.03);
    const image=ff(['-an','-vf','crop=640:128:0:0','-pix_fmt','gray','-f','rawvideo','pipe:1']);
    const sound=ff(['-vn','-ac','1','-ar','48000','-f','s16le','pipe:1']);
    const levels=[192,320,448,576].map(x=>image[32*640+x]);
    assert(levels.every((v,i)=>!i || v>levels[i-1]+1),'lost HDR highlights');
    const offsets=[];
    for(const second of [0,1]) {
        const frame=Array.from({length:60},(_,i)=>i+second*60).find(i=>image[i*640*128+16*640+16]>200);
        assert.equal(frame,second*60+15);
        let i=second*48000;
        while(i<sound.length/2 && Math.abs(sound.readInt16LE(i*2))<500) i++;
        const offset=1000*(Number(audio.start_time)+i/48000-Number(video.start_time)-frame/60);
        assert(Math.abs(offset)<20,'audio/visual marker drift');
        offsets.push(offset);
    }
    ff(['-filter_complex','fps=15,scale=640:-2,split[x][y];[x]palettegen[p];[y][p]paletteuse','-an','pattern.gif']);
    const gif=info('pattern.gif')[0];
    assert.equal(gif.nb_frames,'30');
    assert(Math.abs(gif.duration-2)<.02);
    const result={kind:'pattern_validation',levels,offsets_ms:offsets,video_s:video.duration,audio_s:audio.duration,
        gif_frames:gif.nb_frames,ffmpeg:run('ffmpeg.exe',['-version']).toString().split('\n')[0].trim()};
    console.log(result);
    rows.push(result);
    log();
}
if (!live) verifyPattern();
verify({mode,rows,gpu});
