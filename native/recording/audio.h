#pragma once
#include "mp4.h"
#include <bit>
#include <ks.h>
#include <ksmedia.h>

// Match WASAPI's QPC position (100 ns) without multiplying the entire uptime.
inline int64_t qpcNow() {
    LARGE_INTEGER value, freq;
    QueryPerformanceFrequency(&freq);
    QueryPerformanceCounter(&value);
    return (value.QuadPart / freq.QuadPart) * 10000000 +
           (value.QuadPart % freq.QuadPart) * 10000000 / freq.QuadPart;
}

struct Stereo {
    float l{}, r{};
    Stereo operator+(Stereo a) const { return {l + a.l, r + a.r}; }
    Stereo operator*(float k) const { return {l * k, r * k}; }
};

struct SampleFormat {
    int rate{}, channels{}, bytes{};
    bool fp{};
    std::array<Stereo, 32> gains{};

    static Stereo gain(DWORD speaker) {
        switch (speaker) {
        case SPEAKER_FRONT_LEFT: return {1, 0};
        case SPEAKER_FRONT_RIGHT: return {0, 1};
        case SPEAKER_FRONT_CENTER: return {.7071f, .7071f};
        case SPEAKER_LOW_FREQUENCY: return {};
        case SPEAKER_BACK_LEFT:
        case SPEAKER_SIDE_LEFT:
        case SPEAKER_FRONT_LEFT_OF_CENTER:
        case SPEAKER_TOP_FRONT_LEFT:
        case SPEAKER_TOP_BACK_LEFT: return {.5f, 0};
        case SPEAKER_BACK_RIGHT:
        case SPEAKER_SIDE_RIGHT:
        case SPEAKER_FRONT_RIGHT_OF_CENTER:
        case SPEAKER_TOP_FRONT_RIGHT:
        case SPEAKER_TOP_BACK_RIGHT: return {0, .5f};
        default: return {.5f, .5f}; // Rear/height center, or unspecified.
        }
    }

    void layout(DWORD mask) {
        if (channels <= 2)
            return;
        if (std::popcount(mask) != channels) {
            // Legacy formats have no mask. Prefer common layouts by count.
            mask = channels == 4 ? KSAUDIO_SPEAKER_QUAD :
                   channels == 5 ? KSAUDIO_SPEAKER_5POINT0 : KSAUDIO_SPEAKER_5POINT1;
        }
        // Interleaved samples follow the set bits from low to high. Compute
        // coefficients once per endpoint, outside the resampling loop.
        for (int i = 0; i < channels; ++i) {
            if (mask) {
                gains[i] = gain(1UL << std::countr_zero(mask));
                mask &= mask - 1;
            } else {
                gains[i] = gain(i % 2 ? SPEAKER_SIDE_RIGHT : SPEAKER_SIDE_LEFT);
            }
        }
    }

    void load(const WAVEFORMATEX *type) {
        rate = int(type->nSamplesPerSec);
        channels = type->nChannels;
        bytes = type->wBitsPerSample / 8;
        bool pcm = type->wFormatTag == WAVE_FORMAT_PCM;
        fp = type->wFormatTag == WAVE_FORMAT_IEEE_FLOAT;
        DWORD mask = 0;
        if (type->wFormatTag == WAVE_FORMAT_EXTENSIBLE && type->cbSize >= 22) {
            auto &fmt = *reinterpret_cast<const WAVEFORMATEXTENSIBLE *>(type);
            fp = fmt.SubFormat == KSDATAFORMAT_SUBTYPE_IEEE_FLOAT;
            pcm = fmt.SubFormat == KSDATAFORMAT_SUBTYPE_PCM;
            mask = fmt.dwChannelMask;
        }
        if (rate < 8000 || rate > 384000 || channels < 1 || channels > 32 ||
            bytes * 8 != type->wBitsPerSample || bytes * channels != type->nBlockAlign ||
            !(fp && bytes == 4 || pcm && bytes >= 2 && bytes <= 4))
            check(E_INVALIDARG, "audio format");
        layout(mask);
    }
    float value(const BYTE *p) const {
        if (fp) {
            float f;
            std::memcpy(&f, p, sizeof f);
            return std::isfinite(f) ? std::clamp(f, -1.f, 1.f) : 0.f;
        }
        int32_t v = 0;
        std::memcpy(reinterpret_cast<BYTE *>(&v) + 4 - bytes, p, bytes);
        return v / 2147483648.f;
    }
    Stereo read(const BYTE *input, int index) const {
        if (!input)
            return {};
        auto p = input + size_t(index) * channels * bytes;
        if (channels <= 2) {
            float l = value(p);
            return {l, channels == 2 ? value(p + bytes) : l};
        }
        Stereo result;
        for (int i = 0; i < channels; ++i)
            result = result + gains[i] * value(p + i * bytes);
        return result;
    }
};

