#pragma once
#include "convert.h"

// A single static palette keeps unchanging pixels identical between frames.
// The 6x6x6 colour cube is augmented with 40 more shades for neutral UI/text.
struct GifQuantizer {
    static BYTE index(const BYTE *bgra, int x, int y) {
        int r = bgra[2], g = bgra[1], b = bgra[0];
        if (std::max({r, g, b}) - std::min({r, g, b}) < 12) {
            int shade = ((r + 2 * g + b) * 39 + 510) / 1020;
            return shade ? BYTE(216 + shade) : 0;
        }
        static constexpr int dither[4][4] = {{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}};
        int delta = 2 + dither[y % 4][x % 4] * 3;
        return BYTE(36 * ((r + delta) / 51) + 6 * ((g + delta) / 51) + (b + delta) / 51);
    }
};

// GIF89a image data consists of little-endian variable-length LZW codes in
// 255-byte blocks. A fresh dictionary is generated for each dirty rectangle.
struct GifCodes {
    std::vector<BYTE> &data;
    std::vector<uint32_t> table;
    int bits = 9, next = 258, remaining = 0;
    uint32_t packed = 0;
    size_t block = 0;
    explicit GifCodes(std::vector<BYTE> &dest) : data(dest), table(8192) {
        data.push_back(8);
        code(256);
    }
    void byte(BYTE value) {
        if (!block || data[block] == 255) {
            block = data.size();
            data.push_back(0);
        }
        ++data[block];
        data.push_back(value);
    }
    void code(int value) {
        packed |= uint32_t(value) << remaining;
        remaining += bits;
        while (remaining >= 8) {
            byte(BYTE(packed));
            packed >>= 8;
            remaining -= 8;
        }
    }
    int append(int prefix, BYTE value) {
        if (prefix < 0)
            return value;
        const unsigned key = (unsigned(prefix) << 8) | value;
        unsigned slot = (key * 2654435761u) >> 19;
        while (table[slot]) {
            if ((table[slot] >> 12) == key)
                return int(table[slot] & 4095);
            slot = (slot + 1) & 8191;
        }
        code(prefix);
        // The decoder enters its first word after reading the second code.
        if (next == (1 << bits) && bits < 12)
            ++bits;
        if (next == 4096) {
            code(256);
            bits = 9;
            next = 258;
            std::fill(table.begin(), table.end(), 0);
        } else {
            table[slot] = (key << 12) | unsigned(next++);
        }
        return value;
    }
    void finish(int prefix) {
        code(prefix);
        if (next == (1 << bits) && bits < 12)
            ++bits;
        code(257);
        if (remaining)
            byte(BYTE(packed));
        data.push_back(0);
    }
};

struct Gif {
    com_ptr<IMFByteStream> stream;
    texture target, staging;
    int w{}, h{}, fps{};
    std::vector<BYTE> previous, frame, data;
    void word(int value) {
        data.push_back(BYTE(value));
        data.push_back(BYTE(value >> 8));
    }
    void flush() {
        ULONG written = 0;
        HR(stream->Write(data.data(), ULONG(data.size()), &written));
        if (written != data.size())
            check(STG_E_WRITEFAULT, "gif");
        data.clear();
    }
    void open(const Device &d, int width, int height, int rate, IMFByteStream *out) {
        fps = rate;
        stream.copy_from(out);
        const double scale = std::min(1., 1280. / std::max(width, height));
        w = int(std::round(width * scale));
        h = int(std::round(height * scale));
        target = d.surface(w, h, DXGI_FORMAT_B8G8R8A8_UNORM, D3D11_BIND_RENDER_TARGET);
        staging = d.surface(w, h, DXGI_FORMAT_B8G8R8A8_UNORM, 0);
        previous.resize(size_t(w) * h);
        frame.resize(previous.size());
        data = {'G', 'I', 'F', '8', '9', 'a'};
        word(w);
        word(h);
        data.insert(data.end(), {0xf7, 0, 0});
        for (int i = 0; i < 216; i++)
            data.insert(data.end(), {BYTE((i / 36) * 51), BYTE((i / 6 % 6) * 51), BYTE((i % 6) * 51)});
        for (int i = 0; i < 40; i++)
            data.insert(data.end(), 3, BYTE((i * 255 + 19) / 39));
        data.insert(data.end(),
                    {0x21, 0xff, 11, 'N', 'E', 'T', 'S', 'C', 'A', 'P', 'E', '2', '.', '0', 3, 1, 0, 0, 0});
        flush();
    }
    RECT read(const Device &d, bool first) {
        d.ctx->CopyResource(staging.get(), target.get());
        D3D11_MAPPED_SUBRESOURCE mapped{};
        HR(d.ctx->Map(staging.get(), 0, D3D11_MAP_READ, 0, &mapped));
        RECT area{w, h, 0, 0};
        for (LONG y = 0; y < h; ++y) {
            auto row = static_cast<const BYTE *>(mapped.pData) + mapped.RowPitch * y;
            for (LONG x = 0; x < w; ++x) {
                size_t i = size_t(y) * w + x;
                frame[i] = GifQuantizer::index(row + x * 4, x, y);
                if (first || previous[i] != frame[i]) {
                    area.left = std::min(area.left, x);
                    area.top = std::min(area.top, y);
                    area.right = std::max(area.right, x + 1);
                    area.bottom = std::max(area.bottom, y + 1);
                }
            }
        }
        d.ctx->Unmap(staging.get(), 0);
        if (!area.right)
            return {0, 0, 1, 1};
        return area;
    }
    void write(const Device &d, int64_t number) {
        auto area = read(d, number == 0);
        auto centiseconds = [&](int64_t n) { return (n * 100 + fps / 2) / fps; };
        // Reserve entry 216 (duplicate black) for transparency. Within the
        // dirty rectangle distant UI updates may enclose a large static area.
        data.insert(data.end(), {0x21, 0xf9, 4, BYTE(number ? 5 : 4)});
        word(int(centiseconds(number + 1) - centiseconds(number)));
        data.insert(data.end(), {216, 0, 0x2c});
        word(area.left);
        word(area.top);
        word(area.right - area.left);
        word(area.bottom - area.top);
        data.push_back(0);
        GifCodes codes(data);
        int prefix = -1;
        for (int y = area.top; y < area.bottom; ++y)
            for (int x = area.left; x < area.right; ++x) {
                auto i = size_t(y) * w + x;
                prefix = codes.append(prefix, number && frame[i] == previous[i] ? 216 : frame[i]);
            }
        codes.finish(prefix);
        flush();
        previous.swap(frame);
    }
    void finish() {
        data.push_back(0x3b);
        flush();
        HR(stream->Flush());
    }
};
