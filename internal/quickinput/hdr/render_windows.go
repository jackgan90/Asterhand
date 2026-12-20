//go:build windows

package hdr

import (
	_ "embed"
	"image"
	"unsafe"
)

//go:embed map.hlsl
var shaderSource []byte

const (
	rgba16Float = 10
	rgba8UNorm  = 28
	r32Uint     = 42
	bgra8UNorm  = 87

	bindConstant  = 0x4
	bindResource  = 0x8
	bindUnordered = 0x80
	usageStaging  = 3
	cpuRead       = 0x20000
	mapRead       = 1
)

type renderer struct {
	device, context  *object
	measure, convert *object
}

func (r *renderer) close() {
	r.convert.close()
	r.measure.close()
	r.context.close()
	r.device.close()
}

// A nil adapter selects the Windows software rasterizer for deterministic
// tests. Live captures always supply the adapter driving the matched output.
func newRenderer(adapter *object) *renderer {
	if createDevice.Find() != nil || compileShader.Find() != nil {
		return nil
	}
	const sdkVersion = 7
	driver := uintptr(0) // D3D_DRIVER_TYPE_UNKNOWN for an explicit adapter
	if adapter == nil {
		driver = 5
	} // D3D_DRIVER_TYPE_WARP
	r := new(renderer)
	level := uint32(0xb000) // shader model 5.0 requires D3D_FEATURE_LEVEL_11_0
	hr, _, _ := createDevice.Call(uintptr(unsafe.Pointer(adapter)), driver, 0, 0, uintptr(unsafe.Pointer(&level)), 1,
		sdkVersion, uintptr(unsafe.Pointer(&r.device)), 0, uintptr(unsafe.Pointer(&r.context)))
	if int32(hr) < 0 {
		return nil
	}
	r.measure = r.shader("measure")
	r.convert = r.shader("convert")
	if r.measure == nil || r.convert == nil {
		r.close()
		return nil
	}
	return r
}

func (r *renderer) shader(entry string) *object {
	var blob, shader *object
	name := []byte(entry + "\x00")
	profile := []byte("cs_5_0\x00")
	hr, _, _ := compileShader.Call(uintptr(unsafe.Pointer(&shaderSource[0])), uintptr(len(shaderSource)), 0, 0, 0,
		uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&profile[0])), 0, 0, uintptr(unsafe.Pointer(&blob)), 0)
	if int32(hr) < 0 {
		return nil
	}
	defer blob.close()
	if int32(r.device.call(createComputeShader, blob.call(getBufferPointer), blob.call(getBufferSize),
		0, uintptr(unsafe.Pointer(&shader)))) < 0 {
		return nil
	}
	return shader
}

type textureDesc struct {
	width, height, mips, layers, format      uint32
	samples, quality, usage, bind, cpu, misc uint32
}

type initialData struct {
	data              unsafe.Pointer
	pitch, depthPitch uint32
}

func (r *renderer) texture(d textureDesc, initial *initialData) *object {
	var result *object
	d.mips, d.layers, d.samples = 1, 1, 1
	if int32(r.device.call(createTexture2D, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(initial)),
		uintptr(unsafe.Pointer(&result)))) < 0 {
		return nil
	}
	return result
}

func (r *renderer) view(method int, texture *object) *object {
	if texture == nil {
		return nil
	}
	var result *object
	if int32(r.device.call(method, uintptr(unsafe.Pointer(texture)), 0, uintptr(unsafe.Pointer(&result)))) < 0 {
		return nil
	}
	return result
}

type screen struct {
	white                   float32
	rotation, width, height uint32
}

func (s screen) size() image.Point {
	if s.rotation == rotate90 || s.rotation == rotate270 {
		return image.Pt(int(s.height), int(s.width))
	}
	return image.Pt(int(s.width), int(s.height))
}

func (r *renderer) constants(s screen) *object {
	var buffer *object
	desc := [6]uint32{uint32(unsafe.Sizeof(s)), 0, bindConstant}
	data := initialData{data: unsafe.Pointer(&s)}
	if int32(r.device.call(createBuffer, uintptr(unsafe.Pointer(&desc[0])), uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&buffer)))) < 0 {
		return nil
	}
	return buffer
}

