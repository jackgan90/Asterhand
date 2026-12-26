#pragma once
#include "common.h"

inline com_ptr<IMFMediaType> videoType(GUID type, UINT w, UINT h, UINT fps) {
    com_ptr<IMFMediaType> mt;
    HR(MFCreateMediaType(mt.put()));
    HR(mt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video));
    HR(mt->SetGUID(MF_MT_SUBTYPE, type));
    HR(mt->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive));
    HR(MFSetAttributeSize(mt.get(), MF_MT_FRAME_SIZE, w, h));
    HR(MFSetAttributeRatio(mt.get(), MF_MT_FRAME_RATE, fps, 1));
    HR(MFSetAttributeRatio(mt.get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1));
    HR(mt->SetUINT32(MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709));
    HR(mt->SetUINT32(MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235));
    if (type == MFVideoFormat_H264) {
        HR(mt->SetUINT32(
            MF_MT_AVG_BITRATE,
            std::clamp<UINT>(UINT(double(w) * h * std::max(UINT(60), fps) * .107), 1000000, 80000000)));
        HR(mt->SetUINT32(MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_High));
        if (((w + 15) / 16) * ((h + 15) / 16) * fps > 2073600 || w > 4096 || h > 4096)
            HR(mt->SetUINT32(MF_MT_MPEG2_LEVEL, eAVEncH264VLevel6));
    }
    return mt;
}

inline com_ptr<IMFMediaType> audioType(bool aac) {
    com_ptr<IMFMediaType> mt;
    HR(MFCreateMediaType(mt.put()));
    HR(mt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio));
    HR(mt->SetGUID(MF_MT_SUBTYPE, aac ? MFAudioFormat_AAC : MFAudioFormat_PCM));
    HR(mt->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, 2));
    HR(mt->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, 16));
    HR(mt->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, 48000));
    HR(mt->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, aac ? 16000 : 192000));
    if (!aac)
        HR(mt->SetUINT32(MF_MT_AUDIO_BLOCK_ALIGNMENT, 4));
    return mt;
}

struct MP4 {
    com_ptr<IMFDXGIDeviceManager> manager;
    com_ptr<IMFSinkWriter> sink;
    com_ptr<IMFVideoSampleAllocatorEx> allocator;
    DWORD video{}, audio{};
    int rate{};

    void open(const Device &d, UINT w, UINT h, int fps, IMFByteStream *bytes, bool sound) {
        rate = fps;
        UINT token = 0;
        HR(MFCreateDXGIDeviceManager(&token, manager.put()));
        HR(manager->ResetDevice(d.gpu.get(), token));
        com_ptr<IMFAttributes> options;
        HR(MFCreateAttributes(options.put(), 5));
        HR(options->SetUnknown(MF_SINK_WRITER_D3D_MANAGER, manager.get()));
        // Some GPU encoders accept tiny formats at negotiation and fail only
        // after the first sample. Prefer the inbox encoder for these crops.
        HR(options->SetUINT32(MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, w >= 256 && h >= 256));
        HR(options->SetUINT32(MF_SINK_WRITER_DISABLE_THROTTLING, 1));
        HR(options->SetUINT32(MF_LOW_LATENCY, 1));
        HR(options->SetGUID(MF_TRANSCODE_CONTAINERTYPE, MFTranscodeContainerType_MPEG4));
        HR(MFCreateSinkWriterFromURL(nullptr, bytes, options.get(), sink.put()));
        auto out = videoType(MFVideoFormat_H264, w, h, fps);
        auto in = videoType(MFVideoFormat_NV12, w, h, fps);
        HR(sink->AddStream(out.get(), &video));
        if (sound)
            HR(sink->AddStream(audioType(true).get(), &audio));
        HR(sink->SetInputMediaType(video, in.get(), nullptr));
        if (sound)
            HR(sink->SetInputMediaType(audio, audioType(false).get(), nullptr));
        HR(sink->BeginWriting());

        HR(MFCreateVideoSampleAllocatorEx(IID_PPV_ARGS(allocator.put())));
        HR(allocator->SetDirectXManager(manager.get()));
        com_ptr<IMFAttributes> alloc;
        HR(MFCreateAttributes(alloc.put(), 2));
        HR(alloc->SetUINT32(MF_SA_D3D11_BINDFLAGS, D3D11_BIND_RENDER_TARGET));
        HR(alloc->SetUINT32(MF_SA_D3D11_USAGE, D3D11_USAGE_DEFAULT));
        HR(allocator->InitializeSampleAllocatorEx(4, 16, alloc.get(), in.get()));
    }

    template <class Paint> void frame(int64_t index, Paint paint) {
        com_ptr<IMFSample> sample;
        auto start = clock_type::now();
        HRESULT hr;
        while ((hr = allocator->AllocateSample(sample.put())) == MF_E_SAMPLEALLOCATOR_EMPTY &&
               ms(start) < 1000)
            std::this_thread::sleep_for(1ms);
        check(hr, "video pool");
        com_ptr<IMFMediaBuffer> buffer;
        HR(sample->GetBufferByIndex(0, buffer.put()));
        auto dx = buffer.as<IMFDXGIBuffer>();
        texture surface;
        HR(dx->GetResource(IID_PPV_ARGS(surface.put())));
        UINT slice{};
        HR(dx->GetSubresourceIndex(&slice));
        paint(surface.get(), slice);
        DWORD maxBytes = 0;
        HR(buffer->GetMaxLength(&maxBytes));
        HR(buffer->SetCurrentLength(maxBytes));
        stamp(sample.get(), index, index + 1, rate);
        HR(sink->WriteSample(video, sample.get()));
    }

    void finish(int64_t frames) {
        HR(sink->Finalize());
        MF_SINK_WRITER_STATISTICS stats{};
        stats.cb = sizeof stats;
        HR(sink->GetStatistics(video, &stats));
        if (stats.qwNumSamplesReceived != UINT64(frames) || stats.qwNumSamplesEncoded != UINT64(frames))
            check(E_FAIL, "incomplete MP4");
    }
};
