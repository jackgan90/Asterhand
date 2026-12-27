//go:build windows

package webviewhost

import "golang.org/x/sys/windows"

// Shared Win32 system DLL handles for desktop GUI surfaces.
var (
	User32DLL   = windows.NewLazySystemDLL("user32.dll")
	Ole32DLL    = windows.NewLazySystemDLL("ole32.dll")
	DwmDLL      = windows.NewLazySystemDLL("dwmapi.dll")
	Gdi32DLL    = windows.NewLazySystemDLL("gdi32.dll")
	Kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")
	Comdlg32DLL = windows.NewLazySystemDLL("comdlg32.dll")
	WtsDLL      = windows.NewLazySystemDLL("wtsapi32.dll")
	ShcoreDLL   = windows.NewLazySystemDLL("shcore.dll")
	ShlwapiDLL  = windows.NewLazySystemDLL("shlwapi.dll")
)

// Win32 window messages, styles, flags, and surface timers.
const (
	// Window messages (WM_*).
	WmDestroy          = 0x0002
	WmSize             = 0x0005
	WmActivate         = 0x0006
	WmSetFocus         = 0x0007
	WmKillFocus        = 0x0008
	WmPaint            = 0x000f
	WmClose            = 0x0010
	WmEraseBkgnd       = 0x0014
	WmSettingChange    = 0x001a
	WmActivateApp      = 0x001c
	WmMouseActivate    = 0x0021
	WmGetMinMaxInfo    = 0x0024
	WmNotify           = 0x004e
	WmContextMenu      = 0x007b
	WmDisplayChange    = 0x007e
	WmSetIcon          = 0x0080
	WmNCCalcSize       = 0x0083
	WmNCActivate       = 0x0086
	WmNCLButtonDblClk  = 0x00a3
	WmNCRButtonUp      = 0x00a5
	WmKeyDown          = 0x0100
	WmSysCommand       = 0x0112
	WmTimer            = 0x0113
	WmMouseMove        = 0x0200
	WmLButtonDown      = 0x0201
	WmLButtonUp        = 0x0202
	WmRButtonDown      = 0x0204
	WmRButtonUp        = 0x0205
	WmMouseWheel       = 0x020a
	WmSizing           = 0x0214
	WmCaptureChanged   = 0x0215
	WmPowerBroadcast   = 0x0218
	WmExitSizeMove     = 0x0232
	WmWTSSessionChange = 0x02b1
	WmDPIChanged       = 0x02e0
	WmSurfaceCommand   = 0x8021 // WM_APP + 0x21

	// Surface timer IDs (capture focus check IDs start at 100+).
	TimerSurfaceClose        = 70
	TimerNotificationAnimate = 71
	TimerNotificationReveal  = 72

	// Message parameters and return values.
	SizeMinimized             = 1
	MaNoActivate              = 3
	PbtAPMSuspend             = 4
	PbtAPMResumeSuspend       = 7
	PbtAPMResumeAutomatic     = 18
	SpiSetWorkArea            = 0x002f
	SpiGetClientAreaAnimation = 0x1042
	SpiGetMessageDuration     = 0x2016
	ScSize                    = 0xf000
	ScMoveDrag                = 0xf012 // SC_MOVE | HTCAPTION
	ScMaximize                = 0xf030
	ScMask                    = 0xfff0
	CdnInitDone               = -601

	// Window styles (WS_*, WS_EX_*).
	WsPopup                 = 0x80000000
	WsSysMenu               = 0x00080000
	WsThickFrame            = 0x00040000
	WsMinimizeBox           = 0x00020000
	WsOverlappedWindow      = 0x00cf0000
	WsExTopmost             = 0x00000008
	WsExTransparent         = 0x00000020
	WsExToolWindow          = 0x00000080
	WsExAppWindow           = 0x00040000
	WsExLayered             = 0x00080000
	WsExNoRedirectionBitmap = 0x00200000
	WsExNoActivate          = 0x08000000

	// SetWindowPos flags (SWP_*) and Z-order sentinels.
	SwpNoSize        = 0x0001
	SwpNoMove        = 0x0002
	SwpNoZOrder      = 0x0004
	SwpNoActivate    = 0x0010
	SwpFrameChanged  = 0x0020
	SwpShowWindow    = 0x0040
	SwpNoOwnerZOrder = 0x0200
	HwndTop          = 0
	HwndBottom       = 1
	HwndTopmost      = ^uintptr(0)
	HwndNoTopmost    = ^uintptr(1)

	// Window long indices and layered/display attributes.
	GwlStyle              = ^uintptr(15)
	GwlExStyle            = ^uintptr(19)
	LwaAlpha              = 2
	WdaExcludeFromCapture = 0x11

	// Common file dialog flags (OFN_*).
	OfnOverwritePrompt = 0x00000002
	OfnHideReadOnly    = 0x00000004
	OfnNoChangeDir     = 0x00000008
	OfnEnableHook      = 0x00000020
	OfnPathMustExist   = 0x00000800
	OfnFileMustExist   = 0x00001000
	OfnExplorer        = 0x00080000
	OfnDontAddToRecent = 0x02000000

	// Clipboard and global memory constants.
	GmemMoveable  = 0x0002
	CfDIB         = 8
	CfUnicodeText = 13
	CfHDrop       = 15

	// Menu, message box, GDI, and virtual key constants.
	MfPopup               = 0x0010
	MfSeparator           = 0x0800
	TpmRightButton        = 0x0002
	TpmReturnCmd          = 0x0100
	MbYesNo               = 0x0004
	MbIconWarning         = 0x0030
	MbTopmost             = 0x00040000
	IdYes                 = 6
	SrcCopy               = 0x00cc0020
	CaptureBlt            = 0x40000000
	DtCenter              = 0x0001
	DtWordBreak           = 0x0010
	DtCalcRect            = 0x0400
	VkTab                 = 0x09
	VkAlt                 = 0x12
	VkEscape              = 0x1b
	VkLWin                = 0x5b
	VkRWin                = 0x5c
	KeyStateDown          = 0x8000
	KeyStateDownOrPressed = 0x8001
)

// Native Win32 ABI structs shared by STA surfaces and auxiliary native windows.
type NativePoint struct{ X, Y int32 }
type NativeRect = WindowBounds
type NativeMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          NativePoint
	Private        uint32
}
type NativeWindowClass struct {
	Size, Style                        uint32
	Procedure                          uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}
type PaintStruct struct {
	DC              uintptr
	Erase           int32
	Rect            NativeRect
	Restore, Update int32
	Reserved        [32]byte
}
