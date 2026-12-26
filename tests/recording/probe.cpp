#include "batch.h"

void synthetic(Device& d) {
    Movie movie;
    Convert convert(d, 1920, 1080);
    movie.open(d, 1920, 1080, 60, true);
    auto start = clock_type::now();
    for (int i = 0; i < 120; i++) {
        if (i == 60) std::this_thread::sleep_for(400ms);
        std::this_thread::sleep_until(start + std::chrono::nanoseconds(ticks(i,60)*100) + (i >= 60 ? 400ms : 0ms));
        movie.frame(i,[&](auto t, UINT slice){convert.paint(t,slice,nullptr,i);});
        movie.tone(i);
    }
    printf("pattern frames=120 pause_ms=400 wall_ms=%.2f\n",ms(start));
    movie.finish();
}

void memoryCheck(Device& d, int w, int fps) {
    printf("check width=%d fps=%d\n",w,fps);
    Movie memory;
    Convert large(d,w,w*9/16);
    memory.open(d,w,w*9/16,fps,false);
    auto fake=d.surface(3840,2160,DXGI_FORMAT_R16G16B16A16_FLOAT,D3D11_BIND_SHADER_RESOURCE|D3D11_BIND_RENDER_TARGET);
    com_ptr<ID3D11RenderTargetView> view;
    HR(d.gpu->CreateRenderTargetView(fake.get(),nullptr,view.put()));
    for (int i=0;i<60;i++) {
        float color[]={i/10.f,2.f,.3f,1.f};
        d.ctx->ClearRenderTargetView(view.get(),color);
        memory.frame(i,[&](auto t,UINT slice){large.paint(t,slice,fake.get(),i);});
    }
    memory.finish();
    memory.checkPatch(48,48);
}

int wmain(int argc, wchar_t** argv) {
    if (argc != 2) return 2;
    const bool audio=wcscmp(argv[1],L"--desktop-audio")==0;
    const bool live=audio || wcscmp(argv[1],L"--desktop")==0;
    if (!live && wcscmp(argv[1],L"--synthetic")) return 2;
    setvbuf(stdout,nullptr,_IONBF,0);
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    winrt::init_apartment(winrt::apartment_type::multi_threaded);
    auto timer=timeBeginPeriod(1);
    int rc=0;
    try {
        HR(MFStartup(MF_VERSION));
        Device d;
        d.init();
        if (live) desktop(d,audio);
        else {
            synthetic(d);
            for (int w:{1920,3840}) for (int fps:{30,60,120}) {
                try { memoryCheck(d,w,fps); }
                catch(const winrt::hresult_error& e) { error("memory",e); rc=1; }
            }
        }
    } catch (const winrt::hresult_error& e) { error("probe",e); rc=1; }
    MFShutdown();
    if (timer==TIMERR_NOERROR) timeEndPeriod(1);
    winrt::uninit_apartment();
    return rc;
}
