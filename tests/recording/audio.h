#pragma once
#include "common.h"

// Count shared-mode capture packets and timestamps. Never copy speech or desktop audio.
struct AudioProbe {
    const char* label;
    com_ptr<IAudioClient> client, silence;
    com_ptr<IAudioCaptureClient> reader;
    com_ptr<IAudioRenderClient> zeros;
    UINT rate{}, packets{}, muted{}, gaps{}, badTime{}, channels{}, capacity{};
    UINT64 frames{}, first{}, last{}, prior{};
    UINT devices{};
    explicit AudioProbe(const char* tag) : label(tag) {}

    void feedSilence() {
        if (!zeros) return;
        UINT32 used{};
        HR(silence->GetCurrentPadding(&used));
        if (used >= capacity) return;
        BYTE* buf{};
        HR(zeros->GetBuffer(capacity-used,&buf));
        HR(zeros->ReleaseBuffer(capacity-used,AUDCLNT_BUFFERFLAGS_SILENT));
    }

    void open(bool output) {
        com_ptr<IMMDeviceEnumerator> list;
        HR(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_INPROC_SERVER,
                            IID_PPV_ARGS(list.put())));
        const auto flow = output ? eRender : eCapture;
        com_ptr<IMMDeviceCollection> endpoints;
        HR(list->EnumAudioEndpoints(flow,DEVICE_STATE_ACTIVE,endpoints.put()));
        HR(endpoints->GetCount(&devices));
        com_ptr<IMMDevice> dev;
        HR(list->GetDefaultAudioEndpoint(flow,eConsole,dev.put()));
        HR(dev->Activate(__uuidof(IAudioClient),CLSCTX_INPROC_SERVER,nullptr,client.put_void()));
        WAVEFORMATEX* raw{};
        HR(client->GetMixFormat(&raw));
        std::unique_ptr<WAVEFORMATEX,decltype(&CoTaskMemFree)> format(raw,CoTaskMemFree);
        rate = raw->nSamplesPerSec;
        channels = raw->nChannels;
        HR(client->Initialize(AUDCLNT_SHAREMODE_SHARED,output ? AUDCLNT_STREAMFLAGS_LOOPBACK : 0,
                              1000000,0,raw,nullptr));
        HR(client->GetService(IID_PPV_ARGS(reader.put())));
        if (output) {
            // Loopback may otherwise have no packets at all on an idle endpoint.
            HR(dev->Activate(__uuidof(IAudioClient),CLSCTX_INPROC_SERVER,nullptr,silence.put_void()));
            HR(silence->Initialize(AUDCLNT_SHAREMODE_SHARED,0,1000000,0,raw,nullptr));
            HR(silence->GetService(IID_PPV_ARGS(zeros.put())));
            HR(silence->GetBufferSize(&capacity));
            feedSilence();
            HR(silence->Start());
        }
        HR(client->Start());
    }
    void poll() {
        feedSilence();
        for (int i=0;i<32;i++) {
            BYTE* data{};
            UINT32 n{};
            UINT64 when{};
            DWORD flags{};
            HRESULT hr = reader->GetBuffer(&data,&n,&flags,nullptr,&when);
            if (hr == AUDCLNT_S_BUFFER_EMPTY) break;
            check(hr,"audio buffer");
            if (flags & AUDCLNT_BUFFERFLAGS_SILENT) muted++;
            if (packets && (flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY)) gaps++;
            if (flags & AUDCLNT_BUFFERFLAGS_TIMESTAMP_ERROR || (prior && when <= prior)) badTime++;
            if (!packets) first=when;
            prior=when;
            last=when+ticks(n,rate);
            packets++;
            frames+=n;
            HR(reader->ReleaseBuffer(n));
        }
    }
    void run(bool output) {
        try {
            open(output);
            auto start=clock_type::now();
            while (ms(start)<1550) {
                poll();
                std::this_thread::sleep_for(4ms);
            }
            HR(client->Stop());
            if (silence) HR(silence->Stop());
            printf("audio endpoint=%s devices=%u rate=%u channels=%u packets=%u silent_flags=%u samples=%llu "
                   "qpc_ms=%.3f sample_ms=%.3f gaps=%u bad_timestamps=%u\n",
                   label, devices, rate, channels, packets, muted, frames,
                   double(last-first)/10000., double(frames)*1000/rate, gaps, badTime);
        } catch (const winrt::hresult_error& e) { error(label,e); }
    }
};
