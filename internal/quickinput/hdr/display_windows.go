//go:build windows

package hdr

import (
	"image"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	configSizes = user32.NewProc("GetDisplayConfigBufferSizes")
	queryConfig = user32.NewProc("QueryDisplayConfig")
	deviceInfo  = user32.NewProc("DisplayConfigGetDeviceInfo")
)

// DISPLAYCONFIG_PATH_INFO has DWORD alignment, including both LUIDs.
// Only the source and target identifiers are needed for the device queries.
type endpoint struct {
	adapter [2]uint32
	id      uint32
}
type displayPath struct {
	source endpoint
	_      [2]uint32
	target endpoint
	_      [10]uint32
}

type deviceHeader struct {
	kind, size uint32
	device     endpoint
}

type displaySettings struct {
	adapter [2]uint32
	white   float32 // Windows SDR reference white, in scRGB units (1 = 80 nits).
}

func activePaths() []displayPath {
	const onlyActive = 2
	var paths, modes uint32
	if configSizes.Find() != nil || queryConfig.Find() != nil || deviceInfo.Find() != nil {
		return nil
	}
	rc, _, _ := configSizes.Call(onlyActive, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&modes)))
	if rc != 0 || paths == 0 || modes == 0 || paths > 1024 || modes > 4096 {
		return nil
	}
	p := make([]displayPath, paths)
	m := make([][8]uint64, modes) // opaque DISPLAYCONFIG_MODE_INFO
	rc, _, _ = queryConfig.Call(onlyActive, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&p[0])),
		uintptr(unsafe.Pointer(&modes)), uintptr(unsafe.Pointer(&m[0])), 0)
	if rc != 0 {
		return nil
	}
	return p[:paths]
}

func settingsForPath(path displayPath) (string, displaySettings) {
	const (
		getSourceName        = 1
		getAdvancedColor     = 9
		getSDRWhite          = 11
		advancedColorEnabled = 2
	)
	var color struct {
		header                deviceHeader
		flags, encoding, bits uint32
	}
	color.header = deviceHeader{getAdvancedColor, uint32(unsafe.Sizeof(color)), path.target}
	rc, _, _ := deviceInfo.Call(uintptr(unsafe.Pointer(&color)))
	if rc != 0 || color.flags&advancedColorEnabled == 0 {
		return "", displaySettings{}
	}

	var level struct {
		header deviceHeader
		white  uint32
	}
	level.header = deviceHeader{getSDRWhite, uint32(unsafe.Sizeof(level)), path.target}
	rc, _, _ = deviceInfo.Call(uintptr(unsafe.Pointer(&level)))
	if rc != 0 || level.white == 0 {
		return "", displaySettings{}
	}

	var source struct {
		header deviceHeader
		name   [32]uint16
	}
	source.header = deviceHeader{getSourceName, uint32(unsafe.Sizeof(source)), path.source}
	rc, _, _ = deviceInfo.Call(uintptr(unsafe.Pointer(&source)))
	if rc != 0 {
		return "", displaySettings{}
	}
	return windows.UTF16ToString(source.name[:]), displaySettings{path.source.adapter, float32(level.white) / 1000}
}

// DXGI_OUTPUT_DESC1. The last fields contain chromaticities and luminances,
// not the user-configured SDR white level.
type outputDesc struct {
	name                     [32]uint16
	left, top, right, bottom int32
	attached, rotation       uint32
	monitor                  uintptr
	bits, colorSpace         uint32
	_                        [11]float32
}

const (
	rotateIdentity = 1
	rotate90       = 2
	rotate180      = 3
	rotate270      = 4
)

func (d outputDesc) matches(rects []image.Rectangle) (image.Rectangle, bool) {
	const hdr10 = 12 // DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020
	rect := image.Rect(int(d.left), int(d.top), int(d.right), int(d.bottom))
	return rect, d.attached != 0 && d.colorSpace == hdr10 && d.rotation >= rotateIdentity && d.rotation <= rotate270 && slices.Contains(rects, rect)
}

// Cache holds only reusable device state. Output geometry and brightness
// are resolved afresh even when the physical display layout hasn't changed.
type Cache struct {
	devices map[[2]uint32]*renderer
}

func (c *Cache) Close() {
	for _, r := range c.devices {
		r.close()
	}
	c.devices = nil
}

type Output struct {
	output   *object
	renderer *renderer
	rect     image.Rectangle
	rotation uint32
	white    float32
}

type Outputs map[image.Rectangle]*Output

func (outputs Outputs) Close() {
	for _, m := range outputs {
		m.output.close()
	}
	clear(outputs)
}

// Prepare runs before window enumeration so that first-use driver and
// shader startup cannot delay the pixels relative to the window snapshot.
func (c *Cache) Prepare(rects []image.Rectangle) Outputs {
	settings := make(map[string]displaySettings)
	for _, path := range activePaths() {
		if name, s := settingsForPath(path); name != "" {
			settings[name] = s
		}
	}
	if len(settings) == 0 || createFactory.Find() != nil {
		c.Close()
		return nil
	}
	var factory *object
	hr, _, _ := createFactory.Call(uintptr(unsafe.Pointer(&factoryID)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 {
		c.Close()
		return nil
	}
	defer factory.close()

	outputs := make(Outputs)
	active := make(map[[2]uint32]*renderer)
	for i := uintptr(0); ; i++ {
		var adapter *object
		if int32(factory.call(enumAdapters1, i, uintptr(unsafe.Pointer(&adapter)))) < 0 {
			break
		}
		for j := uintptr(0); ; j++ {
			var base *object
			if int32(adapter.call(enumOutputs, j, uintptr(unsafe.Pointer(&base)))) < 0 {
				break
			}
			output := base.query(&outputID)
			base.close()
			if output == nil {
				continue
			}
			var d outputDesc
			hr := output.call(getOutputDesc1, uintptr(unsafe.Pointer(&d)))
			s, ok := settings[windows.UTF16ToString(d.name[:])]
			rect, match := d.matches(rects)
			if int32(hr) < 0 || !ok || !match || outputs[rect] != nil {
				output.close()
				continue
			}
			r := active[s.adapter]
			if r == nil {
				r = c.devices[s.adapter]
				if r == nil || int32(r.device.call(getDeviceRemovedReason)) < 0 {
					r = newRenderer(adapter)
				}
			}
			if r == nil {
				output.close()
				continue
			}
			active[s.adapter] = r
			outputs[rect] = &Output{output, r, rect, d.rotation, s.white}
		}
		adapter.close()
	}
	for id, r := range c.devices {
		if active[id] != r {
			r.close()
		}
	}
	c.devices = active
	return outputs
}
