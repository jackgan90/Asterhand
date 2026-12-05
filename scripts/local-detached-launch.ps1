function Initialize-LocalDetachedLaunchNative {
    if ('Asterhand.LocalDetachedLaunchNative' -as [type]) { return }
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using Microsoft.Win32.SafeHandles;

namespace Asterhand {
    public sealed class JobStatusInfo {
        public bool InJob;
        public bool QueryOk;
        public uint LimitFlags;
        public bool KillOnClose;
        public bool BreakawayOk;
        public bool SilentBreakawayOk;
    }

    public static class LocalDetachedLaunchNative {
        private const uint LimitBreakawayOk = 0x00000800;
        private const uint LimitSilentBreakawayOk = 0x00001000;
        private const uint LimitKillOnJobClose = 0x00002000;

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
            public long PerProcessUserTimeLimit;
            public long PerJobUserTimeLimit;
            public uint LimitFlags;
            public UIntPtr MinimumWorkingSetSize;
            public UIntPtr MaximumWorkingSetSize;
            public uint ActiveProcessLimit;
            public UIntPtr Affinity;
            public uint PriorityClass;
            public uint SchedulingClass;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct IO_COUNTERS {
            public ulong ReadOperationCount;
            public ulong WriteOperationCount;
            public ulong OtherOperationCount;
            public ulong ReadTransferCount;
            public ulong WriteTransferCount;
            public ulong OtherTransferCount;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
            public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
            public IO_COUNTERS IoInfo;
            public UIntPtr ProcessMemoryLimit;
            public UIntPtr JobMemoryLimit;
            public UIntPtr PeakProcessMemoryUsed;
            public UIntPtr PeakJobMemoryUsed;
        }

        [DllImport("kernel32.dll")]
        private static extern IntPtr GetCurrentProcess();

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool IsProcessInJob(IntPtr ProcessHandle, IntPtr JobHandle, out bool Result);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool QueryInformationJobObject(IntPtr hJob, int JobObjectInfoClass, IntPtr lpJobObjectInfo, int cbJobObjectInfoLength, out int lpReturnLength);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern SafeFileHandle CreateFile(string path, uint access, uint share, IntPtr security, uint creation, uint flags, IntPtr template);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern uint GetFinalPathNameByHandle(SafeFileHandle handle, StringBuilder path, uint size, uint flags);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern SafeFileHandle OpenProcess(uint access, bool inherit, int pid);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool GetProcessTimes(SafeFileHandle handle, out long created, out long exited, out long kernel, out long user);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool GetExitCodeProcess(SafeFileHandle handle, out uint code);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern bool QueryFullProcessImageName(SafeFileHandle handle, uint flags, StringBuilder path, ref uint size);

        [ComImport, Guid("9BA05972-F6A8-11CF-A442-00A0C90A8F39")]
        private class CShellWindows {}

        [ComImport, Guid("85CB6900-4D95-11CF-960C-0080C7F4EE85"), InterfaceType(ComInterfaceType.InterfaceIsDual)]
        private interface IShellWindows {
            void _get_Count(); void _Item(); void _NewEnum(); void _Register(); void _RegisterPending();
            void _Revoke(); void _OnNavigate(); void _OnActivated();
            [PreserveSig]
            int FindWindowSW(
                [MarshalAs(UnmanagedType.Struct)] ref object pvarLoc,
                [MarshalAs(UnmanagedType.Struct)] ref object pvarLocRoot,
                int swClass,
                out int pHWND,
                int swfwOptions,
                [MarshalAs(UnmanagedType.IDispatch)] out object ppdispOut);
        }

        [ComImport, Guid("6D5140C1-7436-11CE-8034-00AA006009FA"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
        private interface IServiceProvider {
            [PreserveSig]
            int QueryService(ref Guid guidService, ref Guid riid, out IntPtr ppvObject);
        }

        [ComImport, Guid("000214E2-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
        private interface IShellBrowser {
            void _03(); void _04(); void _05(); void _06(); void _07(); void _08();
            void _09(); void _10(); void _11(); void _12(); void _13(); void _14();
            [PreserveSig]
            int QueryActiveShellView([MarshalAs(UnmanagedType.Interface)] out IShellView ppshv);
        }

        [ComImport, Guid("000214E3-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
        private interface IShellView {
            void _03(); void _04(); void _05(); void _06(); void _07(); void _08();
            void _09(); void _10(); void _11(); void _12(); void _13(); void _14();
            [PreserveSig]
            int GetItemObject(uint uItem, ref Guid riid, [MarshalAs(UnmanagedType.IDispatch)] out object ppv);
        }

        [ComImport, Guid("E7A1AF80-4D96-11CF-960C-0080C7F4EE85"), InterfaceType(ComInterfaceType.InterfaceIsDual)]
        private interface IShellFolderViewDual {
            [PreserveSig]
            int get_Application([MarshalAs(UnmanagedType.IDispatch)] out object ppid);
        }

        [ComImport, Guid("A4C6892C-3BA9-11D2-9DEA-00C04FB16162"), InterfaceType(ComInterfaceType.InterfaceIsDual)]
        private interface IShellDispatch2 {
            void _07(); void _08(); void _09(); void _10(); void _11(); void _12(); void _13(); void _14();
            void _15(); void _16(); void _17(); void _18(); void _19(); void _20(); void _21(); void _22();
            void _23(); void _24(); void _25(); void _26(); void _27(); void _28(); void _29(); void _30();
            [PreserveSig]
            int ShellExecute(
                [MarshalAs(UnmanagedType.BStr)] string file,
                [MarshalAs(UnmanagedType.Struct)] object vArgs,
                [MarshalAs(UnmanagedType.Struct)] object vDir,
                [MarshalAs(UnmanagedType.Struct)] object vOperation,
                [MarshalAs(UnmanagedType.Struct)] object vShow);
        }

        public static JobStatusInfo GetCurrentProcessJobInfo() {
            var info = new JobStatusInfo();
            bool inJob = false;
            if (!IsProcessInJob(GetCurrentProcess(), IntPtr.Zero, out inJob)) {
                return info;
            }
            info.InJob = inJob;
            if (!inJob) {
                return info;
            }
            int size = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
            IntPtr buf = Marshal.AllocHGlobal(size);
            try {
                int retLen;
                if (QueryInformationJobObject(IntPtr.Zero, 9, buf, size, out retLen)) {
                    var ext = (JOBOBJECT_EXTENDED_LIMIT_INFORMATION)Marshal.PtrToStructure(buf, typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
                    info.QueryOk = true;
                    info.LimitFlags = ext.BasicLimitInformation.LimitFlags;
                    info.KillOnClose = (info.LimitFlags & LimitKillOnJobClose) != 0;
                    info.BreakawayOk = (info.LimitFlags & LimitBreakawayOk) != 0;
                    info.SilentBreakawayOk = (info.LimitFlags & LimitSilentBreakawayOk) != 0;
                }
            } finally {
                Marshal.FreeHGlobal(buf);
            }
            return info;
        }

        // Returns "in_current_job", "not_in_innermost_job", "not_in_job", or "query_unavailable".
        public static string CheckProcessInCurrentJob(int pid) {
            if (pid <= 0) return "not_in_job";
            bool inJob = false;
            if (!IsProcessInJob(GetCurrentProcess(), IntPtr.Zero, out inJob)) {
                return "query_unavailable";
            }
            if (!inJob) {
                return "not_in_job";
            }
            int cap = 4096;
            for (int attempt = 0; attempt < 4; attempt++) {
                IntPtr buf = Marshal.AllocHGlobal(cap);
                try {
                    int retLen;
                    if (!QueryInformationJobObject(IntPtr.Zero, 3, buf, cap, out retLen)) {
                        int err = Marshal.GetLastWin32Error();
                        if (err == 234 /* ERROR_MORE_DATA */) {
                            cap *= 4;
                            continue;
                        }
                        return "query_unavailable";
                    }
                    int count = Marshal.ReadInt32(buf, 4);
                    int offset = 8;
                    for (int i = 0; i < count; i++) {
                        int entryPid = Marshal.ReadIntPtr(buf, offset + i * IntPtr.Size).ToInt32();
                        if (entryPid == pid) return "in_current_job";
                    }
                    return "not_in_innermost_job";
                } finally {
                    Marshal.FreeHGlobal(buf);
                }
            }
            return "query_unavailable";
        }

        public static bool IsProcessIdInCurrentJob(int pid) {
            return CheckProcessInCurrentJob(pid) == "in_current_job";
        }

        public static string CanonicalDirectory(string path) {
            string full = System.IO.Path.GetFullPath(path);
            if (full.Length > 3) full = full.TrimEnd('\\');
            using (var handle = CreateFile(full, 0, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
                if (handle.IsInvalid) {
                    int err = Marshal.GetLastWin32Error();
                    if (err == 2 || err == 3) {
                        string parent = System.IO.Path.GetDirectoryName(full);
                        string name = System.IO.Path.GetFileName(full);
                        if (!String.IsNullOrEmpty(parent) && !String.IsNullOrEmpty(name)) {
                            return System.IO.Path.Combine(CanonicalDirectory(parent), name);
                        }
                    }
                    throw new Win32Exception(err);
                }
                var value = new StringBuilder(32768);
                uint count = GetFinalPathNameByHandle(handle, value, (uint)value.Capacity, 0);
                if (count == 0 || count >= value.Capacity) throw new Win32Exception(Marshal.GetLastWin32Error());
                string result = value.ToString();
                if (result.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase)) result = @"\\" + result.Substring(8);
                else if (result.StartsWith(@"\\?\")) result = result.Substring(4);
                return result.TrimEnd('\\');
            }
        }

        public static bool LaunchStillRunning(int pid, long created, string executable) {
            using (var handle = OpenProcess(0x1000, false, pid)) {
                if (handle.IsInvalid) {
                    int error = Marshal.GetLastWin32Error();
                    if (error == 87) return false;
                    throw new Win32Exception(error);
                }
                uint code;
                long actual, exited, kernel, user;
                if (!GetExitCodeProcess(handle, out code) || !GetProcessTimes(handle, out actual, out exited, out kernel, out user))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
                if (code != 259 || actual != created) return false;
                var image = new StringBuilder(32768);
                uint size = (uint)image.Capacity;
                if (!QueryFullProcessImageName(handle, 0, image, ref size)) throw new Win32Exception(Marshal.GetLastWin32Error());
                return String.Equals(image.ToString(), executable, StringComparison.OrdinalIgnoreCase);
            }
        }

        private static T RunOnSta<T>(Func<T> action) {
            T result = default(T);
            Exception failure = null;
            var thread = new Thread(() => {
                try { result = action(); }
                catch (Exception ex) { failure = ex; }
            });
            thread.SetApartmentState(ApartmentState.STA);
            thread.Start();
            thread.Join();
            if (failure != null) throw failure;
            return result;
        }

        private static T WithExplorerShellDispatch<T>(Func<IShellDispatch2, T> callback) {
            object swObj = null;
            object disp = null;
            IShellBrowser sb = null;
            IShellView sv = null;
            object fvObj = null;
            object appObj = null;
            IntPtr pSb = IntPtr.Zero;
            try {
                swObj = new CShellWindows();
                var sw = (IShellWindows)swObj;
                object loc = null;
                object root = null;
                int hwnd = 0;
                const int swcDesktop = 8;
                const int swfoNeedDispatch = 1;
                int hr = sw.FindWindowSW(ref loc, ref root, swcDesktop, out hwnd, swfoNeedDispatch, out disp);
                if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                if (disp == null) throw new InvalidOperationException("Explorer desktop shell window is unavailable.");

                var sp = (IServiceProvider)disp;
                var sidTopLevelBrowser = new Guid("4C96BE40-915C-11CF-99D3-00AA004AE837");
                var iidShellBrowser = new Guid("000214E2-0000-0000-C000-000000000046");
                hr = sp.QueryService(ref sidTopLevelBrowser, ref iidShellBrowser, out pSb);
                if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                if (pSb == IntPtr.Zero) throw new InvalidOperationException("IShellBrowser service returned null.");
                sb = (IShellBrowser)Marshal.GetObjectForIUnknown(pSb);
                Marshal.Release(pSb);
                pSb = IntPtr.Zero;

                hr = sb.QueryActiveShellView(out sv);
                if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                if (sv == null) throw new InvalidOperationException("Desktop IShellView is unavailable.");

                var iidDispatch = new Guid("00020400-0000-0000-C000-000000000046");
                hr = sv.GetItemObject(0, ref iidDispatch, out fvObj);
                if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                if (fvObj == null) throw new InvalidOperationException("Desktop IShellFolderViewDual is unavailable.");

                var fv = (IShellFolderViewDual)fvObj;
                hr = fv.get_Application(out appObj);
                if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                var sd2 = appObj as IShellDispatch2;
                if (sd2 == null) throw new InvalidOperationException("Desktop IShellDispatch2 interface is unavailable.");

                return callback(sd2);
            } finally {
                if (pSb != IntPtr.Zero) Marshal.Release(pSb);
                ReleaseCom(appObj);
                ReleaseCom(fvObj);
                ReleaseCom(sv);
                ReleaseCom(sb);
                ReleaseCom(disp);
                ReleaseCom(swObj);
            }
        }

        private static void ReleaseCom(object obj) {
            if (obj != null && Marshal.IsComObject(obj)) {
                Marshal.ReleaseComObject(obj);
            }
        }

        public static bool ProbeExplorerDesktopShell() {
            return RunOnSta(() => {
                try {
                    return WithExplorerShellDispatch(_ => true);
                } catch {
                    return false;
                }
            });
        }

        public static void ShellExecuteViaExplorer(string filePath, string arguments, string workingDirectory) {
            RunOnSta(() => {
                return WithExplorerShellDispatch(sd2 => {
                    const int swHide = 0;
                    int hr = sd2.ShellExecute(filePath, arguments ?? "", workingDirectory ?? "", "open", swHide);
                    if (hr < 0) throw Marshal.GetExceptionForHR(hr);
                    return true;
                });
            });
        }
    }
}
'@
}

function Get-LocalProcessJobInfo {
    Initialize-LocalDetachedLaunchNative
    return [Asterhand.LocalDetachedLaunchNative]::GetCurrentProcessJobInfo()
}

function Test-LocalProcessInKillOnCloseJob {
    $info = Get-LocalProcessJobInfo
    # Direct launch (start.ps1 -> AsterhandLauncher.exe -> asterhand.exe) never passes
    # CREATE_BREAKAWAY_FROM_JOB. In nested Windows Jobs, QueryInformationJobObject(IntPtr.Zero)
    # inspects only the innermost layer, and even innermost SILENT_BREAKAWAY_OK (0x1000) only
    # escapes one layer into an outer Job that may enforce KILL_ON_JOB_CLOSE. Therefore any
    # Job-contained caller prefers Explorer detached launch under Auto.
    return [bool]$info.InJob
}

function Test-LocalDesktopShellAvailable {
    if (-not [Environment]::UserInteractive) { return $false }
    Initialize-LocalDetachedLaunchNative
    return [bool]([Asterhand.LocalDetachedLaunchNative]::ProbeExplorerDesktopShell())
}

function Resolve-LocalLaunchMode([string]$RequestedMode, [bool]$InKillOnCloseJob, [bool]$DesktopShellAvailable, [bool]$InAnyJob = $false) {
    switch ($RequestedMode) {
        'Direct' {
            return [pscustomobject]@{ mode = 'direct'; reason = 'explicit_direct'; warning = '' }
        }
        'Detached' {
            if (-not $DesktopShellAvailable) {
                throw 'Detached launch requested, but an interactive Windows Explorer desktop shell is unavailable in this session.'
            }
            return [pscustomobject]@{ mode = 'detached'; reason = 'explicit_detached'; warning = '' }
        }
        'Auto' {
            if (-not $InKillOnCloseJob) {
                return [pscustomobject]@{ mode = 'direct'; reason = 'not_in_managed_job'; warning = '' }
            }
            if ($DesktopShellAvailable) {
                return [pscustomobject]@{ mode = 'detached'; reason = 'managed_job_detected'; warning = '' }
            }
            return [pscustomobject]@{
                mode = 'direct'
                reason = 'desktop_shell_unavailable_fallback'
                warning = 'Current shell runs inside a Windows Job Object and no interactive Explorer desktop shell was found; falling back to direct launch (the node may exit when the calling shell closes).'
            }
        }
        default {
            throw "Unsupported LaunchMode: $RequestedMode"
        }
    }
}

function Assert-LocalDetachedLauncherTarget([string]$InstallDir, [string]$LauncherPath, [string]$Arguments) {
    if (-not $InstallDir -or -not (Test-Path -LiteralPath $InstallDir -PathType Container)) {
        throw "Installation directory is missing: $InstallDir"
    }
    Initialize-LocalDetachedLaunchNative
    $dirItem = Get-Item -LiteralPath $InstallDir -Force
    if ($dirItem.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw "Refusing reparse-point installation directory for detached launch: $InstallDir"
    }
    $canonInstall = [Asterhand.LocalDetachedLaunchNative]::CanonicalDirectory($InstallDir)
    $expectedLauncher = Join-Path $canonInstall 'AsterhandLauncher.exe'
    $canonLauncherParent = [Asterhand.LocalDetachedLaunchNative]::CanonicalDirectory((Split-Path -Parent $LauncherPath))
    $actualNormalized = Join-Path $canonLauncherParent (Split-Path -Leaf $LauncherPath)
    if (-not [String]::Equals($actualNormalized, $expectedLauncher, [StringComparison]::OrdinalIgnoreCase)) {
        throw "Detached launch only permits $expectedLauncher."
    }
    if (-not (Test-Path -LiteralPath $expectedLauncher -PathType Leaf)) {
        throw "AsterhandLauncher.exe is missing: $expectedLauncher"
    }
    $fileItem = Get-Item -LiteralPath $expectedLauncher -Force
    if ($fileItem.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw "Refusing reparse-point launcher executable: $expectedLauncher"
    }
    if ($Arguments -notin @('--quiet', '--quiet --no-browser')) {
        throw "Unsupported detached launcher arguments: $Arguments"
    }
    return [pscustomobject]@{ install_dir = $canonInstall; launcher = $expectedLauncher; arguments = $Arguments }
}

function Invoke-LocalExplorerShellLaunch([string]$InstallDir, [string]$LauncherPath, [string]$Arguments) {
    $checked = Assert-LocalDetachedLauncherTarget $InstallDir $LauncherPath $Arguments
    [Asterhand.LocalDetachedLaunchNative]::ShellExecuteViaExplorer($checked.launcher, $checked.arguments, $checked.install_dir)
}

function Invoke-LocalNodeAPI([string]$Address, [string]$Path, [string]$Method, $Cookies, $Body, [string]$CSRF) {
    $request = [Net.HttpWebRequest]::Create($Address + $Path)
    $request.Proxy = $null
    $request.AllowAutoRedirect = $false
    $request.Timeout = 10000
    $request.ReadWriteTimeout = 10000
    $request.Method = $Method
    $request.CookieContainer = $Cookies
    $request.Headers['Origin'] = $Address
    if ($CSRF) { $request.Headers['X-Asterhand-CSRF'] = $CSRF }
    if ($null -ne $Body) {
        $bytes = [Text.Encoding]::UTF8.GetBytes(($Body | ConvertTo-Json -Compress))
        $request.ContentType = 'application/json'
        $request.ContentLength = $bytes.Length
        $stream = $request.GetRequestStream()
        try { $stream.Write($bytes, 0, $bytes.Length) } finally { $stream.Dispose() }
    }
    $response = $request.GetResponse()
    try {
        if ([int]$response.StatusCode -lt 200 -or [int]$response.StatusCode -ge 300) { throw "Node API rejected $Path." }
        $reader = New-Object IO.StreamReader($response.GetResponseStream())
        try { return $reader.ReadToEnd() | ConvertFrom-Json } finally { $reader.Dispose() }
    } finally { $response.Dispose() }
}

function Get-LocalRunningNodeContext([string]$DataDir, [string]$InstallDir, [string]$ExpectedExecutable) {
    $runtimePath = Join-Path $DataDir 'runtime.json'
    if (-not (Test-Path -LiteralPath $runtimePath -PathType Leaf)) { return $null }
    $runtime = Get-Content -LiteralPath $runtimePath -Raw | ConvertFrom-Json
    if ($runtime.pid -le 0) { throw 'Invalid node process ID; inspect runtime.json.' }
    $process = Get-Process -Id $runtime.pid -ErrorAction SilentlyContinue
    if ($null -eq $process) { return $null }
    try {
        $executable = $process.MainModule.FileName
        $created = $process.StartTime.ToFileTimeUtc()
        Initialize-LocalDetachedLaunchNative
        $versions = [Asterhand.LocalDetachedLaunchNative]::CanonicalDirectory((Join-Path $InstallDir 'versions'))
        $parent = [Asterhand.LocalDetachedLaunchNative]::CanonicalDirectory((Split-Path -Parent $executable))
        $versionsPrefix = $versions.TrimEnd('\') + '\'
        if (-not $parent.StartsWith($versionsPrefix, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'The running process is outside this installation versions directory.'
        }
        if ((Split-Path -Leaf $executable) -ne 'asterhand.exe') {
            throw 'The running process is not owned by this installation.'
        }
        if ($ExpectedExecutable -and -not [String]::Equals($executable, $ExpectedExecutable, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Startup reused a different installation version.'
        }
        if (-not [Asterhand.LocalDetachedLaunchNative]::LaunchStillRunning($runtime.pid, $created, $executable)) {
            throw 'Node process identity changed.'
        }
        $address = [uri]('http://' + $runtime.address)
        $ip = $null
        if ($address.UserInfo -or $address.AbsolutePath -ne '/' -or $address.Query -or $address.Fragment -or
            -not [Net.IPAddress]::TryParse($address.DnsSafeHost, [ref]$ip) -or -not [Net.IPAddress]::IsLoopback($ip)) {
            throw 'The node address must be a loopback IP and port.'
        }
        $origin = $address.GetLeftPart([UriPartial]::Authority)
        $cookies = New-Object Net.CookieContainer
        $health = Invoke-LocalNodeAPI $origin '/health' 'GET' $cookies $null ''
        $config = Get-Content -LiteralPath (Join-Path $DataDir 'config.json') -Raw | ConvertFrom-Json
        $healthPID = $health.PSObject.Properties['pid']
        if (-not $config.node_id -or $health.node_id -ne $config.node_id -or ($healthPID -and $healthPID.Value -ne $runtime.pid)) {
            throw 'The node health identity does not match the installation.'
        }
        if (-not [Asterhand.LocalDetachedLaunchNative]::LaunchStillRunning($runtime.pid, $created, $executable)) {
            throw 'Node process identity changed.'
        }
        $token = [IO.File]::ReadAllText((Join-Path $DataDir 'web-login.token'))
        $login = Invoke-LocalNodeAPI $origin '/api/login' 'POST' $cookies @{ token = $token } ''
        $token = $null
        return @{ process = $process; origin = $origin; cookies = $cookies; csrf = $login.csrf; executable = $executable }
    } catch {
        $process.Dispose()
        throw
    }
}

function Get-LocalLogSnapshot([string[]]$Paths) {
    $snap = @{}
    foreach ($p in $Paths) {
        if (Test-Path -LiteralPath $p -PathType Leaf) {
            $snap[$p] = (Get-Item -LiteralPath $p).Length
        } else {
            $snap[$p] = [long]0
        }
    }
    return $snap
}

function Read-LocalLogDelta($Snapshot) {
    $messages = @()
    foreach ($p in $Snapshot.Keys) {
        if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { continue }
        $prev = [long]$Snapshot[$p]
        $len = (Get-Item -LiteralPath $p).Length
        if ($len -le $prev) { continue }
        $fs = [IO.File]::Open($p, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
        try {
            $null = $fs.Seek($prev, [IO.SeekOrigin]::Begin)
            $sr = New-Object IO.StreamReader($fs, [Text.Encoding]::UTF8, $true)
            try {
                $delta = $sr.ReadToEnd().Trim()
                if ($delta) { $messages += "${p}: $delta" }
            } finally { $sr.Dispose() }
        } finally { $fs.Dispose() }
    }
    return ($messages -join '; ')
}

function Test-LocalLaunchStateAlive([string]$DataDir) {
    $statePath = Join-Path $DataDir 'launch-state.json'
    if (-not (Test-Path -LiteralPath $statePath -PathType Leaf)) { return $false }
    try {
        $rec = Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json
        if ($rec.pid -le 0 -or $rec.created -le 0 -or -not [IO.Path]::IsPathRooted([string]$rec.executable)) { return $false }
        Initialize-LocalDetachedLaunchNative
        return [Asterhand.LocalDetachedLaunchNative]::LaunchStillRunning([int]$rec.pid, [long]$rec.created, [string]$rec.executable)
    } catch {
        return $false
    }
}

function Start-LocalInstalledNode {
    param(
        [Parameter(Mandatory)][string]$InstallDir,
        [Parameter(Mandatory)][string]$ExpectedSourceDigest,
        [ValidateSet('direct','detached')][string]$LaunchMode = 'detached',
        [switch]$NoBrowser
    )
    $recordPath = Join-Path $InstallDir 'installation.json'
    if (-not (Test-Path -LiteralPath $recordPath -PathType Leaf)) {
        throw "Installation record is missing: $recordPath"
    }
    $record = Get-Content -LiteralPath $recordPath -Raw | ConvertFrom-Json
    if ($record.schema -ne 1 -or -not [IO.Path]::IsPathRooted([string]$record.data) -or -not [IO.Path]::IsPathRooted([string]$record.executable)) {
        throw 'Invalid installation.json record.'
    }
    $dataDir = [string]$record.data
    $expectedExe = [string]$record.executable
    $launcherPath = Join-Path $InstallDir 'AsterhandLauncher.exe'
    $launchArgs = if ($NoBrowser) { '--quiet --no-browser' } else { '--quiet' }
    $logSnap = Get-LocalLogSnapshot @((Join-Path $dataDir 'launcher.log'), (Join-Path $InstallDir 'launcher.log'))

    if ($LaunchMode -eq 'detached') {
        Write-Host 'Starting the installed node detached via Windows Explorer desktop shell and waiting for verification.'
        Invoke-LocalExplorerShellLaunch $InstallDir $launcherPath $launchArgs
    } else {
        Write-Host 'Starting the installed node directly and waiting for verification.'
        $startScript = Join-Path $InstallDir 'start.ps1'
        if ($NoBrowser) { & $startScript -NoBrowser }
        else { & $startScript }
    }

    $deadline = [DateTime]::UtcNow.AddSeconds(45)
    $startTime = [DateTime]::UtcNow
    $lastErr = $null
    while ([DateTime]::UtcNow -lt $deadline) {
        $context = $null
        $verified = $false
        try {
            $context = Get-LocalRunningNodeContext -DataDir $dataDir -InstallDir $InstallDir -ExpectedExecutable $expectedExe
            if ($null -ne $context) {
                $verified = $true
            }
        } catch {
            $lastErr = $_.Exception.Message
        }
        if ($verified) {
            try {
                $jobCheck = $null
                if ($LaunchMode -eq 'detached') {
                    $jobCheck = [Asterhand.LocalDetachedLaunchNative]::CheckProcessInCurrentJob($context.process.Id)
                    if ($jobCheck -eq 'in_current_job') {
                        throw 'Detached node process is still attached to the caller Job Object.'
                    }
                }
                $info = Invoke-LocalNodeAPI $context.origin '/api/info' 'GET' $context.cookies $null ''
                if ($info.source_sha256 -ne $ExpectedSourceDigest) {
                    throw 'Running node source digest does not match the intended build.'
                }
                if ($LaunchMode -eq 'detached' -and $jobCheck -eq 'query_unavailable') {
                    Write-Warning 'Caller Job PID list query is unavailable; verified Explorer COM launch and /api/info source digest (Job detachment could not be verified directly).'
                }
                Write-Host "Verified running source ($LaunchMode): $ExpectedSourceDigest"
                return
            } finally {
                $context.process.Dispose()
            }
        }
        if (([DateTime]::UtcNow - $startTime).TotalSeconds -ge 2) {
            $delta = Read-LocalLogDelta $logSnap
            if ($delta -and -not (Test-LocalLaunchStateAlive $dataDir)) {
                throw "Detached launcher reported an error: $delta"
            }
        }
        Start-Sleep -Milliseconds 250
    }
    $deltaTail = Read-LocalLogDelta $logSnap
    if ($deltaTail) {
        throw "Installed node did not become ready within 45s. Launcher log: $deltaTail"
    }
    if ($lastErr) {
        throw "Installed node verification did not succeed within 45s: $lastErr"
    }
    throw 'Installed node did not become ready within 45s.'
}
