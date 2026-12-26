#pragma once
#include "marker.h"
#include "audio.h"
#include "convert.h"
#include "media.h"

struct Load {
    FILETIME idle{},kernel{},user{},processKernel{},processUser{};
    Load() {
        FILETIME a,b;
        GetSystemTimes(&idle,&kernel,&user);
        GetProcessTimes(GetCurrentProcess(),&a,&b,&processKernel,&processUser);
    }
    static double value(FILETIME t) {return t.dwHighDateTime*4294967296.+t.dwLowDateTime;}
    void report() const {
        Load now;
        double total=std::max(1.,value(now.kernel)+value(now.user)-value(kernel)-value(user));
        double busy=total-value(now.idle)+value(idle);
        double own=value(now.processKernel)+value(now.processUser)-value(processKernel)-value(processUser);
        PROCESS_MEMORY_COUNTERS memory{};
        GetProcessMemoryInfo(GetCurrentProcess(),&memory,sizeof memory);
        printf("load cpu_pct=%.2f process_pct=%.2f working_MiB=%.1f\n",
               100*busy/total,100*own/total,double(memory.WorkingSetSize)/(1<<20));
    }
};

inline void clockedCase(Source& s,Marker& signal,int w,int rate) {
    const int h=w*9/16, x=(w<s.dev.width-32 ? 32 : 0), y=(h<s.dev.height-32 ? 32 : 0);
    printf("case source=%s width=%d height=%d rate=%d\n",s.name(),w,h,rate);
    if (w>s.dev.width || h>s.dev.height) { printf("skip reason=display_size\n"); return; }
    Convert convert(s.dev,w,h);
    Movie movie;
    movie.open(s.dev,w,h,rate,false);
    s.settle(60);
    const int frames=rate*2;
    int fresh=0, late=0, longest=0, reused=0, retries=0;
    auto draws=signal.draws.load();
    std::vector<double> delays;
    Load background;
    auto start=clock_type::now();
    for (int i=0;i<frames;i++) {
        auto due=start+std::chrono::nanoseconds(ticks(i,rate)*100);
        std::this_thread::sleep_until(due);
        if (ms(start)>5000) check(E_ABORT,"overload");
        bool changed=s.get();
        // Allow a slightly late producer to catch up within this slot. A genuinely
        // static desktop still needs a valid sample with the next presentation time.
        while (!changed && ms(due)<3.0) {
            ++retries;
            std::this_thread::sleep_for(1ms);
            changed=s.get();
        }
        if (changed) {fresh++; reused=0;}
        else longest=std::max(longest,++reused);
        movie.frame(i,[&](auto t, UINT slice){ convert.paint(t,slice,s.last.get(),i,x,y); });
        auto delay=ms(due);
        delays.push_back(delay);
        if (delay>1000./rate) late++;
    }
    std::this_thread::sleep_until(start+2s);
    double elapsed=ms(start);
    background.report();
    std::sort(delays.begin(),delays.end());
    printf("timing elapsed_ms=%.2f fresh=%d repeat=%d max_repeat=%d fresh_fps=%.2f late=%d "
           "p95_submit_ms=%.3f max_submit_ms=%.3f marker_hz=%.2f polls=%d\n",
           elapsed,fresh,frames-fresh,longest,1000*fresh/elapsed,late,delays[(frames*95-1)/100],
           delays.back(),1000*(signal.draws.load()-draws)/elapsed,retries);
    movie.finish();
    movie.checkPatch(Marker::cx-x,Marker::cy-y);
}

inline void desktop(Device& d, bool audio) {
    if (d.width<640 || d.height<480 || d.screen.Rotation!=DXGI_MODE_ROTATION_IDENTITY)
        check(E_INVALIDARG,"primary display must be landscape");
    {
        Marker signal;
        if (signal.state!=1) check(E_FAIL,"no marker window");
        for (bool wgc:{true,false}) {
            try {
                Source source(d,wgc);
                signal.verify(source);
                cursorCheck(source);
                for (int w:{1920,3840}) for (int fps:{30,60,120}) {
                    try { clockedCase(source,signal,w,fps); }
                    catch (const winrt::hresult_error& e) { error("case",e); }
                }
            } catch (const winrt::hresult_error& e) { error(wgc ? "WGC" : "DXGI",e); }
        }
    }
    if (audio) {
        AudioProbe("loopback").run(true);
        AudioProbe("mic").run(false);
    }
}
