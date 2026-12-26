#ifndef ASTERHAND_RECORDING_TEST
#error "engine-live.cpp must be compiled with /DASTERHAND_RECORDING_TEST"
#endif
#include "../../native/recording/session.h"
#include <winrt/Windows.Storage.Streams.h>

// Explicit developer test only. No path argument or output-file support.
// Exercise the same active/pause/resume boundaries as the desktop controller.
void runMemory(const Options &o, const char *&stage) {
    winrt::Windows::Storage::Streams::InMemoryRandomAccessStream ram;
    com_ptr<IMFByteStream> stream;
    HR(MFCreateMFByteStreamOnStreamEx(winrt::get_unknown(ram), stream.put()));
    Session<Desktop> s(o, stage);
    s.open(stream.get());
    for (int n = 1; n <= 2; n++) {
        s.start();
        while (s.count < n * o.fps) {
            s.advance();
            std::this_thread::sleep_for(2ms);
        }
        if (o.audio()) {
            if (!s.mixer.system->track.seen || !s.mixer.mic->track.seen)
                check(E_FAIL, "missing packets");
            printf("audio system=%d mic=%d\n", s.mixer.system->track.format.rate,
                   s.mixer.mic->track.format.rate);
        }
        s.pause();
        if (n == 1)
            std::this_thread::sleep_for(200ms);
    }
    s.finish();
    if (!ram.Size() || s.milliseconds() != 2000)
        check(E_FAIL, "duration");
    printf("memory format=%s fps=%d frames=%lld ms=%lld bytes=%llu\n", o.gif ? "gif" : "mp4", o.fps, s.count,
           s.milliseconds(), ram.Size());
}

int wmain(int argc, wchar_t **argv) {
    if (argc != 2 ||
        (std::wstring_view(argv[1]) != L"--desktop" && std::wstring_view(argv[1]) != L"--desktop-audio"))
        return 2;
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    auto timer = timeBeginPeriod(1);
    winrt::init_apartment(winrt::apartment_type::multi_threaded);
    const char *stage = "startup";
    int rc = 0;
    try {
        HR(MFStartup(MF_VERSION));
        Options o;
        o.x = 8;
        o.y = 8;
        o.w = 640;
        o.h = 360;
        o.fps = 60;
        o.cursor = 2;
        if (std::wstring_view(argv[1]) == L"--desktop-audio")
            o.system = o.mic = L"1";
        runMemory(o, stage);
        o.gif = true;
        o.fps = 15;
        o.cursor = 0;
        o.system = o.mic = L"0";
        runMemory(o, stage);
    } catch (const winrt::hresult_error &e) {
        error(stage, e);
        rc = 1;
    }
    MFShutdown();
    winrt::uninit_apartment();
    if (timer == TIMERR_NOERROR)
        timeEndPeriod(1);
    return rc;
}
