#pragma once
#include "common.h"
#include <winrt/Windows.Foundation.h>
#include <winrt/Windows.Graphics.Capture.h>
#include <winrt/Windows.Graphics.DirectX.Direct3D11.h>
#include <windows.graphics.capture.interop.h>
#include <windows.graphics.directx.direct3d11.interop.h>
#ifdef ASTERHAND_RECORDING_TEST
#include <DirectXPackedVector.h>
#endif

namespace cap = winrt::Windows::Graphics::Capture;
namespace dx = winrt::Windows::Graphics::DirectX;
using Access = Windows::Graphics::DirectX::Direct3D11::IDirect3DDxgiInterfaceAccess;

// Only copy a texture into a stable SRV while the pool/duplicator still owns its source frame.
struct Source {
    Device &dev;
#ifdef ASTERHAND_RECORDING_TEST
    const bool wgc;
#endif
    cap::Direct3D11CaptureFramePool pool{nullptr};
    cap::GraphicsCaptureSession session{nullptr};
    cap::GraphicsCaptureItem item{nullptr};
    std::shared_ptr<std::atomic_bool> closed = std::make_shared<std::atomic_bool>(false);
#ifdef ASTERHAND_RECORDING_TEST
    com_ptr<IDXGIOutputDuplication> dup;
#endif
    texture last;
    DXGI_FORMAT format{};
    INT64 time{};
#ifdef ASTERHAND_RECORDING_TEST
    bool separateCursor = false, held = false;
    UINT shapeBytes{};
    const char *name() const { return wgc ? "WGC" : "DXGI"; }
#endif