// Each track maps its own device clock to the same 48 kHz timeline. Small
// drift is slewed by at most one sample per packet. A discontinuity moves
// the start position and leaves silence instead of shifting the timeline.
struct AudioTrack {
    static constexpr int rate = 48000;
    static constexpr size_t capacity = 131072;
    std::vector<Stereo> samples = std::vector<Stereo>(capacity);
    int64_t next = 0;
    double fraction = 0;
    bool seen = false;
    SampleFormat format;
    void packet(const BYTE *data, int n, int64_t elapsed, int64_t consumed, bool discontinuous) {
        int64_t position = std::llround(elapsed * (rate / 10000000.0));
        if (!seen || discontinuous || std::abs(position - next) > rate / 50) {
            next = position;
            fraction = 0;
        }
        seen = true;
        double exact = double(n) * rate / format.rate + fraction;
        int amount = int(std::round(exact));
        fraction = exact - amount;
        if (position - next > 3)
            ++amount;
        if (position - next < -3)
            --amount;
        if (amount <= 0)
            return;
        if (next + amount > consumed + int64_t(capacity))
            check(E_FAIL, "audio backlog");
        for (int i = 0; i < amount; i++) {
            int64_t dst = next + i;
            if (dst < consumed)
                continue;
            double source = double(i) * n / amount;
            int a = int(source), b = std::min(a + 1, n - 1);
            float t = float(source - a);
            samples[dst % capacity] = format.read(data, a) * (1 - t) + format.read(data, b) * t;
        }
        next += amount;
    }
    Stereo take(int64_t i) {
        auto &sample = samples[i % capacity];
        auto result = sample;
        sample = {};
        return result;
    }
};

struct Endpoint {
    com_ptr<IAudioClient> client;
    com_ptr<IAudioCaptureClient> reader;
    com_ptr<IAudioClient> silence;
    com_ptr<IAudioRenderClient> writer;
    UINT32 capacity = 0;
    int64_t lastPacket = 0;
    AudioTrack track;
    void open(bool output, std::wstring &id) {
        com_ptr<IMMDeviceEnumerator> list;
        HR(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_INPROC_SERVER,
                            IID_PPV_ARGS(list.put())));
        com_ptr<IMMDevice> dev;
        auto flow = output ? eRender : eCapture;
        if (id == L"1") {
            HR(list->GetDefaultAudioEndpoint(flow, eConsole, dev.put()));
            // Keep the same endpoint over pause/resume even if another
            // application or a newly connected device changes the default.
            LPWSTR actual{};
            HR(dev->GetId(&actual));
            std::unique_ptr<wchar_t, decltype(&CoTaskMemFree)> owned(actual, CoTaskMemFree);
            id = actual;
        } else {
            HR(list->GetDevice(id.c_str(), dev.put()));
            EDataFlow actual{};
            HR(dev.as<IMMEndpoint>()->GetDataFlow(&actual));
            if (actual != flow)
                check(E_INVALIDARG, "endpoint direction");
        }
        HR(dev->Activate(__uuidof(IAudioClient), CLSCTX_INPROC_SERVER, nullptr, client.put_void()));
        WAVEFORMATEX *raw{};
        HR(client->GetMixFormat(&raw));
        std::unique_ptr<WAVEFORMATEX, decltype(&CoTaskMemFree)> format(raw, CoTaskMemFree);
        track.format.load(raw);
        HR(client->Initialize(AUDCLNT_SHAREMODE_SHARED, output ? AUDCLNT_STREAMFLAGS_LOOPBACK : 0, 2500000, 0,
                              raw, nullptr));
        HR(client->GetService(IID_PPV_ARGS(reader.put())));
        if (output) {
            // Keep the loopback clock running even while the default device is idle.
            HR(dev->Activate(__uuidof(IAudioClient), CLSCTX_INPROC_SERVER, nullptr, silence.put_void()));
            HR(silence->Initialize(AUDCLNT_SHAREMODE_SHARED, 0, 1000000, 0, raw, nullptr));
            HR(silence->GetService(IID_PPV_ARGS(writer.put())));
            HR(silence->GetBufferSize(&capacity));
            keepAlive();
            HR(silence->Start());
        }
        HR(client->Start());
        lastPacket = qpcNow();
    }
    void keepAlive() {
        if (!writer)
            return;
        UINT32 used = 0;
        HR(silence->GetCurrentPadding(&used));
        if (used >= capacity)
            return;
        BYTE *p{};
        HR(writer->GetBuffer(capacity - used, &p));
        HR(writer->ReleaseBuffer(capacity - used, AUDCLNT_BUFFERFLAGS_SILENT));
    }
    void poll(int64_t epoch, int64_t consumed) {
        keepAlive();
        for (int i = 0; i < 64; i++) {
            BYTE *data{};
            UINT32 n{};
            UINT64 when{};
            DWORD flags{};
            auto hr = reader->GetBuffer(&data, &n, &flags, nullptr, &when);
            if (hr == AUDCLNT_S_BUFFER_EMPTY)
                break;
            check(hr, "audio packet");
            auto elapsed = int64_t(when) - epoch;
            if (flags & AUDCLNT_BUFFERFLAGS_TIMESTAMP_ERROR || !when) {
                elapsed = track.seen ? ticks(track.next, AudioTrack::rate)
                                     : qpcNow() - epoch - ticks(n, track.format.rate);
            }
            try {
                track.packet(flags & AUDCLNT_BUFFERFLAGS_SILENT ? nullptr : data, int(n), elapsed, consumed,
                             bool(flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY));
            } catch (...) {
                reader->ReleaseBuffer(n);
                throw;
            }
            HR(reader->ReleaseBuffer(n));
            lastPacket = qpcNow();
        }
        if (qpcNow() - std::max(epoch, lastPacket) > 20000000)
            check(AUDCLNT_E_DEVICE_INVALIDATED, "audio stalled");
    }
    ~Endpoint() {
        if (client)
            client->Stop();
        if (silence)
            silence->Stop();
    }
};

