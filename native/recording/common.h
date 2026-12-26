#pragma once
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#ifdef ASTERHAND_RECORDING_TEST
#include <dwmapi.h>
#endif
#include <d3d11_4.h>
#include <d3dcompiler.h>
#include <dxgi1_6.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mfreadwrite.h>
#include <mferror.h>
#include <codecapi.h>
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <mmsystem.h>
#ifdef ASTERHAND_RECORDING_TEST
#include <psapi.h>
#endif
#include <winrt/base.h>
#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdint>
#include <cstring>
#include <string>
#include <thread>
#include <vector>
#include <memory>
#include <array>
#include <limits>
#include <string_view>

using winrt::com_ptr;
using namespace std::chrono_literals;
using clock_type = std::chrono::steady_clock;
using texture = com_ptr<ID3D11Texture2D>;

inline void check(HRESULT hr, const char *what) {
    if (FAILED(hr))
        throw winrt::hresult_error(hr, winrt::to_hstring(what));
}
#define HR(expr) check((expr), #expr)
inline double ms(clock_type::time_point start) {
    return std::chrono::duration<double, std::milli>(clock_type::now() - start).count();
}
#ifdef ASTERHAND_RECORDING_TEST
inline void error(const char *stage, const winrt::hresult_error &e) {
    printf("error stage=%s hr=%08x at=%s\n", stage, unsigned(e.code().value),
           winrt::to_string(e.message()).c_str());
}
#endif

struct Device {
    com_ptr<IDXGIOutput6> output;
    com_ptr<ID3D11Device> gpu;
    com_ptr<ID3D11DeviceContext> ctx;
    DXGI_OUTPUT_DESC1 screen{};
    int width = 0, height = 0;
#ifdef ASTERHAND_CAPTURE_PROBE
    int hz = 0;
#endif
    bool hdr = false;
    float white = 1;

    void init(HMONITOR selected = nullptr) {
        com_ptr<IDXGIFactory1> factory;
        HR(CreateDXGIFactory1(IID_PPV_ARGS(factory.put())));
        if (!selected)
            selected = MonitorFromPoint({0, 0}, MONITOR_DEFAULTTOPRIMARY);
        com_ptr<IDXGIAdapter1> adapter;
        for (UINT i = 0; !output; i++) {
            HR(factory->EnumAdapters1(i, adapter.put()));
            for (UINT j = 0;; j++) {
                com_ptr<IDXGIOutput> candidate;
                auto hr = adapter->EnumOutputs(j, candidate.put());
                if (hr == DXGI_ERROR_NOT_FOUND)
                    break;
                HR(hr);
                DXGI_OUTPUT_DESC desc{};
                HR(candidate->GetDesc(&desc));
                if (desc.Monitor == selected && desc.AttachedToDesktop) {
                    output = candidate.as<IDXGIOutput6>();
                    break;
                }
            }
            if (!output)
                adapter = nullptr;
        }
        HR(output->GetDesc1(&screen));
        auto r = screen.DesktopCoordinates;
        width = r.right - r.left;
        height = r.bottom - r.top;
#ifdef ASTERHAND_CAPTURE_PROBE
        DEVMODEW dm{};
        dm.dmSize = sizeof dm;
        if (EnumDisplaySettingsW(screen.DeviceName, ENUM_CURRENT_SETTINGS, &dm))
            hz = dm.dmDisplayFrequency;
#endif
        hdr = screen.ColorSpace == DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020;
        if (hdr)
            white = referenceWhite();
        HR(D3D11CreateDevice(adapter.get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
                             D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT, nullptr, 0,
                             D3D11_SDK_VERSION, gpu.put(), nullptr, ctx.put()));
        ctx.as<ID3D11Multithread>()->SetMultithreadProtected(TRUE);
#ifdef ASTERHAND_CAPTURE_PROBE
        DXGI_ADAPTER_DESC1 info{};
        HR(adapter->GetDesc1(&info));
        printf("display width=%d height=%d hz=%d hdr=%d white=%.3f rotation=%d gpu=\"%ls\"\n", width, height,
               hz, hdr, white, screen.Rotation, info.Description);
#endif
    }
    float referenceWhite() const {
        UINT32 count = 0, n = 0;
        if (GetDisplayConfigBufferSizes(QDC_ONLY_ACTIVE_PATHS, &count, &n))
            return 1;
        std::vector<DISPLAYCONFIG_PATH_INFO> paths(count);
        std::vector<DISPLAYCONFIG_MODE_INFO> modes(n);
        if (QueryDisplayConfig(QDC_ONLY_ACTIVE_PATHS, &count, paths.data(), &n, modes.data(), nullptr))
            return 1;
        for (UINT32 i = 0; i < count; i++) {
            auto &p = paths[i];
            DISPLAYCONFIG_SOURCE_DEVICE_NAME name{};
            name.header = {DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME, sizeof name, p.sourceInfo.adapterId,
                           p.sourceInfo.id};
            if (DisplayConfigGetDeviceInfo(&name.header) || wcscmp(name.viewGdiDeviceName, screen.DeviceName))
                continue;
            DISPLAYCONFIG_SDR_WHITE_LEVEL level{};
            level.header = {DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL, sizeof level,
                            p.targetInfo.adapterId, p.targetInfo.id};
            if (!DisplayConfigGetDeviceInfo(&level.header) && level.SDRWhiteLevel)
                return level.SDRWhiteLevel / 1000.f;
        }
        return 1;
    }
    texture surface(UINT w, UINT h, DXGI_FORMAT format, UINT bind) const {
        D3D11_TEXTURE2D_DESC d{w,
                               h,
                               1,
                               1,
                               format,
                               {1, 0},
                               bind ? D3D11_USAGE_DEFAULT : D3D11_USAGE_STAGING,
                               bind,
                               bind ? 0u : UINT(D3D11_CPU_ACCESS_READ),
                               0};
        texture t;
        HR(gpu->CreateTexture2D(&d, nullptr, t.put()));
        return t;
    }
};
constexpr LONGLONG ticks(int64_t index, int rate) {
    return index * 10000000 / rate;
}
inline void stamp(IMFSample *s, int64_t first, int64_t end, int rate) {
    HR(s->SetSampleTime(ticks(first, rate)));
    HR(s->SetSampleDuration(ticks(end, rate) - ticks(first, rate)));
}
