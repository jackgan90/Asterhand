#pragma once
#include "common.h"

struct Convert {
    const Device &dev;
    com_ptr<ID3D11VertexShader> vertex;
    com_ptr<ID3D11PixelShader> luma, chroma, rgb;
    ID3D11Texture2D *bound = nullptr;
    com_ptr<ID3D11Buffer> params;
    com_ptr<ID3D11ShaderResourceView> view;
    int w, h;
    struct Constants {
        int x, y;
#ifdef ASTERHAND_RECORDING_TEST
        int index, synthetic;
#else
        int pad0, pad1;
#endif
        float white;
        int fp, width, height;
        int outputWidth, outputHeight, cursorX, cursorY;
    };
    static_assert(sizeof(Constants) == 48 && sizeof(Constants) % 16 == 0,
                  "cbuffer Params must be 16-byte aligned");
    POINT cursor{-1000, -1000};

    static com_ptr<ID3DBlob> shader(const char *entry, const char *model) {
        // Fixed, continuous shoulder derived from the screenshot curve. No per-frame peak switching.
        static const char src[] =
#ifdef ASTERHAND_RECORDING_TEST
            R"(
cbuffer Params { int2 origin; int index; int synthetic; float white; int fp; int2 size; int2 outputSize; int2 cursor; };
)"
#else
            R"(
cbuffer Params { int2 origin; int2 reserved; float white; int fp; int2 size; int2 outputSize; int2 cursor; };
)"
#endif
            R"(