// Some drivers do not let a duplication surface be bound as an SRV. In that
// case copy to a shader-readable FP16 texture without passing through the CPU.
func (r *renderer) inputView(frame *object, d textureDesc) *object {
	if d.bind&bindResource != 0 {
		if v := r.view(createShaderResourceView, frame); v != nil {
			return v
		}
	}
	input := r.texture(textureDesc{width: d.width, height: d.height, format: rgba16Float, bind: bindResource}, nil)
	if input == nil {
		return nil
	}
	defer input.close()
	r.context.call(copyResource, uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(frame)))
	return r.view(createShaderResourceView, input)
}

func (r *renderer) render(frame *object, d textureDesc, s screen, dst []byte, stride int) bool {
	size := s.size()
	if s.white <= 0 || s.width != d.width || s.height != d.height || d.format != rgba16Float ||
		size.X <= 0 || size.Y <= 0 || stride < 4*size.X || len(dst) < (size.Y-1)*stride+size.X*4 {
		return false
	}

	input := r.inputView(frame, d)
	defer input.close()
	output := r.texture(textureDesc{width: uint32(size.X), height: uint32(size.Y), format: rgba8UNorm, bind: bindUnordered}, nil)
	defer output.close()
	peak := r.texture(textureDesc{width: 1, height: 1, format: r32Uint, bind: bindUnordered}, nil)
	defer peak.close()
	outView := r.view(createUnorderedAccessView, output)
	defer outView.close()
	peakView := r.view(createUnorderedAccessView, peak)
	defer peakView.close()
	settings := r.constants(s)
	defer settings.close()
	if input == nil || outView == nil || peakView == nil || settings == nil {
		return false
	}

	// No bound texture may keep the desktop alive on the cached context.
	ctx := r.context
	defer ctx.call(clearState)
	var zero [4]uint32
	ctx.call(clearUnorderedAccessViewUint, uintptr(unsafe.Pointer(peakView)), uintptr(unsafe.Pointer(&zero[0])))
	ctx.call(csSetShaderResources, 0, 1, uintptr(unsafe.Pointer(&input)))
	views := [2]*object{outView, peakView}
	ctx.call(csSetUnorderedAccessViews, 0, 2, uintptr(unsafe.Pointer(&views[0])), 0)
	ctx.call(csSetConstantBuffers, 0, 1, uintptr(unsafe.Pointer(&settings)))
	for _, shader := range []*object{r.measure, r.convert} {
		ctx.call(csSetShader, uintptr(unsafe.Pointer(shader)), 0, 0)
		ctx.call(dispatch, uintptr((s.width+15)/16), uintptr((s.height+15)/16), 1)
	}
	return r.readback(output, size, dst, stride)
}

func (r *renderer) readback(output *object, size image.Point, dst []byte, stride int) bool {
	staging := r.texture(textureDesc{width: uint32(size.X), height: uint32(size.Y), format: rgba8UNorm,
		usage: usageStaging, cpu: cpuRead}, nil)
	if staging == nil {
		return false
	}
	defer staging.close()
	ctx := r.context
	ctx.call(copyResource, uintptr(unsafe.Pointer(staging)), uintptr(unsafe.Pointer(output)))
	var mapped struct {
		data                 unsafe.Pointer
		rowPitch, depthPitch uint32
	}
	if int32(ctx.call(mapResource, uintptr(unsafe.Pointer(staging)), 0, mapRead, 0, uintptr(unsafe.Pointer(&mapped)))) < 0 {
		return false
	}
	defer ctx.call(unmapResource, uintptr(unsafe.Pointer(staging)), 0)
	row := 4 * size.X
	if mapped.data == nil || int(mapped.rowPitch) < row {
		return false
	}
	for y := range size.Y {
		src := unsafe.Add(mapped.data, y*int(mapped.rowPitch))
		copy(dst[y*stride:][:row], unsafe.Slice((*byte)(src), row))
	}
	return true
}
