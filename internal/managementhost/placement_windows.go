//go:build windows

package managementhost

import (
	"encoding/json"
	"unsafe"

	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

func placementMonitor(name string) wv.Monitor {
	m, _ := wv.MonitorDetails(wv.ForegroundMonitor())
	if name == "" || m.Name == name {
		return m
	}
	// Enumerate displays only to restore a known monitor. A removed monitor
	// falls back to the activation display, with the rectangle clamped below.
	dst := &monitorSearch{name: name}
	wv.User32DLL.NewProc("EnumDisplayMonitors").Call(0, 0, findDisplay, uintptr(unsafe.Pointer(dst)))
	if dst.found.Name != "" {
		return dst.found
	}
	return m
}

type monitorSearch struct {
	name  string
	found wv.Monitor
}

var findDisplay = windows.NewCallback(func(handle, _, _, data uintptr) uintptr {
	var dst *monitorSearch
	*(*uintptr)(unsafe.Pointer(&dst)) = data
	if m, ok := wv.MonitorDetails(handle); ok && m.Name == dst.name {
		dst.found = m
		return 0
	}
	return 1
})

func (r *role) InitialBounds() wv.WindowBounds {
	p := r.init.Placement
	m := placementMonitor(p.Monitor)
	return initialBounds(m, p)
}

// Round both conversions so persisted DIPs survive repeated reopenings at
// fractional display scales, including offsets on a monitor left of primary.
func scalePlacement(value int32, from, to uint32) int32 {
	if from == 0 || to == 0 {
		return value
	}
	product := int64(value) * int64(to)
	half := int64(from) / 2
	if product < 0 {
		half = -half
	}
	return int32((product + half) / int64(from))
}

func initialBounds(m wv.Monitor, p ipc.Placement) wv.WindowBounds {
	work := m.Work
	w, h := work.Right-work.Left, work.Bottom-work.Top
	if w <= 0 || h <= 0 {
		return wv.WindowBounds{Right: 1280, Bottom: 820}
	}
	pixels := func(dip int32) int32 { return scalePlacement(dip, wv.BaseDPI, m.DPI) }
	width, height := min(pixels(1280), w*9/10), min(pixels(820), h*9/10)
	saved := p.Width > 0 && p.Height > 0
	if saved {
		width = pixels(p.Width)
		height = pixels(p.Height)
	}
	width = min(w, max(width, pixels(880)))
	height = min(h, max(height, pixels(600)))
	x, y := (w-width)/2, (h-height)/2
	if saved && p.Monitor == m.Name {
		x = min(w-width, max(0, pixels(p.X)))
		y = min(h-height, max(0, pixels(p.Y)))
	}
	left, top := work.Left+x, work.Top+y
	return wv.WindowBounds{Left: left, Top: top, Right: left + width, Bottom: top + height}
}

func (r *role) show(s *wv.Surface) {
	if !r.shown {
		s.SetPreviousForeground(foregroundWindow())
		r.shown = true
		r.remember(s)
		cmd := uintptr(5) // SW_SHOW
		if r.init.Placement.Maximized {
			cmd = 3
		}
		s.ShowContent(true)
		wv.User32DLL.NewProc("ShowWindow").Call(s.HWND(), cmd)
	} else if r.minimized {
		s.ShowContent(true)
		wv.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 9) // SW_RESTORE
	}
	s.ActivateForeground()
}

func foregroundWindow() uintptr {
	h, _, _ := wv.User32DLL.NewProc("GetForegroundWindow").Call()
	return h
}

func (r *role) remember(s *wv.Surface) {
	if !r.shown || r.minimized {
		return
	}
	zoomed, _, _ := wv.User32DLL.NewProc("IsZoomed").Call(s.HWND())
	r.restore.Maximized = zoomed != 0
	if zoomed != 0 {
		return
	}
	var rect wv.NativeRect
	wv.User32DLL.NewProc("GetWindowRect").Call(s.HWND(), uintptr(unsafe.Pointer(&rect)))
	handle, _, _ := wv.User32DLL.NewProc("MonitorFromWindow").Call(s.HWND(), 2)
	if m, ok := wv.MonitorDetails(handle); ok {
		r.restore = savedPlacement(m, rect, r.restore.Layout)
	}
}

func savedPlacement(m wv.Monitor, rect wv.WindowBounds, layout ipc.Layout) ipc.Placement {
	dip := func(pixels int32) int32 { return scalePlacement(pixels, m.DPI, wv.BaseDPI) }
	return ipc.Placement{
		Layout: layout, Monitor: m.Name, X: dip(rect.Left - m.Work.Left), Y: dip(rect.Top - m.Work.Top),
		Width: dip(rect.Right - rect.Left), Height: dip(rect.Bottom - rect.Top),
	}
}

func (r *role) HandleWindowEvent(s *wv.Surface, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	if !s.Closing() && r.shown {
		switch msg {
		case wv.WmSize:
			r.minimized = w == wv.SizeMinimized
			s.ShowContent(!r.minimized)
			wasMaximized := r.restore.Maximized
			r.remember(s)
			if wasMaximized != r.restore.Maximized {
				_ = s.PostJSON(map[string]any{"kind": "window_state", "maximized": r.restore.Maximized})
			}
		case wv.WmExitSizeMove:
			r.remember(s)
		}
	}
	return wv.DefaultWindowEvent(hwnd, msg, w, l)
}

// Capture the initiating monitor before the asynchronous command reaches
// the node. The foreground window may have changed by the time the log opens.
func withLogAnchor(hwnd uintptr, m ipc.Message) ipc.Message {
	handle, _, _ := wv.User32DLL.NewProc("MonitorFromWindow").Call(hwnd, 2)
	info, ok := wv.MonitorDetails(handle)
	if !ok {
		return m
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(m.Payload, &args) != nil || args == nil {
		return m
	}
	rect := info.Work
	args["anchor"], _ = json.Marshal(map[string]int32{"x": rect.Left + (rect.Right-rect.Left)/2, "y": rect.Top + (rect.Bottom-rect.Top)/2})
	m.Payload, _ = json.Marshal(args)
	return m
}
