//go:build windows

package devtool

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/platform/wincom"
	"golang.org/x/sys/windows"
)

const (
	clsctxInprocAndLocal = 0x1 | 0x4
	swcDesktop           = 8
	swfoNeedDispatch     = 1
	swHide               = 0
	uoiFlags             = 1
	wsfVisible           = 0x0001
	stillActive          = 259
	vtEmpty              = 0
	vtI4                 = 3
	vtBSTR               = 8
	dispatchMethod       = 1
	localeUserDefault    = 0x0400

	// IDispatch slots (after IUnknown [0..2]).
	slotDispatchGetIDsOfNames = 5
	slotDispatchInvoke        = 6

	// IShellWindows inherits IDispatch [0..6], followed by 8 methods [7..14].
	slotShellWindowsFindWindowSW = 15

	// IServiceProvider inherits IUnknown [0..2].
	slotServiceProviderQueryService = 3

	// IShellBrowser inherits IOleWindow [0..4] + 10 methods [5..14].
	slotShellBrowserQueryActiveShellView = 15

	// IShellView inherits IOleWindow [0..4] + 10 methods [5..14].
	slotShellViewGetItemObject = 15

	// IShellFolderViewDual inherits IDispatch [0..6].
	slotShellFolderViewDualGetApplication = 7
)

var (
	kernel32DLL                 = windows.NewLazySystemDLL("kernel32.dll")
	user32DLL                   = windows.NewLazySystemDLL("user32.dll")
	ole32DLL                    = windows.NewLazySystemDLL("ole32.dll")
	oleaut32DLL                 = windows.NewLazySystemDLL("oleaut32.dll")
	procIsProcessInJob          = kernel32DLL.NewProc("IsProcessInJob")
	procGetProcessWindowStation = user32DLL.NewProc("GetProcessWindowStation")
	procGetUserObjectInfoW      = user32DLL.NewProc("GetUserObjectInformationW")
	procGetShellWindow          = user32DLL.NewProc("GetShellWindow")
	procGetWindowThreadProcID   = user32DLL.NewProc("GetWindowThreadProcessId")
	procCoCreateInstance        = ole32DLL.NewProc("CoCreateInstance")
	procSysAllocString          = oleaut32DLL.NewProc("SysAllocString")
	procSysFreeString           = oleaut32DLL.NewProc("SysFreeString")
)

type userObjectFlags struct {
	inherit  int32
	reserved int32
	flags    uint32
}

type comObj struct {
	vtbl *[64]uintptr
}

type comVariant struct {
	vt         uint16
	wReserved1 uint16
	wReserved2 uint16
	wReserved3 uint16
	val        uintptr
	val2       uintptr
}

type dispParams struct {
	rgvarg            *comVariant
	rgdispidNamedArgs *int32
	cArgs             uint32
	cNamedArgs        uint32
}

//go:uintptrescapes
func (o *comObj) call(slot int, args ...uintptr) uintptr {
	return wincom.Call(uintptr(unsafe.Pointer(o)), uintptr(slot), args...)
}

func (o *comObj) release() {
	if o != nil {
		wincom.Release(uintptr(unsafe.Pointer(o)))
	}
}

func (o *comObj) queryInterface(iidString string) (*comObj, error) {
	iid, err := windows.GUIDFromString(iidString)
	if err != nil {
		return nil, err
	}
	var out *comObj
	hr := o.call(int(wincom.SlotQueryInterface), uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 || out == nil {
		return nil, fmt.Errorf("QueryInterface(%s) HRESULT 0x%08x", iidString, uint32(hr))
	}
	return out, nil
}

func isProcessHandleInJob(h windows.Handle) (bool, error) {
	var inJob int32
	r1, _, err := procIsProcessInJob.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&inJob)))
	if r1 == 0 {
		return false, err
	}
	return inJob != 0, nil
}

func isCurrentProcessInJob() (bool, error) {
	return isProcessHandleInJob(windows.CurrentProcess())
}

