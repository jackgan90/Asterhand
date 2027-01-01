//go:build windows

package webviewhost

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

type customWindowRole struct {
	stubTestRole
	private bool
}

func (r customWindowRole) WindowStyles() (uintptr, uintptr) { return WsOverlappedWindow, WsExAppWindow }
func (r customWindowRole) ProfileName() string              { return "TestProfile" }
func (r customWindowRole) InPrivate() bool                  { return r.private }
func (r customWindowRole) WindowClass() string              { return "Asterhand.Test.CustomWindow" }
func (r customWindowRole) InitialBounds() WindowBounds      { return WindowBounds{60, 50, 1060, 750} }
func (r customWindowRole) AppUserModelID() string           { return "Asterhand.Test.CustomWindow" }
func (r customWindowRole) MessageLimit() int                { return 2 << 20 }
func (r customWindowRole) FramelessWindow() FramelessConfig { return FramelessConfig{40, 880, 600} }

func TestSurfaceOptionalProfileAndLimits(t *testing.T) {
	var private uintptr
	var name string
	options := &ComRef{Table: new([128]uintptr)}
	options.Table[4] = windows.NewCallback(func(_ uintptr, value *uint16) uintptr {
		name = windows.UTF16PtrToString(value)
		return 0
	})
	options.Table[6] = windows.NewCallback(func(_, value uintptr) uintptr {
		private = value
		return 0
	})
	for _, tc := range []struct {
		role    SurfaceRole
		limit   int
		profile string
		private uintptr
	}{
		{stubTestRole{}, 128 << 10, "AsterhandQuickInput", 1},
		{customWindowRole{}, 2 << 20, "TestProfile", 0},
		{customWindowRole{private: true}, 2 << 20, "TestProfile", 1},
	} {
		s := NewSurface(Options{Role: tc.role})
		if err := s.configureProfile(options); err != nil {
			t.Fatal(err)
		}
		if name != tc.profile || private != tc.private || s.messageLimit() != tc.limit {
			t.Fatalf("%T profile=%q private=%d limit=%d", tc.role, name, private, s.messageLimit())
		}
	}
}

// Verify the real shell property store and first nonclient calculation on a
// hidden HWND. No interactive render session or WebView2 runtime is required.
func TestCustomWindowIdentityAndClient(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := Ole32DLL.NewProc("CoInitializeEx").Call(0, 2); int32(hr) < 0 {
		t.Fatalf("STA: %#x", hr)
	}
	defer Ole32DLL.NewProc("CoUninitialize").Call()
	role := customWindowRole{private: true}
	s := NewSurface(Options{Role: role})
	if err := s.createWindow(); err != nil {
		t.Fatal(err)
	}
	defer s.dispose()
	var name [256]uint16
	User32DLL.NewProc("GetClassNameW").Call(s.HWND(), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	if windows.UTF16ToString(name[:]) != role.WindowClass() {
		t.Fatalf("unexpected class: %s", windows.UTF16ToString(name[:]))
	}
	var bounds NativeRect
	User32DLL.NewProc("GetWindowRect").Call(s.HWND(), uintptr(unsafe.Pointer(&bounds)))
	client := clientBounds(s.HWND())
	if bounds != role.InitialBounds() || client.Right != bounds.Right-bounds.Left || client.Bottom != bounds.Bottom-bounds.Top {
		t.Fatalf("outer=%+v client=%+v", bounds, client)
	}
	store, err := windowPropertyStore(s.HWND())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Release()
	var value propertyString
	if err := store.Call(PropStoreGetValue, uintptr(unsafe.Pointer(&appIDKey)), uintptr(unsafe.Pointer(&value))); err != nil {
		t.Fatal(err)
	}
	defer Ole32DLL.NewProc("PropVariantClear").Call(uintptr(unsafe.Pointer(&value)))
	if value.Type != 31 || windows.UTF16PtrToString(value.Value) != role.AppUserModelID() {
		t.Fatalf("invalid AppUserModelID variant=%d", value.Type)
	}
	if s.WindowAction("open") {
		t.Fatal("unrecognized window command accepted")
	}
	checkNativeHitRegion(t, s, bounds)
}

func TestFramelessHitsAndMaximizedClient(t *testing.T) {
	work := WindowBounds{-1920, 40, 0, 1080}
	if got := maximizedClient(WindowBounds{-1932, 28, 12, 1092}, work); got != work {
		t.Fatalf("maximized client=%+v, want %+v", got, work)
	}
	if p := messagePoint(0xfffafff5); p.X != -11 || p.Y != -6 {
		t.Fatalf("negative screen position: %+v", p)
	}
	cfg := customWindowRole{}.FramelessWindow()
	for _, dpi := range []uint32{96, 120, 144} {
		area := NativeRect{Right: Scaled(1000, dpi), Bottom: Scaled(700, dpi)}
		for _, tc := range []struct {
			x, y   int32
			zoomed bool
			hit    uintptr
		}{
			{1, 1, false, htTopLeft}, {1, 699, false, htBottomLeft},
			{999, 1, false, htTopRight}, {999, 699, false, htBottomRight},
			{1, 100, false, htLeft}, {999, 100, false, htRight},
			{100, 1, false, htTop}, {100, 699, false, htBottom},
			{1, 1, true, HtClient}, {999, 699, true, HtClient},
			{930, 20, false, HtMaxButton}, {930, 1, true, HtMaxButton},
			{890, 20, false, HtClient}, {980, 20, false, HtClient},
			{930, 41, false, HtClient}, {930, 1, false, htTop},
		} {
			p := NativePoint{Scaled(tc.x, dpi), Scaled(tc.y, dpi)}
			if hit := cfg.hitTest(area, p, dpi, tc.zoomed); hit != tc.hit {
				t.Errorf("DPI=%d point=%v zoomed=%v hit=%d want=%d", dpi, p, tc.zoomed, hit, tc.hit)
			}
		}
	}
}

func checkNativeHitRegion(t *testing.T, s *Surface, bounds NativeRect) {
	t.Helper()
	if err := s.createHitWindow(); err != nil {
		t.Fatal(err)
	}
	region := rectRegion(NativeRect{})
	defer Gdi32DLL.NewProc("DeleteObject").Call(region)
	if ok, _, err := User32DLL.NewProc("GetWindowRgn").Call(s.hitWindow, region); ok == 0 {
		t.Fatal(err)
	}
	dpi := windowDPI(s.HWND())
	width := bounds.Right - bounds.Left
	for _, tc := range []struct {
		p    NativePoint
		want uintptr
	}{
		{NativePoint{width - Scaled(69, dpi), Scaled(20, dpi)}, HtMaxButton},
		{NativePoint{1, 1}, htTopLeft},
		{NativePoint{width - Scaled(23, dpi), Scaled(20, dpi)}, HtClient},
		{NativePoint{width / 2, (bounds.Bottom - bounds.Top) / 2}, HtClient},
	} {
		inside, _, _ := Gdi32DLL.NewProc("PtInRegion").Call(region, uintptr(tc.p.X), uintptr(tc.p.Y))
		if (inside != 0) != (tc.want != HtClient) {
			t.Errorf("native child coverage at %v: %d", tc.p, inside)
		}
		pos := uintptr(uint16(bounds.Left+tc.p.X)) | uintptr(uint16(bounds.Top+tc.p.Y))<<16
		hit, _, _ := User32DLL.NewProc("SendMessageW").Call(s.hitWindow, WmNCHitTest, 0, pos)
		if hit != tc.want {
			t.Errorf("native child hit at %v: %d, want %d", tc.p, hit, tc.want)
		}
	}
}