    Source(Device &d, bool useWgc, bool cursor = true)
        : dev(d)
#ifdef ASTERHAND_RECORDING_TEST
        , wgc(useWgc)
#endif
    {
#ifdef ASTERHAND_RECORDING_TEST
        if (!wgc) {
            DXGI_FORMAT formats[]{DXGI_FORMAT_R16G16B16A16_FLOAT, DXGI_FORMAT_B8G8R8A8_UNORM};
            HR(dev.output->DuplicateOutput1(dev.gpu.get(), 0, dev.hdr ? 2 : 1,
                                            dev.hdr ? formats : formats + 1, dup.put()));
            return;
        }
#else
        if (!useWgc)
            check(E_NOTIMPL, "DXGI capture");
#endif
        auto factory =
            winrt::get_activation_factory<cap::GraphicsCaptureItem, IGraphicsCaptureItemInterop>();
        HR(factory->CreateForMonitor(dev.screen.Monitor, winrt::guid_of<cap::GraphicsCaptureItem>(),
                                     winrt::put_abi(item)));
        item.Closed([flag = closed](auto &&, auto &&) noexcept { flag->store(true); });
        auto device = dev.gpu.as<IDXGIDevice>();
        winrt::Windows::Foundation::IInspectable inspect{nullptr};
        HR(CreateDirect3D11DeviceFromDXGIDevice(
            device.get(), reinterpret_cast<IInspectable **>(winrt::put_abi(inspect))));
        auto wrapped = inspect.as<dx::Direct3D11::IDirect3DDevice>();
        auto fmt = dev.hdr ? dx::DirectXPixelFormat::R16G16B16A16Float
                           : dx::DirectXPixelFormat::B8G8R8A8UIntNormalized;
        pool = cap::Direct3D11CaptureFramePool::CreateFreeThreaded(wrapped, fmt, 3, item.Size());
        session = pool.CreateCaptureSession(item);
        session.IsCursorCaptureEnabled(cursor);
        if (auto fast = session.try_as<cap::IGraphicsCaptureSession5>()) {
            try {
                fast.MinUpdateInterval(1ms);
#ifdef ASTERHAND_CAPTURE_PROBE
                printf("wgc min_update_ms=%.3f\n", fast.MinUpdateInterval().count() / 10000.);
#endif
            } catch (const winrt::hresult_error &) { /* Older systems use their default cadence. */
            }
        }
        session.StartCapture();
    }
    ~Source() {
#ifdef ASTERHAND_RECORDING_TEST
        if (dup && held)
            dup->ReleaseFrame();
#endif
        try {
            if (session)
                session.Close();
            if (pool)
                pool.Close();
        } catch (...) {
        }
    }
    void copy(const texture &input) {
        D3D11_TEXTURE2D_DESC d{};
        input->GetDesc(&d);
        if (d.Width != UINT(dev.width) || d.Height != UINT(dev.height) || (last && format != d.Format))
            check(E_UNEXPECTED, "display mode changed or rotated");
        format = d.Format;
        if (!last)
            last = dev.surface(d.Width, d.Height, format, D3D11_BIND_SHADER_RESOURCE);
        dev.ctx->CopyResource(last.get(), input.get());
    }
    bool get() {
        if (closed->load())
            check(E_ABORT, "capture ended");
        const auto old = time;
#ifdef ASTERHAND_RECORDING_TEST
        if (!wgc) {
            if (held) {
                HR(dup->ReleaseFrame());
                held = false;
            }
            DXGI_OUTDUPL_FRAME_INFO info{};
            com_ptr<IDXGIResource> resource;
            auto hr = dup->AcquireNextFrame(0, &info, resource.put());
            if (hr == DXGI_ERROR_WAIT_TIMEOUT)
                return false;
            check(hr, "AcquireNextFrame");
            held = true;
            if (info.LastMouseUpdateTime.QuadPart)
                separateCursor = info.PointerPosition.Visible != 0;
            if (info.PointerShapeBufferSize > 0) {
                DXGI_OUTDUPL_POINTER_SHAPE_INFO shape{};
                std::vector<BYTE> buffer(info.PointerShapeBufferSize);
                HR(dup->GetFramePointerShape(UINT(buffer.size()), buffer.data(), &shapeBytes, &shape));
            }
            if (info.LastPresentTime.QuadPart) {
                time = info.LastPresentTime.QuadPart;
                copy(resource.as<ID3D11Texture2D>());
            }
            // This sampler sleeps between calls. Return ownership after the GPU copy
            // instead of holding the frame through sleep and then polling with zero timeout.
            resource = nullptr;
            HR(dup->ReleaseFrame());
            held = false;
            return time > old;
        }
#endif
        auto frame = pool.TryGetNextFrame();
        if (!frame)
            return false;
        for (int i = 0; i < 3; i++) {
            auto newer = pool.TryGetNextFrame();
            if (!newer)
                break;
            frame.Close();
            frame = std::move(newer);
        }
        auto sz = frame.ContentSize();
        if (sz.Width != dev.width || sz.Height != dev.height)
            check(E_UNEXPECTED, "WGC size changed");
        texture t;
        HR(frame.Surface().as<Access>()->GetInterface(IID_PPV_ARGS(t.put())));
        time = frame.SystemRelativeTime().count();
        copy(t);
        frame.Close();
        return time > old;
    }
    void settle(int delay = 90) {
        auto start = clock_type::now();
        do {
            get();
            std::this_thread::sleep_for(3ms);
        } while (ms(start) < delay || (!last && ms(start) < 1500));
        if (!last)
            check(E_FAIL, "no first frame");
    }
#ifdef ASTERHAND_RECORDING_TEST
    // Only pixels from the known test patch or a small cursor comparison stay on the stack.
    std::vector<float> sample(UINT x, UINT y, UINT size) const {
        if (x + size > UINT(dev.width) || y + size > UINT(dev.height))
            check(E_INVALIDARG, "sample region");
        auto read = dev.surface(size, size, format, 0);
        D3D11_BOX box{x, y, 0, x + size, y + size, 1};
        dev.ctx->CopySubresourceRegion(read.get(), 0, 0, 0, 0, last.get(), 0, &box);
        std::vector<float> res;
        res.reserve(size * size * 3);
        D3D11_MAPPED_SUBRESOURCE mapped{};
        HR(dev.ctx->Map(read.get(), 0, D3D11_MAP_READ, 0, &mapped));
        for (UINT j = 0; j < size; j++) {
            auto row = static_cast<BYTE *>(mapped.pData) + mapped.RowPitch * j;
            for (UINT i = 0; i < size; i++)
                for (int k = 0; k < 3; k++) {
                    if (format == DXGI_FORMAT_R16G16B16A16_FLOAT)
                        res.push_back(DirectX::PackedVector::XMConvertHalfToFloat(
                            reinterpret_cast<uint16_t *>(row)[i * 4 + k]));
                    else
                        res.push_back(row[i * 4 + 2 - k] / 255.f);
                }
        }
        dev.ctx->Unmap(read.get(), 0);
        return res;
    }
#endif
};