// One instance per active span. At pause the WASAPI clients and pending samples
// are discarded. The next instance starts at the previous span's exact end.
struct Mixer {
    std::unique_ptr<Endpoint> system, mic;
    int64_t first{}, consumed = 0;
    static constexpr int rate = AudioTrack::rate;
    void open(std::wstring &loopback, std::wstring &microphone, int64_t firstSample) {
        first = firstSample;
        if (loopback != L"0") {
            system = std::make_unique<Endpoint>();
            system->open(true, loopback);
        }
        if (microphone != L"0") {
            mic = std::make_unique<Endpoint>();
            mic->open(false, microphone);
        }
    }
    void poll(int64_t epoch) {
        if (system)
            system->poll(epoch, consumed);
        if (mic)
            mic->poll(epoch, consumed);
    }
    static int16_t pcm(float f) { return int16_t(std::clamp(f, -1.f, 1.f) * 32767.f); }
    Stereo mix(int64_t i) {
        auto a = system ? system->track.take(i) : Stereo{};
        auto b = mic ? mic->track.take(i) : Stereo{};
        return (a + b) * (system && mic ? .5f : 1.f);
    }
    void write(MP4 &movie, int64_t endSample) {
        while (first + consumed < endSample) {
            int count = int(std::min<int64_t>(1024, endSample - first - consumed));
            DWORD bytes = DWORD(count) * 4;
            com_ptr<IMFSample> s;
            com_ptr<IMFMediaBuffer> b;
            HR(MFCreateSample(s.put()));
            HR(MFCreateMemoryBuffer(bytes, b.put()));
            BYTE *p{};
            HR(b->Lock(&p, nullptr, nullptr));
            auto ptr = reinterpret_cast<int16_t *>(p);
            for (int i = 0; i < count; i++) {
                Stereo value = mix(consumed + i);
                *ptr++ = pcm(value.l);
                *ptr++ = pcm(value.r);
            }
            HR(b->Unlock());
            HR(b->SetCurrentLength(bytes));
            HR(s->AddBuffer(b.get()));
            stamp(s.get(), first + consumed, first + consumed + count, rate);
            HR(movie.sink->WriteSample(movie.audio, s.get()));
            consumed += count;
        }
    }
};