func populateCurrentJobExtendedLimits(res *JobProbeResult) {
	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var retLen uint32
	if qErr := windows.QueryInformationJobObject(
		0,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
		&retLen,
	); qErr == nil {
		flags := ext.BasicLimitInformation.LimitFlags
		res.QueryOK = true
		res.LimitFlags = flags
		res.KillOnClose = flags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0
		res.BreakawayOK = flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0
		res.SilentBreakawayOK = flags&windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK != 0
	}
}

// ProbeCurrentJob inspects the current process Job Object status and optionally checks pid membership.
func ProbeCurrentJob(pid int) JobProbeResult {
	return ProbeJob(0, pid)
}

// ProbeJob inspects targetPID's Windows Job Object membership (defaulting to the current process
// when targetPID <= 0) and optionally checks whether checkPID is in the current process's Job.
// Probing an explicit caller targetPID preserves Job detection even when the caller runs in a
// SILENT_BREAKAWAY_OK (0x1000) Job that child helper processes silently break away from.
func ProbeJob(targetPID, checkPID int) JobProbeResult {
	res := JobProbeResult{
		PIDInCurrentJob: CheckProcessInCurrentJob(checkPID),
	}
	if targetPID > 0 && targetPID != os.Getpid() {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(targetPID))
		if err == nil {
			defer windows.CloseHandle(h)
			inJob, qErr := isProcessHandleInJob(h)
			if qErr != nil || !inJob {
				return res
			}
			res.InJob = true
			res.KillOnCloseRisk = HasKillOnCloseRisk(res)
			if CheckProcessInCurrentJob(targetPID) == "in_current_job" {
				populateCurrentJobExtendedLimits(&res)
			}
			return res
		}
	}
	inJob, err := isCurrentProcessInJob()
	if err != nil || !inJob {
		return res
	}
	res.InJob = true
	res.KillOnCloseRisk = HasKillOnCloseRisk(res)
	populateCurrentJobExtendedLimits(&res)
	return res
}

// CheckProcessInCurrentJob reports "in_current_job", "not_in_innermost_job", "not_in_job", or "query_unavailable".
func CheckProcessInCurrentJob(pid int) string {
	if pid <= 0 {
		return "not_in_job"
	}
	inJob, err := isCurrentProcessInJob()
	if err != nil {
		return "query_unavailable"
	}
	if !inJob {
		return "not_in_job"
	}
	capacity := 4096
	ptrSize := int(unsafe.Sizeof(uintptr(0)))
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]byte, capacity)
		var retLen uint32
		qErr := windows.QueryInformationJobObject(
			0,
			windows.JobObjectBasicProcessIdList,
			uintptr(unsafe.Pointer(&buf[0])),
			uint32(len(buf)),
			&retLen,
		)
		if qErr != nil {
			if errors.Is(qErr, windows.ERROR_MORE_DATA) {
				capacity *= 4
				continue
			}
			return "query_unavailable"
		}
		if len(buf) < 8 {
			return "query_unavailable"
		}
		count := int(*(*uint32)(unsafe.Pointer(&buf[4])))
		for i := 0; i < count; i++ {
			offset := 8 + i*ptrSize
			if offset+ptrSize > len(buf) {
				break
			}
			entryPID := *(*uintptr)(unsafe.Pointer(&buf[offset]))
			if entryPID == uintptr(pid) {
				return "in_current_job"
			}
		}
		return "not_in_innermost_job"
	}
	return "query_unavailable"
}

func isUserInteractive() bool {
	hwinsta, _, _ := procGetProcessWindowStation.Call()
	if hwinsta == 0 {
		return false
	}
	var flags userObjectFlags
	var needed uint32
	r1, _, _ := procGetUserObjectInfoW.Call(
		hwinsta,
		uoiFlags,
		uintptr(unsafe.Pointer(&flags)),
		unsafe.Sizeof(flags),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r1 == 0 {
		return false
	}
	return flags.flags&wsfVisible != 0
}

func desktopShellPID() int {
	hwnd, _, _ := procGetShellWindow.Call()
	if hwnd == 0 {
		return 0
	}
	var shellPID uint32
	tid, _, _ := procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&shellPID)))
	if tid == 0 {
		return 0
	}
	return int(shellPID)
}

