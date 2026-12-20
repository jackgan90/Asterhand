// Desktop Duplication in linear scRGB. Windows reference white is 80 nits.
Texture2D<float4> frame : register(t0);
RWTexture2D<unorm float4> bitmap : register(u0);
RWTexture2D<uint> framePeak : register(u1);

cbuffer Screen : register(b0) {
    float white;
    uint rotation; // DXGI_MODE_ROTATION
    uint width;
    uint height;
};

float maxRGB(float3 c) {
    return max(c.r, max(c.g, c.b));
}

// Both passes run on the GPU. Only the final BGRA8 bitmap is read back.
// Nonnegative floats are ordered by their unsigned bit representation.
groupshared uint tilePeak;

[numthreads(16,16,1)]
void measure(uint3 id : SV_DispatchThreadID, uint index : SV_GroupIndex) {
    if (index == 0) tilePeak = 0;
    GroupMemoryBarrierWithGroupSync();
    // Out-of-bounds Texture2D loads on a partially covered tile return zero.
    float value = maxRGB(frame[id.xy].rgb);
    InterlockedMax(tilePeak, asuint(clamp(value, 0.0, 65504.0)));
    GroupMemoryBarrierWithGroupSync();
    if (index == 0) InterlockedMax(framePeak[uint2(0,0)], tilePeak);
}

float softHighlight(float x) {
    const float knee = 0.65;
    if (x <= knee) return x;
    float d = x - knee;
    return knee + (1.0 - knee) * d / (1.0 - knee + d);
}

// Keep curve selection independent of gamut handling and sRGB encoding.
// An adaptive curve (e.g. BT.2390) can use both peaks in scRGB units here.
float toneMap(float x, float peak, float referenceWhite) {
    // Allow for FP16 rounding and small compositor excursions on SDR content.
    if (peak <= referenceWhite * 1.01) return x;
    return softHighlight(x);
}

float srgb(float x) {
    return x <= 0.0031308 ? 12.92 * x : 1.055 * pow(x, 1.0 / 2.4) - 0.055;
}

uint2 desktopPixel(uint2 p) {
    // DXGI supplies an unrotated surface even for portrait displays.
    if (rotation == 2) return uint2(height - 1 - p.y, p.x);
    if (rotation == 3) return uint2(width - 1 - p.x, height - 1 - p.y);
    if (rotation == 4) return uint2(p.y, width - 1 - p.x);
    return p;
}

[numthreads(16,16,1)]
void convert(uint3 id : SV_DispatchThreadID) {
    if (id.x >= width || id.y >= height) return;
    float3 c = frame[id.xy].rgb * (1.0 / white);
    float low = min(c.r, min(c.g,c.b));
    if (low < 0.0) {
        float y = max(0.0, dot(c, float3(0.2126, 0.7152, 0.0722)));
        c = lerp(y.xxx, c, y / max(y - low, 1e-6));
    }
    float x = maxRGB(c);
    float mapped = toneMap(x, asfloat(framePeak[uint2(0,0)]), white);
    c = saturate(c * (mapped / max(x, 1e-7)));
    // The RGBA UAV is copied byte-for-byte into a top-down Windows DIB.
    bitmap[desktopPixel(id.xy)] = float4(srgb(c.b), srgb(c.g), srgb(c.r), 1.0);
}
