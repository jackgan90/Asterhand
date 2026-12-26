//go:build windows

package quickinput

// Win32 window messages, styles, flags, and surface timers used by quickinput.
const (
	// Window messages (WM_*).
	wmDestroy          = 0x0002
	wmSize             = 0x0005
	wmActivate         = 0x0006
	wmSetFocus         = 0x0007
	wmKillFocus        = 0x0008
	wmPaint            = 0x000f
	wmClose            = 0x0010
	wmEraseBkgnd       = 0x0014
	wmSettingChange    = 0x001a
	wmActivateApp      = 0x001c
	wmMouseActivate    = 0x0021
	wmGetMinMaxInfo    = 0x0024
	wmNotify           = 0x004e
	wmContextMenu      = 0x007b
	wmDisplayChange    = 0x007e
	wmSetIcon          = 0x0080
	wmNCCalcSize       = 0x0083
	wmNCLButtonDblClk  = 0x00a3
	wmNCRButtonUp      = 0x00a5
	wmKeyDown          = 0x0100
	wmSysCommand       = 0x0112
	wmTimer            = 0x0113
	wmMouseMove        = 0x0200
	wmLButtonDown      = 0x0201
	wmLButtonUp        = 0x0202
	wmRButtonDown      = 0x0204
	wmRButtonUp        = 0x0205
	wmMouseWheel       = 0x020a
	wmSizing           = 0x0214
	wmCaptureChanged   = 0x0215
	wmPowerBroadcast   = 0x0218
	wmExitSizeMove     = 0x0232
	wmWTSSessionChange = 0x02b1
	wmDPIChanged       = 0x02e0
	wmSurfaceCommand   = 0x8021 // WM_APP + 0x21

	// Surface timer IDs (capture focus check IDs start at 100+).
	timerSurfaceClose        = 70
	timerNotificationAnimate = 71
	timerNotificationReveal  = 72

	// Message parameters and return values.
	sizeMinimized             = 1
	maNoActivate              = 3
	pbtAPMSuspend             = 4
	pbtAPMResumeSuspend       = 7
	pbtAPMResumeAutomatic     = 18
	spiSetWorkArea            = 0x002f
	spiGetClientAreaAnimation = 0x1042
	spiGetMessageDuration     = 0x2016
	scSize                    = 0xf000
	scMoveDrag                = 0xf012 // SC_MOVE | HTCAPTION
	scMaximize                = 0xf030
	scMask                    = 0xfff0
	cdnInitDone               = -601

	// Window styles (WS_*, WS_EX_*).
	wsPopup                 = 0x80000000
	wsSysMenu               = 0x00080000
	wsThickFrame            = 0x00040000
	wsMinimizeBox           = 0x00020000
	wsOverlappedWindow      = 0x00cf0000
	wsExTopmost             = 0x00000008
	wsExTransparent         = 0x00000020
	wsExToolWindow          = 0x00000080
	wsExAppWindow           = 0x00040000
	wsExLayered             = 0x00080000
	wsExNoRedirectionBitmap = 0x00200000
	wsExNoActivate          = 0x08000000

	// SetWindowPos flags (SWP_*) and Z-order sentinels.
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoZOrder      = 0x0004
	swpNoActivate    = 0x0010
	swpFrameChanged  = 0x0020
	swpShowWindow    = 0x0040
	swpNoOwnerZOrder = 0x0200
	hwndTop          = 0
	hwndBottom       = 1
	hwndTopmost      = ^uintptr(0)
	hwndNoTopmost    = ^uintptr(1)

	// Window long indices and layered/display attributes.
	gwlStyle              = ^uintptr(15)
	gwlExStyle            = ^uintptr(19)
	lwaAlpha              = 2
	wdaExcludeFromCapture = 0x11

	// Common file dialog flags (OFN_*).
	ofnOverwritePrompt = 0x00000002
	ofnHideReadOnly    = 0x00000004
	ofnNoChangeDir     = 0x00000008
	ofnEnableHook      = 0x00000020
	ofnPathMustExist   = 0x00000800
	ofnFileMustExist   = 0x00001000
	ofnExplorer        = 0x00080000
	ofnDontAddToRecent = 0x02000000

	// Clipboard and global memory constants.
	gmemMoveable  = 0x0002
	cfDIB         = 8
	cfUnicodeText = 13
	cfHDrop       = 15

	// Menu, message box, GDI, and virtual key constants.
	mfPopup               = 0x0010
	mfSeparator           = 0x0800
	tpmRightButton        = 0x0002
	tpmReturnCmd          = 0x0100
	mbYesNo               = 0x0004
	mbIconWarning         = 0x0030
	mbTopmost             = 0x00040000
	idYes                 = 6
	srcCopy               = 0x00cc0020
	captureBlt            = 0x40000000
	dtCenter              = 0x0001
	dtWordBreak           = 0x0010
	dtCalcRect            = 0x0400
	vkTab                 = 0x09
	vkAlt                 = 0x12
	vkEscape              = 0x1b
	vkLWin                = 0x5b
	vkRWin                = 0x5c
	keyStateDown          = 0x8000
	keyStateDownOrPressed = 0x8001
)
