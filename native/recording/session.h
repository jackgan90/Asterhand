#pragma once
#include "source.h"
#include "audio.h"
#include "gif.h"

struct Options {
    int x{}, y{}, w{}, h{}, fps{}, cursor{};
    bool gif{};
    std::wstring system = L"0", mic = L"0", path;
    bool audio() const { return system != L"0" || mic != L"0"; }
    bool sizeValid() const {
        return w >= 64 && h >= 64 && w <= 4096 && h <= 4096 && w * h <= 3840 * 2160 && w % 2 == 0 &&
               h % 2 == 0;
    }
    bool valid() const {
        if (!sizeValid() || cursor < 0 || cursor > 2 || system.empty() || mic.empty() ||
            system.size() > 1024 || mic.size() > 1024)
            return false;
        return gif ? (!audio() && (fps == 10 || fps == 15 || fps == 20 || fps == 30))
                   : (fps == 30 || fps == 60 || fps == 120);
    }
};

struct Desktop {
    std::unique_ptr<Source> source;
    int left{}, top{};
    int64_t nextCheck = 0;
    std::wstring system, mic;
    // A stationary desktop can legitimately stop producing frames. Use the
    // capture item's Closed event plus desktop, monitor and device checks to
    // distinguish it from a lost session, including a secure desktop switch.
    void validateDesktop(Device &d) {
        BOOL receivingInput = FALSE;
        if (!GetUserObjectInformationW(GetThreadDesktop(GetCurrentThreadId()), UOI_IO, &receivingInput,
                                       sizeof receivingInput, nullptr) ||
            !receivingInput)
            check(E_ACCESSDENIED, "inactive desktop");
        HR(d.gpu->GetDeviceRemovedReason());
        DXGI_OUTPUT_DESC1 desc{};
        HR(d.output->GetDesc1(&desc));
        if (!desc.AttachedToDesktop || desc.Monitor != d.screen.Monitor ||
            desc.Rotation != d.screen.Rotation || desc.ColorSpace != d.screen.ColorSpace ||
            !EqualRect(&desc.DesktopCoordinates, &d.screen.DesktopCoordinates))
            check(E_FAIL, "display changed");
        nextCheck = qpcNow() + 2500000;
    }
    void init(Device &d, const Options &o, const char *&stage) {
        stage = "region";
        HMONITOR monitor = MonitorFromPoint({o.x, o.y}, MONITOR_DEFAULTTONULL);
        if (!monitor)
            check(E_INVALIDARG, "screen");
        stage = "device";
        d.init(monitor);
        stage = "region";
        RECT b = d.screen.DesktopCoordinates;
        if (o.x < b.left || o.y < b.top || int64_t(o.x) + o.w > b.right || int64_t(o.y) + o.h > b.bottom)
            check(E_INVALIDARG, "region");
        left = o.x - b.left;
        top = o.y - b.top;
        system = o.system;
        mic = o.mic;
    }
    void start(Device &d, const Options &o, Mixer &mixer, int64_t first, const char *&stage) {
        stage = "capture";
        validateDesktop(d);
        source = std::make_unique<Source>(d, true, o.cursor > 0);
        source->settle(20);
        stage = "audio";
        if (o.audio())
            mixer.open(system, mic, first);
    }
    ID3D11Texture2D *frame(Device &d, const Options &o, Convert &convert, int64_t) {
        MONITORINFO info{sizeof info};
        if (!GetMonitorInfoW(d.screen.Monitor, &info) ||
            !EqualRect(&info.rcMonitor, &d.screen.DesktopCoordinates))
            check(E_FAIL, "display changed");
        if (qpcNow() >= nextCheck)
            validateDesktop(d);
        source->get();
        if (o.cursor == 2) {
            CURSORINFO cursor{sizeof cursor};
            convert.cursor = {-1000, -1000};
            if (GetCursorInfo(&cursor) && (cursor.flags & CURSOR_SHOWING)) {
                POINT p = cursor.ptScreenPos;
                if (p.x >= o.x && p.y >= o.y && p.x < o.x + o.w && p.y < o.y + o.h)
                    convert.cursor = {p.x - o.x, p.y - o.y};
            }
        }
        return source->last.get();
    }
    void poll(Mixer &mixer, int64_t epoch) { mixer.poll(epoch); }
    void stop() { source.reset(); }
};

// The only live inputs are held in an active span. End the span before flushing
// the encoder and clear the old shader resource before any resumed capture.
template <class Input> struct Session {
    const Options &o;
    const char *&stage;
    Device dev;
    Input input;
    std::unique_ptr<Convert> convert;
    MP4 movie;
    Gif gif;
    Mixer mixer;
    int64_t epoch{}, first{}, count{};
    bool active = false;
    explicit Session(const Options &options, const char *&current) : o(options), stage(current) {}
    void open(IMFByteStream *stream) {
        input.init(dev, o, stage);
        stage = "encoder";
        convert = std::make_unique<Convert>(dev, o.w, o.h);
        if (o.gif)
            gif.open(dev, o.w, o.h, o.fps, stream);
        else
            movie.open(dev, o.w, o.h, o.fps, stream, o.audio());
    }
    int64_t samples() const { return count * Mixer::rate / o.fps; }
    int64_t milliseconds() const { return count * 1000 / o.fps; }
    int64_t due() const { return epoch + ticks(count - first, o.fps); }
    void start() {
        if (active)
            return;
        input.start(dev, o, mixer, samples(), stage);
        epoch = qpcNow();
        active = true;
        first = count;
        advance();
    }
    void advance() {
        if (!active)
            return;
        if (o.audio()) {
            stage = "audio";
            input.poll(mixer, epoch);
        }
        int64_t now = qpcNow();
        if (now < due())
            return;
        stage = "encoder";
        if (now - due() > 20000000)
            check(E_FAIL, "encoder backlog");
        stage = "capture";
        auto texture = input.frame(dev, o, *convert, count);
        stage = "encoder";
        if (o.gif) {
            convert->paint(gif.target.get(), 0, texture, int(count), input.left, input.top, gif.w, gif.h);
            stage = "write";
            gif.write(dev, count);
        } else {
            movie.frame(count, [&](auto dest, UINT slice) {
                convert->paint(dest, slice, texture, int(count), input.left, input.top);
            });
        }
        ++count;
        if (o.audio()) {
            stage = "write";
            // The two audio endpoints deliver packets slightly later than the
            // video. Keep 80 ms available for realignment before committing AAC.
            mixer.write(movie, samples() - Mixer::rate * 80 / 1000);
        }
    }
    void pause() {
        if (!active)
            return;
        if (o.audio()) {
            stage = "audio";
            input.poll(mixer, epoch);
            if (mixer.system && mixer.system->client)
                mixer.system->client->Stop();
            if (mixer.mic && mixer.mic->client)
                mixer.mic->client->Stop();
        }
        input.stop();
        convert->view = nullptr;
        convert->bound = nullptr;
        if (o.audio()) {
            stage = "write";
            mixer.write(movie, samples());
            mixer = Mixer{};
        }
        active = false;
    }
    void finish() {
        pause();
        stage = "write";
        if (o.gif)
            gif.finish();
        else
            movie.finish(count);
    }
};
