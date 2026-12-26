#pragma once
#include "source.h"

// A small no-activate, click-through signal. The moving stripe keeps a quiet desktop presenting.
// The magenta patch occludes a known green patch, so black rectangles cannot pass the test.
struct Marker {
    static constexpr int left=64, top=64, cx=left+16, cy=top+16;
    std::atomic<int> state{};
    std::atomic<unsigned> draws{};
    std::atomic<bool> exclude{};
    std::jthread worker;
    static LRESULT CALLBACK proc(HWND hwnd, UINT msg, WPARAM w, LPARAM l) {
        if (msg==WM_NCHITTEST) return HTTRANSPARENT;
        if (msg==WM_MOUSEACTIVATE) return MA_NOACTIVATE;
        return DefWindowProcW(hwnd,msg,w,l);
    }
    static HWND window(int x,int y,int w,int h) {
        auto hwnd=CreateWindowExW(WS_EX_TOPMOST|WS_EX_NOACTIVATE|WS_EX_TOOLWINDOW|WS_EX_TRANSPARENT|WS_EX_LAYERED,
            L"AsterhandBenchPatch",L"",WS_POPUP,x,y,w,h,nullptr,nullptr,GetModuleHandleW(nullptr),nullptr);
        if (!hwnd) return nullptr;
        SetLayeredWindowAttributes(hwnd,0,255,LWA_ALPHA);
        ShowWindow(hwnd,SW_SHOWNOACTIVATE);
        return hwnd;
    }
    static void paint(HWND hwnd,COLORREF color,int offset) {
        RECT r{};
        GetClientRect(hwnd,&r);
        auto dc=GetDC(hwnd);
        SetDCBrushColor(dc,color);
        FillRect(dc,&r,static_cast<HBRUSH>(GetStockObject(DC_BRUSH)));
        if (offset>=0) {
            r.left=38+offset%76;
            r.right=r.left+6;
            SetDCBrushColor(dc,RGB(22,136,106));
            FillRect(dc,&r,static_cast<HBRUSH>(GetStockObject(DC_BRUSH)));
        }
        ReleaseDC(hwnd,dc);
    }

    void run(std::stop_token stop) {
        WNDCLASSW wc{};
        wc.lpfnWndProc=proc;
        wc.hInstance=GetModuleHandleW(nullptr);
        wc.lpszClassName=L"AsterhandBenchPatch";
        RegisterClassW(&wc);
        auto base=window(left,top,120,32);
        auto bar=window(left+4,top+4,24,24);
        if (!base || !bar) { state=-1; return; }
        bool enabled=false;
        while (!stop.stop_requested()) {
            MSG msg{};
            while (PeekMessageW(&msg,nullptr,0,0,PM_REMOVE)) DispatchMessageW(&msg);
            if (exclude!=enabled) {
                enabled=exclude.load();
                state=SetWindowDisplayAffinity(bar,enabled ? WDA_EXCLUDEFROMCAPTURE : WDA_NONE)
                    ? (enabled ? 2 : 1) : -2;
            }
            paint(base,RGB(30,165,126),int(draws.load()));
            paint(bar,RGB(217,40,156),-1);
            draws++;
            if (!state) state=1;
            if (FAILED(DwmFlush())) std::this_thread::sleep_for(5ms);
        }
        DestroyWindow(bar);
        DestroyWindow(base);
    }
    Marker() : worker([this](std::stop_token token){run(token);}) {
        for (int i=0;i<100 && !state;i++) std::this_thread::sleep_for(5ms);
    }
    static bool green(const std::vector<float>& p) { return p[1]>.12f && p[1]>p[0]*2 && p[1]>p[2]; }
    static bool pink(const std::vector<float>& p) { return p[0]>.25f && p[0]>p[1]*2 && p[2]>p[1]; }
    void verify(Source& s) {
        exclude=false;
        s.settle(200);
        auto before=s.sample(cx,cy,1);
        exclude=true;
        s.settle(200);
        auto after=s.sample(cx,cy,1);
        printf("control source=%s affinity=%d before_pink=%d after_green=%d fp16=%d\n",s.name(),
               state.load()==2,pink(before),green(after),s.format==DXGI_FORMAT_R16G16B16A16_FLOAT);
    }
};

// Paired on/off/on readings do not move the pointer. Mark changing backgrounds as inconclusive.
inline void cursorCheck(Source& s) {
    if (!s.wgc) {
        printf("cursor source=DXGI separate=%d shape_bytes=%u\n",s.separateCursor,s.shapeBytes);
        return;
    }
    CURSORINFO info{sizeof info};
    if (!GetCursorInfo(&info) || !(info.flags&CURSOR_SHOWING)) {
        printf("cursor source=WGC hidden=1\n");
        return;
    }
    UINT x=UINT(std::clamp(int(info.ptScreenPos.x)-16,0,s.dev.width-64));
    UINT y=UINT(std::clamp(int(info.ptScreenPos.y)-16,0,s.dev.height-64));
    auto a=s.sample(x,y,64);
    s.session.IsCursorCaptureEnabled(false);
    s.settle(125);
    auto b=s.sample(x,y,64);
    s.session.IsCursorCaptureEnabled(true);
    s.settle(125);
    auto c=s.sample(x,y,64);
    POINT point{};
    bool still=GetCursorPos(&point) && point.x==info.ptScreenPos.x && point.y==info.ptScreenPos.y;
    int diff=0, unstable=0;
    for (size_t i=0;i<a.size();i+=3) {
        if (std::abs(a[i]-c[i])>.08f) unstable++;
        else if (std::abs(a[i]-b[i])>.15f) diff++;
    }
    printf("cursor source=WGC stationary=%d toggle_pixels=%d unstable_pixels=%d\n",still,diff,unstable);
}
