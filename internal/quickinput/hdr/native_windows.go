//go:build windows

// Package hdr captures HDR outputs for the interactive screenshot host.
// Devices belong to the host's serial command loop. No duplication session
// or texture containing desktop pixels can be reused by another request.
package hdr

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/wincom"
	"golang.org/x/sys/windows"
)

// Vtable slots include the inherited interfaces, as declared in the Windows
// SDK's dxgi1_6.h, d3d11.h and d3dcommon.h. HRESULT, void and pointer-returning
// methods must not all be interpreted as HRESULTs.
type object struct{ vtable *[115]uintptr }

const (
	queryInterface = int(wincom.SlotQueryInterface)

	// IDXGIFactory1, IDXGIAdapter1, IDXGIOutput6, IDXGIOutputDuplication
	enumAdapters1    = 12
	enumOutputs      = 7
	getOutputDesc1   = 27
	duplicateOutput1 = 26
	acquireNextFrame = 8
	releaseFrame     = 14

	// ID3D11Device
	createBuffer              = 3
	createTexture2D           = 5
	createShaderResourceView  = 7
	createUnorderedAccessView = 8
	createComputeShader       = 18
	getDeviceRemovedReason    = 39

	// ID3D11DeviceContext
	mapResource                  = 14
	unmapResource                = 15
	dispatch                     = 41
	copyResource                 = 47
	clearUnorderedAccessViewUint = 51
	csSetShaderResources         = 67
	csSetUnorderedAccessViews    = 68
	csSetShader                  = 69
	csSetConstantBuffers         = 71
	clearState                   = 110
	flush                        = 111

	// ID3D11Texture2D and ID3DBlob
	getTextureDesc   = 10
	getBufferPointer = 3
	getBufferSize    = 4
)

// Native out-pointers must stay alive and at a stable address across the
// variadic wrapper, even if the Go stack grows before SyscallN.
//
//go:uintptrescapes
func (o *object) call(slot int, args ...uintptr) uintptr {
	return wincom.Call(uintptr(unsafe.Pointer(o)), uintptr(slot), args...)
}

func (o *object) close() {
	if o != nil {
		wincom.Release(uintptr(unsafe.Pointer(o)))
	}
}

func (o *object) query(iid *windows.GUID) *object {
	var result *object
	if int32(o.call(queryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)))) < 0 {
		return nil
	}
	return result
}

var (
	factoryID = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	outputID  = windows.GUID{Data1: 0x068346e8, Data2: 0xaaec, Data3: 0x4b84, Data4: [8]byte{0xad, 0xd7, 0x13, 0x7f, 0x51, 0x3f, 0x77, 0xa1}}
	textureID = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}

	createFactory = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	createDevice  = windows.NewLazySystemDLL("d3d11.dll").NewProc("D3D11CreateDevice")
	compileShader = windows.NewLazySystemDLL("d3dcompiler_47.dll").NewProc("D3DCompile")
)