// Some desktops put separately launched programs in a common job without
// including Explorer itself. A permissive inner job alone is never proof:
// an agent may run inside an outer kill-on-close job.
func isDesktopInstallEntry(callerPID int) bool {
	if callerPID <= 0 || callerPID != os.Getppid() {
		return false
	}
	return matchesDesktopEntry(callerPID, desktopShellPID(), ProbeCurrentJob(callerPID), inspectProcess, CheckProcessInCurrentJob)
}

func matchesDesktopEntry(callerPID, shellPID int, job JobProbeResult,
	inspect func(int, *int) (ProcessInfo, error), checkJob func(int) string) bool {
	if shellPID <= 0 || !job.QueryOK || job.KillOnClose || job.PIDInCurrentJob != "in_current_job" {
		return false
	}
	var cmdPID, parentPID int
	caller, err := inspect(callerPID, &cmdPID)
	if err != nil || !caller.Running || !strings.EqualFold(filepath.Base(caller.Executable), "pwsh.exe") || cmdPID <= 0 {
		return false
	}
	cmd, err := inspect(cmdPID, &parentPID)
	if err != nil || !cmd.Running || parentPID != shellPID || cmd.Created > caller.Created || checkJob(cmdPID) != "in_current_job" {
		return false
	}
	systemDir, err := windows.GetSystemDirectory()
	if err != nil || !PathEqual(cmd.Executable, filepath.Join(systemDir, "cmd.exe")) {
		return false
	}
	shell, err := inspect(shellPID, nil)
	if err != nil || !shell.Running || shell.Created > cmd.Created {
		return false
	}
	winDir, err := windows.GetSystemWindowsDirectory()
	return err == nil && PathEqual(shell.Executable, filepath.Join(winDir, "explorer.exe"))
}

// ProbeDesktopShell checks interactive session, shell window ownership, and Explorer COM IShellDispatch2.
func ProbeDesktopShell() bool {
	if !isUserInteractive() || desktopShellPID() == 0 {
		return false
	}
	err := runOnSTA(func() error {
		return withExplorerShellDispatch(func(sd2 *comObj) error {
			_, idErr := getShellExecuteDispID(sd2)
			return idErr
		})
	})
	return err == nil
}

// ShellExecuteViaExplorer launches filePath detached via Explorer's desktop IShellDispatch2::ShellExecute.
func ShellExecuteViaExplorer(filePath, arguments, workingDir string) error {
	return runOnSTA(func() error {
		return withExplorerShellDispatch(func(sd2 *comObj) error {
			return invokeShellExecute(sd2, filePath, arguments, workingDir)
		})
	})
}

func runOnSTA(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hrErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
		if hrErr == nil || errors.Is(hrErr, syscall.Errno(windows.S_FALSE)) {
			defer windows.CoUninitialize()
		} else if !errors.Is(hrErr, syscall.Errno(windows.RPC_E_CHANGED_MODE)) {
			done <- hrErr
			return
		}
		done <- fn()
	}()
	return <-done
}

func withExplorerShellDispatch(cb func(sd2 *comObj) error) error {
	sb, err := openExplorerShellBrowser()
	if err != nil {
		return err
	}
	defer sb.release()

	sd2, err := resolveShellDispatch2(sb)
	if err != nil {
		return err
	}
	defer sd2.release()

	return cb(sd2)
}