Texture2D<float4> frame;
float4 vs(uint i:SV_VertexID):SV_POSITION {
    return float4((i==2?3:-1),(i==1?3:-1),0,1);
}
float3 tone(float3 c) {
    c = max(c,0);
    float v=max(c.x,max(c.y,c.z));
    float t=max(v-.65,0);
    float mapped = (v <= .65) ? v : .65+.35*t/(.35+t);
    c *= mapped/max(v,1e-6);
    return lerp(12.92*c,1.055*pow(c,1.0/2.4)-.055,step(.0031308,c));
}
float3 basePixel(int2 p) {
)"
#ifdef ASTERHAND_RECORDING_TEST
            R"(
    if (synthetic) {
        if (p.x < 96 && p.y < 96) return (index%60>=15 && index%60<21) ? 1 : 0;
        if (p.y < 128) {
            float levels[4]={0.25,1,2,5};
            float v = levels[clamp((p.x-128)/128,0,3)];
            return tone(v.xxx);
        }
        return float3(frac(float(p.x+index*10)/size.x),float(p.y)/size.y,0.45);
    }
)"
#endif
            R"(
    float3 c = frame.Load(int3(p+origin,0)).rgb;
    return fp ? tone(c/white) : c;
}
float3 pixel(int2 p) {
    float3 c = basePixel(p);
    [branch] if (cursor.x < 0) return c;
    float weight = .38 * saturate(28.5 - length(float2(p - cursor)));
    return lerp(c,float3(1,.86,.12),weight);
}
float4 RGB(float4 p:SV_POSITION):SV_Target {
    float2 scale = float2(size)/outputSize;
    float2 a=(p.xy-.25)*scale, b=(p.xy+.25)*scale;
    float3 color = pixel(int2(a))+pixel(int2(b))+pixel(int2(a.x,b.y))+pixel(int2(b.x,a.y));
    return float4(color*.25,1);
}
float y709(float3 rgb) { return dot(rgb,float3(.2126,.7152,.0722)); }
float Y(float4 p:SV_POSITION):SV_Target {
    return (16+219*y709(pixel(int2(p.xy))))/255;
}
float2 UV(float4 p:SV_POSITION):SV_Target {
    int2 o=int2(p.xy)*2;
    float3 c=(pixel(o)+pixel(o+int2(1,0))+pixel(o+int2(0,1))+pixel(o+1))*.25;
    return (128+224*(c.br-y709(c))/float2(1.8556,1.5748))/255;
}
)";
        com_ptr<ID3DBlob> result, errors;
        auto hr = D3DCompile(src, strlen(src), nullptr, nullptr, nullptr, entry, model,
                             D3DCOMPILE_OPTIMIZATION_LEVEL3, 0, result.put(), errors.put());

        check(hr, "shader");
        return result;
    }

    Convert(const Device &d, int width, int height) : dev(d), w(width), h(height) {
        auto v = shader("vs", "vs_5_0"), y = shader("Y", "ps_5_0"), uv = shader("UV", "ps_5_0");
        HR(d.gpu->CreateVertexShader(v->GetBufferPointer(), v->GetBufferSize(), nullptr, vertex.put()));
        HR(d.gpu->CreatePixelShader(y->GetBufferPointer(), y->GetBufferSize(), nullptr, luma.put()));
        HR(d.gpu->CreatePixelShader(uv->GetBufferPointer(), uv->GetBufferSize(), nullptr, chroma.put()));
        D3D11_BUFFER_DESC desc{sizeof(Constants), D3D11_USAGE_DEFAULT, D3D11_BIND_CONSTANT_BUFFER};
        HR(d.gpu->CreateBuffer(&desc, nullptr, params.put()));
    }

    void plane(ID3D11Texture2D *t, UINT slice, bool uv) {
        D3D11_RENDER_TARGET_VIEW_DESC desc{};
        desc.Format = uv ? DXGI_FORMAT_R8G8_UNORM : DXGI_FORMAT_R8_UNORM;
        desc.ViewDimension = D3D11_RTV_DIMENSION_TEXTURE2DARRAY;
        desc.Texture2DArray = {0, slice, 1};
        com_ptr<ID3D11RenderTargetView> rt;
        HR(dev.gpu->CreateRenderTargetView(t, &desc, rt.put()));
        auto r = rt.get();
        dev.ctx->OMSetRenderTargets(1, &r, nullptr);
        dev.ctx->PSSetShader(uv ? chroma.get() : luma.get(), nullptr, 0);
        D3D11_VIEWPORT viewport{0, 0, float(uv ? w / 2 : w), float(uv ? h / 2 : h), 0, 1};
        dev.ctx->RSSetViewports(1, &viewport);
        dev.ctx->Draw(3, 0);
    }
    void paint(ID3D11Texture2D *target, UINT slice, ID3D11Texture2D *src, int index, int x = 0, int y = 0,
               int outputW = 0, int outputH = 0) {
        D3D11_TEXTURE2D_DESC desc{};
#ifdef ASTERHAND_RECORDING_TEST
        if (src)
            src->GetDesc(&desc);
        Constants p{x, y, index,   !src,    dev.white,     desc.Format == DXGI_FORMAT_R16G16B16A16_FLOAT,
                    w, h, outputW, outputH, int(cursor.x), int(cursor.y)};
#else
        (void)index;
        if (!src)
            check(E_INVALIDARG, "missing frame");
        src->GetDesc(&desc);
        Constants p{x, y, 0,       0,       dev.white,     desc.Format == DXGI_FORMAT_R16G16B16A16_FLOAT,
                    w, h, outputW, outputH, int(cursor.x), int(cursor.y)};
#endif
        auto ctx = dev.ctx.get();
        ctx->UpdateSubresource(params.get(), 0, nullptr, &p, 0, 0);
        auto b = params.get();
        ctx->PSSetConstantBuffers(0, 1, &b);
        ctx->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        ctx->VSSetShader(vertex.get(), nullptr, 0);
        if (src != bound) {
            view = nullptr;
            if (src)
                HR(dev.gpu->CreateShaderResourceView(src, nullptr, view.put()));
            bound = src;
        }
        auto v = view.get();
        ctx->PSSetShaderResources(0, 1, &v);
        if (outputW) {
            if (!rgb) {
                auto code = shader("RGB", "ps_5_0");
                HR(dev.gpu->CreatePixelShader(code->GetBufferPointer(), code->GetBufferSize(), nullptr,
                                              rgb.put()));
            }
            com_ptr<ID3D11RenderTargetView> rt;
            HR(dev.gpu->CreateRenderTargetView(target, nullptr, rt.put()));
            auto r = rt.get();
            ctx->OMSetRenderTargets(1, &r, nullptr);
            ctx->PSSetShader(rgb.get(), nullptr, 0);
            D3D11_VIEWPORT viewport{0, 0, float(outputW), float(outputH), 0, 1};
            ctx->RSSetViewports(1, &viewport);
            ctx->Draw(3, 0);
        } else {
            plane(target, slice, false);
            plane(target, slice, true);
        }
        ctx->OMSetRenderTargets(0, nullptr, nullptr);
        v = nullptr;
        ctx->PSSetShaderResources(0, 1, &v);
    }
};
