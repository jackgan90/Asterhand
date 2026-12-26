#pragma once
#include "common.h"
#include "../../native/recording/mp4.h"
#include <winrt/Windows.Storage.Streams.h>

// Use the negotiated transforms, not the presence of an adapter, to identify the encoder.
inline void reportEncoder(IMFSinkWriter* writer, DWORD video) {
    com_ptr<IMFSinkWriterEx> ex;
    HR(writer->QueryInterface(IID_PPV_ARGS(ex.put())));
    for (DWORD i = 0;; i++) {
        GUID category{};
        com_ptr<IMFTransform> transform;
        if (FAILED(ex->GetTransformForStream(video, i, &category, transform.put()))) break;
        if (category != MFT_CATEGORY_VIDEO_ENCODER) continue;
        com_ptr<IMFAttributes> attrs;
        HR(transform->GetAttributes(attrs.put()));
        WCHAR name[256]{};
        attrs->GetString(MFT_FRIENDLY_NAME_Attribute, name, 256, nullptr);
        UINT32 len = 0;
        bool hw = SUCCEEDED(attrs->GetStringLength(MFT_ENUM_HARDWARE_URL_Attribute, &len)) && len;
        printf("encoder hardware_url=%d async=%u d3d11=%u name=\"%ls\"\n", hw,
               MFGetAttributeUINT32(attrs.get(), MF_TRANSFORM_ASYNC, 0),
               MFGetAttributeUINT32(attrs.get(), MF_SA_D3D11_AWARE, 0), name);
        return;
    }
    printf("encoder unknown=1\n");
}

struct Movie:MP4 {
    winrt::Windows::Storage::Streams::InMemoryRandomAccessStream ram{nullptr};
    com_ptr<IMFByteStream> bytes;
    void open(const Device& d,UINT w,UINT h,int fps,bool synthetic){
        if(synthetic) HR(MFCreateFile(MF_ACCESSMODE_WRITE,MF_OPENMODE_RESET_IF_EXIST,MF_FILEFLAGS_NONE,L"pattern.mp4",bytes.put()));
        else {
            ram=winrt::Windows::Storage::Streams::InMemoryRandomAccessStream();
            HR(MFCreateMFByteStreamOnStreamEx(winrt::get_unknown(ram),bytes.put()));
        }
        MP4::open(d,w,h,fps,bytes.get(),synthetic);
        reportEncoder(sink.get(),video);
    }
    // Synchronized test signal. A short tone starts at the visual marker on both sides of the pause.
    void tone(int frame) {
        const int n = 48000 / rate;
        DWORD size = DWORD(n) * 4;
        com_ptr<IMFSample> s;
        com_ptr<IMFMediaBuffer> b;
        HR(MFCreateSample(s.put()));
        HR(MFCreateMemoryBuffer(size, b.put()));
        BYTE* data{};
        HR(b->Lock(&data, nullptr, nullptr));
        auto pcm = reinterpret_cast<int16_t*>(data);
        for (int i = 0; i < n; i++) {
            int pos = (frame * n + i) % 48000;
            int16_t value = pos >= 12000 && pos < 16800 ? int16_t(8000 * sin(pos * 6.283185307 * 880 / 48000)) : 0;
            pcm[2*i] = pcm[2*i+1] = value;
        }
        HR(b->Unlock());
        HR(b->SetCurrentLength(size));
        HR(s->AddBuffer(b.get()));
        stamp(s.get(), frame, frame + 1, rate);
        HR(sink->WriteSample(audio, s.get()));
    }

    com_ptr<IMFSourceReader> readerAtStart() {
        auto copy=ram.CloneStream();
        copy.Seek(0);
        com_ptr<IMFByteStream> input;
        HR(MFCreateMFByteStreamOnStreamEx(winrt::get_unknown(copy),input.put()));
        com_ptr<IMFSourceReader> reader;
        HR(MFCreateSourceReaderFromByteStream(input.get(), nullptr, reader.put()));
        return reader;
    }
    void inspectMemory() {
        auto reader=readerAtStart();
        int count=0, invalid=0;
        LONGLONG maxDeviation=0;
        for (;;) {
            DWORD flags{};
            LONGLONG pts{};
            com_ptr<IMFSample> sample;
            HR(reader->ReadSample(DWORD(MF_SOURCE_READER_FIRST_VIDEO_STREAM),0,nullptr,&flags,&pts,sample.put()));
            if (flags & MF_SOURCE_READERF_ERROR) check(E_FAIL,"read mp4");
            if (sample) {
                auto delta=std::abs(pts-ticks(count,rate));
                maxDeviation=std::max(maxDeviation,delta);
                if (delta>10000) invalid++;
                count++;
            }
            if (flags & MF_SOURCE_READERF_ENDOFSTREAM) break;
        }
        printf("readback frames=%d timestamp_errors=%d max_error_ms=%.4f\n",count,invalid,maxDeviation/10000.);
    }
    // Decode the first actual MP4 picture to verify a known point inside the control.
    void checkPatch(UINT x,UINT y) {
        auto reader=readerAtStart();
        constexpr DWORD stream=DWORD(MF_SOURCE_READER_FIRST_VIDEO_STREAM);
        com_ptr<IMFMediaType> type;
        HR(MFCreateMediaType(type.put()));
        HR(type->SetGUID(MF_MT_MAJOR_TYPE,MFMediaType_Video));
        HR(type->SetGUID(MF_MT_SUBTYPE,MFVideoFormat_NV12));
        HR(reader->SetCurrentMediaType(stream,nullptr,type.get()));
        com_ptr<IMFSample> sample;
        for (int i=0; i<10 && !sample; i++) {
            DWORD flags{};
            HR(reader->ReadSample(stream,0,nullptr,&flags,nullptr,sample.put()));
        }
        if (!sample) check(E_FAIL,"MP4 decode produced no frame");
        com_ptr<IMFMediaType> actual;
        HR(reader->GetCurrentMediaType(stream,actual.put()));
        UINT32 w{},h{};
        HR(MFGetAttributeSize(actual.get(),MF_MT_FRAME_SIZE,&w,&h));
        com_ptr<IMFMediaBuffer> buf;
        HR(sample->GetBufferByIndex(0,buf.put()));
        auto image=buf.as<IMF2DBuffer>();
        DWORD n{};
        HR(image->GetContiguousLength(&n));
        if (x>=w || y>=h || n<w*h*3/2) check(E_FAIL,"NV12 dimensions");
        std::vector<BYTE> pixels(n);
        HR(image->ContiguousCopyTo(pixels.data(),n));
        int luma=pixels[w*y+x], v=pixels[w*h+(y/2)*w+(x|1u)];
        printf("decode surface_width=%u surface_height=%u under_control_green=%d\n",w,h,luma>65 && luma<190 && v<105);
    }
    void finish() {
        auto end = clock_type::now();
        HR(sink->Finalize());
        MF_SINK_WRITER_STATISTICS stat{};
        stat.cb = sizeof stat;
        HR(sink->GetStatistics(video, &stat));
        printf("mux submitted=%llu encoded=%llu bytes=%llu finalize_ms=%.2f\n",
               stat.qwNumSamplesReceived, stat.qwNumSamplesEncoded, ram ? ram.Size() : 0, ms(end));
        if (ram) inspectMemory();
    }
};