func openExplorerShellBrowser() (*comObj, error) {
	clsidSW, err := windows.GUIDFromString("{9BA05972-F6A8-11CF-A442-00A0C90A8F39}")
	if err != nil {
		return nil, err
	}
	iidSW, err := windows.GUIDFromString("{85CB6900-4D95-11CF-960C-0080C7F4EE85}")
	if err != nil {
		return nil, err
	}
	var sw *comObj
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidSW)),
		0,
		clsctxInprocAndLocal,
		uintptr(unsafe.Pointer(&iidSW)),
		uintptr(unsafe.Pointer(&sw)),
	)
	if int32(hr) < 0 || sw == nil {
		return nil, fmt.Errorf("CoCreateInstance(ShellWindows) HRESULT 0x%08x", uint32(hr))
	}
	defer sw.release()

	var loc, root comVariant
	var hwnd int32
	var disp *comObj
	hr = sw.call(
		slotShellWindowsFindWindowSW,
		uintptr(unsafe.Pointer(&loc)),
		uintptr(unsafe.Pointer(&root)),
		swcDesktop,
		uintptr(unsafe.Pointer(&hwnd)),
		swfoNeedDispatch,
		uintptr(unsafe.Pointer(&disp)),
	)
	runtime.KeepAlive(&loc)
	runtime.KeepAlive(&root)
	runtime.KeepAlive(&hwnd)
	if int32(hr) < 0 {
		return nil, fmt.Errorf("IShellWindows::FindWindowSW HRESULT 0x%08x", uint32(hr))
	}
	if disp == nil {
		return nil, errors.New("Explorer desktop shell window is unavailable.")
	}
	defer disp.release()

	sp, err := disp.queryInterface("{6D5140C1-7436-11CE-8034-00AA006009FA}")
	if err != nil {
		return nil, err
	}
	defer sp.release()

	sidTopLevelBrowser, err := windows.GUIDFromString("{4C96BE40-915C-11CF-99D3-00AA004AE837}")
	if err != nil {
		return nil, err
	}
	iidShellBrowser, err := windows.GUIDFromString("{000214E2-0000-0000-C000-000000000046}")
	if err != nil {
		return nil, err
	}
	var sb *comObj
	hr = sp.call(
		slotServiceProviderQueryService,
		uintptr(unsafe.Pointer(&sidTopLevelBrowser)),
		uintptr(unsafe.Pointer(&iidShellBrowser)),
		uintptr(unsafe.Pointer(&sb)),
	)
	if int32(hr) < 0 || sb == nil {
		return nil, fmt.Errorf("IServiceProvider::QueryService(IShellBrowser) HRESULT 0x%08x", uint32(hr))
	}
	return sb, nil
}

func resolveShellDispatch2(sb *comObj) (*comObj, error) {
	var sv *comObj
	hr := sb.call(slotShellBrowserQueryActiveShellView, uintptr(unsafe.Pointer(&sv)))
	if int32(hr) < 0 || sv == nil {
		return nil, fmt.Errorf("IShellBrowser::QueryActiveShellView HRESULT 0x%08x", uint32(hr))
	}
	defer sv.release()

	iidDispatch, err := windows.GUIDFromString("{00020400-0000-0000-C000-000000000046}")
	if err != nil {
		return nil, err
	}
	var fvDisp *comObj
	hr = sv.call(slotShellViewGetItemObject, 0, uintptr(unsafe.Pointer(&iidDispatch)), uintptr(unsafe.Pointer(&fvDisp)))
	if int32(hr) < 0 || fvDisp == nil {
		return nil, fmt.Errorf("IShellView::GetItemObject HRESULT 0x%08x", uint32(hr))
	}
	defer fvDisp.release()

	fv, err := fvDisp.queryInterface("{E7A1AF80-4D96-11CF-960C-0080C7F4EE85}")
	if err != nil {
		return nil, err
	}
	defer fv.release()

	var appDisp *comObj
	hr = fv.call(slotShellFolderViewDualGetApplication, uintptr(unsafe.Pointer(&appDisp)))
	if int32(hr) < 0 || appDisp == nil {
		return nil, fmt.Errorf("IShellFolderViewDual::get_Application HRESULT 0x%08x", uint32(hr))
	}
	defer appDisp.release()

	return appDisp.queryInterface("{A4C6892C-3BA9-11D2-9DEA-00C04FB16162}")
}

func getShellExecuteDispID(sd2 *comObj) (int32, error) {
	namePtr, err := windows.UTF16PtrFromString("ShellExecute")
	if err != nil {
		return 0, err
	}
	names := [1]*uint16{namePtr}
	var iidNull windows.GUID
	var dispID int32
	hr := sd2.call(
		slotDispatchGetIDsOfNames,
		uintptr(unsafe.Pointer(&iidNull)),
		uintptr(unsafe.Pointer(&names[0])),
		1,
		localeUserDefault,
		uintptr(unsafe.Pointer(&dispID)),
	)
	runtime.KeepAlive(namePtr)
	runtime.KeepAlive(&names)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("IDispatch::GetIDsOfNames(ShellExecute) HRESULT 0x%08x", uint32(hr))
	}
	return dispID, nil
}

