#pragma once
#include "session.h"
#include <cerrno>

inline int parseInt(const wchar_t *value) {
    if (!*value || std::wcslen(value) > 11 || (*value != L'-' && (*value < L'0' || *value > L'9')))
        check(E_INVALIDARG, "integer");
    wchar_t *end{};
    errno = 0;
    long result = std::wcstol(value, &end, 10);
    if (*end || end == value || errno == ERANGE)
        check(E_INVALIDARG, "integer");
    return int(result);
}

inline Options parseOptions(int argc, wchar_t **argv) {
    if (argc != 12 || std::wstring_view(argv[1]) != L"--record")
        check(E_INVALIDARG, "arguments");
    Options o;
    o.x = parseInt(argv[2]);
    o.y = parseInt(argv[3]);
    o.w = parseInt(argv[4]);
    o.h = parseInt(argv[5]);
    o.fps = parseInt(argv[6]);
    std::wstring_view format(argv[7]);
    if (format != L"mp4" && format != L"gif")
        check(E_INVALIDARG, "format");
    o.gif = format == L"gif";
    o.cursor = parseInt(argv[8]);
    o.system = argv[9];
    o.mic = argv[10];
    o.path = argv[11];
    auto &p = o.path;
    if (!o.valid() || p.size() < 8 || !iswalpha(p[0]) || p[1] != L':' || p[2] != L'\\' ||
        p.find_first_of(L":*?\"<>|", 2) != p.npos || !p.ends_with(o.gif ? L".gif" : L".mp4"))
        check(E_INVALIDARG, "options");
    return o;
}

// Accept control only through the host-owned pipes, never a console. EOF,
// malformed commands and a dead output reader all abandon the staging file.
struct Pipe {
    HANDLE input = GetStdHandle(STD_INPUT_HANDLE);
    std::string line;
    Pipe() {
        if (GetFileType(input) != FILE_TYPE_PIPE ||
            GetFileType(GetStdHandle(STD_OUTPUT_HANDLE)) != FILE_TYPE_PIPE)
            check(E_INVALIDARG, "pipes");
    }
    std::string read() {
        DWORD available = 0;
        if (!PeekNamedPipe(input, nullptr, 0, nullptr, &available, nullptr))
            return "cancel";
        while (available--) {
            DWORD n{};
            char ch{};
            if (!ReadFile(input, &ch, 1, &n, nullptr) || n != 1)
                return "cancel";
            if (ch == '\n') {
                auto result = line;
                line.clear();
                if (!result.empty() && result.back() == '\r')
                    result.pop_back();
                return result.empty() ? "cancel" : result;
            }
            if (line.size() >= 10)
                return "cancel";
            line.push_back(ch);
        }
        return {};
    }
    void send(const char *value) {
        if (std::puts(value) < 0 || std::fflush(stdout))
            check(E_ABORT, "broken pipe");
    }
    void time(int64_t elapsed) {
        char message[48];
        std::snprintf(message, sizeof message, "time %lld", elapsed);
        send(message);
    }
};

struct Output {
    const std::wstring &path;
    com_ptr<IMFByteStream> bytes;
    bool created = false, complete = false;
    explicit Output(const std::wstring &file) : path(file) {}
    void open() {
        HR(MFCreateFile(MF_ACCESSMODE_WRITE, MF_OPENMODE_FAIL_IF_EXIST, MF_FILEFLAGS_NONE, path.c_str(),
                        bytes.put()));
        created = true;
    }
    void close() {
        bytes = nullptr;
        WIN32_FILE_ATTRIBUTE_DATA s{};
        if (!GetFileAttributesExW(path.c_str(), GetFileExInfoStandard, &s) ||
            (!s.nFileSizeLow && !s.nFileSizeHigh))
            check(E_FAIL, "empty file");
    }
    ~Output() {
        bytes = nullptr;
        if (created && !complete)
            DeleteFileW(path.c_str());
    }
};

template <class Input> bool runRecording(const Options &o, const char *&stage) {
    Pipe pipe;
    if (!pipe.read().empty())
        return false;
    Output out(o.path);
    stage = "write";
    out.open();
    {
        Session<Input> session(o, stage);
        session.open(out.bytes.get());
        if (!pipe.read().empty())
            return false;
        session.start();
        pipe.send("ready");
        int64_t nextUpdate = 250;
        for (;;) {
            auto command = pipe.read();
            if (command == "stop")
                break;
            if (command == "pause") {
                session.pause();
                pipe.time(session.milliseconds());
                pipe.send("paused");
            } else if (command == "resume") {
                session.start();
                pipe.send("resumed");
            } else if (!command.empty())
                return false;
            if (session.active) {
                session.advance();
                if (session.milliseconds() >= nextUpdate) {
                    pipe.time(session.milliseconds());
                    nextUpdate = session.milliseconds() + 250;
                }
                int64_t wait = std::min<int64_t>(session.due() - qpcNow(), 50000);
                if (wait > 0)
                    std::this_thread::sleep_for(std::chrono::nanoseconds(wait * 100));
            } else
                std::this_thread::sleep_for(12ms);
        }
        session.finish();
        pipe.time(session.milliseconds());
    }
    out.close();
    pipe.send("done");
    out.complete = true;
    return true;
}

template <class Input> int recordMain(int argc, wchar_t **argv) {
    SetErrorMode(SEM_FAILCRITICALERRORS | SEM_NOGPFAULTERRORBOX | SEM_NOOPENFILEERRORBOX);
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    const char *stage = "invalid";
    bool apartment = false, media = false;
    auto timer = timeBeginPeriod(1);
    int result = 1;
    try {
        Options o = parseOptions(argc, argv);
        stage = "internal";
        winrt::init_apartment(winrt::apartment_type::multi_threaded);
        apartment = true;
        HR(MFStartup(MF_VERSION));
        media = true;
        result = runRecording<Input>(o, stage) ? 0 : 2;
    } catch (const winrt::hresult_error &e) {
        if (e.code() == AUDCLNT_E_DEVICE_INVALIDATED || e.code() == AUDCLNT_E_RESOURCES_INVALIDATED ||
            e.code() == DXGI_ERROR_DEVICE_REMOVED || e.code() == DXGI_ERROR_DEVICE_RESET ||
            e.code() == E_NOTFOUND)
            stage = "device";
        if (e.code() == HRESULT_FROM_WIN32(ERROR_DISK_FULL) || e.code() == STG_E_MEDIUMFULL)
            stage = "write";
        printf("error %s\n", stage);
        std::fflush(stdout);
        std::fprintf(stderr, "recorder %s %08x\n", stage, unsigned(e.code().value));
    } catch (...) {
        std::puts("error internal");
        std::fflush(stdout);
    }
    if (media)
        MFShutdown();
    if (apartment)
        winrt::uninit_apartment();
    if (timer == TIMERR_NOERROR)
        timeEndPeriod(1);
    return result;
}
