#ifndef ASTERHAND_RECORDING_TEST
#error "engine-synthetic.cpp must be compiled with /DASTERHAND_RECORDING_TEST"
#endif
#include "../../native/recording/control.h"

// Same protocol, files, graphics, encoders, mixer and pause lifecycle as the
// product. This input never creates a capture session or an audio client.
struct Pattern {
    int left = 0, top = 0;
    int64_t packetCount = 0;
    void init(Device &d, const Options &, const char *&) { d.init(); }
    void start(Device &, const Options &o, Mixer &mixer, int64_t first, const char *&) {
        packetCount = 0;
        mixer.first = first;
        if (o.system != L"0") {
            mixer.system = std::make_unique<Endpoint>();
            mixer.system->track.format = {48000, 2, 4, true};
        }
        if (o.mic != L"0") {
            mixer.mic = std::make_unique<Endpoint>();
            mixer.mic->track.format = {44100, 1, 4, true};
        }
    }
    ID3D11Texture2D *frame(Device &, const Options &o, Convert &convert, int64_t) {
        if (o.cursor == 2)
            convert.cursor = {48, 48};
        return nullptr;
    }
    void poll(Mixer &mixer, int64_t epoch) {
        while (packetCount * 100000 <= qpcNow() - epoch) {
            if (mixer.system) {
                float samples[480 * 2]{};
                for (int i = 0; i < 480; i++)
                    samples[2 * i] =
                        .7f * float(std::sin((packetCount * 480 + i) * 6.283185307 * 880 / 48000));
                mixer.system->track.packet(reinterpret_cast<const BYTE *>(samples), 480, packetCount * 100000,
                                           mixer.consumed, false);
            }
            if (mixer.mic) {
                float samples[441]{};
                for (int i = 0; i < 441; i++)
                    samples[i] = .55f * float(std::sin((packetCount * 441 + i) * 6.283185307 * 440 / 44100));
                mixer.mic->track.packet(reinterpret_cast<const BYTE *>(samples), 441, packetCount * 100001,
                                        mixer.consumed, false);
            }
            ++packetCount;
        }
    }
    void stop() {}
};

// Accelerated test of bounded drift for a 44.1 kHz source with an independent
// clock running 100 ppm slow. No media devices or files are used.
int checkClock() {
    AudioTrack track;
    track.format = {44100, 1, 4, true};
    std::array<float, 441> samples{};
    samples.fill(.5f);
    int64_t consumed = 0;
    for (int i = 0; i < 30000; ++i) {
        track.packet(reinterpret_cast<const BYTE *>(samples.data()), 441, int64_t(i) * 100010, consumed,
                     false);
        const auto end = std::llround((i + 1) * 480.048);
        if (std::abs(track.next - end) > 5)
            return 1;
        while (consumed < end - 3840)
            if (track.take(consumed++).l != .5f)
                return 2;
    }
    // On a gap skip forward instead of replaying earlier audio.
    auto gap = track.next + 48000;
    track.packet(nullptr, 441, ticks(gap, 48000), consumed, true);
    while (consumed < gap + 480) {
        if (track.take(consumed).l != (consumed >= gap - 48000 ? 0.f : .5f))
            return 3;
        ++consumed;
    }
    return 0;
}

// Feed one impulse per speaker through the actual WASAPI format loader.
// Four channels can mean either two rear speakers or two center speakers.
bool checkLayout(DWORD mask, std::initializer_list<Stereo> expected) {
    const WORD count = WORD(expected.size());
    WAVEFORMATEXTENSIBLE w{};
    w.Format = {WAVE_FORMAT_EXTENSIBLE, count, 48000, 48000UL * count * 4, WORD(count * 4), 32, 22};
    w.Samples.wValidBitsPerSample = 32;
    w.dwChannelMask = mask;
    w.SubFormat = KSDATAFORMAT_SUBTYPE_IEEE_FLOAT;
    SampleFormat format;
    format.load(&w.Format);
    int i = 0;
    for (auto want : expected) {
        std::array<float, 32> samples{};
        samples[i] = 1;
        auto got = format.read(reinterpret_cast<const BYTE *>(samples.data()), 0);
        if (std::abs(want.l - got.l) > .0001f || std::abs(want.r - got.r) > .0001f) {
            std::fprintf(stderr, "mask %lx channel %d: got %f/%f expected %f/%f\n",
                         mask, i, got.l, got.r, want.l, want.r);
            return false;
        }
        ++i;
    }
    return true;
}

bool checkLayouts() {
    constexpr Stereo l{1, 0}, r{0, 1}, center{.7071f, .7071f}, lfe{}, left{.5f, 0}, right{0, .5f};
    return checkLayout(KSAUDIO_SPEAKER_MONO, {{1, 1}}) &&
           checkLayout(KSAUDIO_SPEAKER_STEREO, {l, r}) &&
           checkLayout(KSAUDIO_SPEAKER_QUAD, {l, r, left, right}) &&
           checkLayout(KSAUDIO_SPEAKER_SURROUND, {l, r, center, {.5f, .5f}}) &&
           checkLayout(KSAUDIO_SPEAKER_5POINT0, {l, r, center, left, right}) &&
           checkLayout(KSAUDIO_SPEAKER_5POINT1, {l, r, center, lfe, left, right}) &&
           checkLayout(KSAUDIO_SPEAKER_7POINT1_SURROUND, {l, r, center, lfe, left, right, left, right}) &&
           checkLayout(0, {l, r, left, right}) &&
           checkLayout(KSAUDIO_SPEAKER_STEREO, {l, r, center, left, right});
}

int wmain(int argc, wchar_t **argv) {
    if (argc == 2 && std::wstring_view(argv[1]) == L"--test-layouts")
        return checkLayouts() ? 0 : 1;
    if (argc == 2 && std::wstring_view(argv[1]) == L"--test-clock")
        return checkClock();
    return recordMain<Pattern>(argc, argv);
}