func allocBSTR(s string) (uintptr, error) {
	ptr, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return 0, err
	}
	bstr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
	if bstr == 0 {
		return 0, errors.New("SysAllocString returned null")
	}
	return bstr, nil
}

func freeBSTR(bstr uintptr) {
	if bstr != 0 {
		_, _, _ = procSysFreeString.Call(bstr)
	}
}

func invokeShellExecute(sd2 *comObj, filePath, arguments, workingDir string) error {
	dispID, err := getShellExecuteDispID(sd2)
	if err != nil {
		return err
	}
	bstrFile, err := allocBSTR(filePath)
	if err != nil {
		return err
	}
	defer freeBSTR(bstrFile)
	bstrArgs, err := allocBSTR(arguments)
	if err != nil {
		return err
	}
	defer freeBSTR(bstrArgs)
	bstrDir, err := allocBSTR(workingDir)
	if err != nil {
		return err
	}
	defer freeBSTR(bstrDir)
	bstrOpen, err := allocBSTR("open")
	if err != nil {
		return err
	}
	defer freeBSTR(bstrOpen)

	// IDispatch::Invoke expects positional arguments in reverse order:
	// [vShow, vOperation, vDir, vArgs, File].
	args := [5]comVariant{
		{vt: vtI4, val: swHide},
		{vt: vtBSTR, val: bstrOpen},
		{vt: vtBSTR, val: bstrDir},
		{vt: vtBSTR, val: bstrArgs},
		{vt: vtBSTR, val: bstrFile},
	}
	params := dispParams{
		rgvarg: &args[0],
		cArgs:  uint32(len(args)),
	}
	var iidNull windows.GUID
	var argErr uint32
	hr := sd2.call(
		slotDispatchInvoke,
		uintptr(uint32(dispID)),
		uintptr(unsafe.Pointer(&iidNull)),
		localeUserDefault,
		dispatchMethod,
		uintptr(unsafe.Pointer(&params)),
		0,
		0,
		uintptr(unsafe.Pointer(&argErr)),
	)
	runtime.KeepAlive(&args)
	runtime.KeepAlive(&params)
	if int32(hr) < 0 {
		return fmt.Errorf("IShellDispatch2::ShellExecute HRESULT 0x%08x (argErr=%d)", uint32(hr), argErr)
	}
	return nil
}

// InspectProcess opens pid with PROCESS_QUERY_LIMITED_INFORMATION and returns its creation time and image path.
func InspectProcess(pid int) (ProcessInfo, error) {
	return inspectProcess(pid, nil)
}

func inspectProcess(pid int, parentPID *int) (ProcessInfo, error) {
	if pid <= 0 {
		return ProcessInfo{}, nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return ProcessInfo{}, nil
		}
		return ProcessInfo{}, err
	}
	defer windows.CloseHandle(h)

	if parentPID != nil {
		var basic windows.PROCESS_BASIC_INFORMATION
		if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil); err != nil {
			return ProcessInfo{}, err
		}
		*parentPID = int(basic.InheritedFromUniqueProcessId)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return ProcessInfo{}, err
	}
	if code != stillActive {
		return ProcessInfo{}, nil
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return ProcessInfo{}, err
	}
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ProcessInfo{}, err
	}
	createdTicks := (int64(created.HighDateTime) << 32) | int64(created.LowDateTime)
	return ProcessInfo{
		Running:    true,
		PID:        pid,
		Created:    createdTicks,
		Executable: windows.UTF16ToString(buf[:size]),
	}, nil
}

// LaunchStillRunning confirms pid is still active with matching creation filetime and image path.
func LaunchStillRunning(pid int, created int64, executable string) (bool, error) {
	info, err := InspectProcess(pid)
	if err != nil {
		return false, err
	}
	if !info.Running || info.Created != created {
		return false, nil
	}
	return PathEqual(info.Executable, executable), nil
}
