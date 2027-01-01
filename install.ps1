#requires -Version 5.1
[CmdletBinding()]
param(
    [ValidatePattern('^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$')]
    [string]$Version,
    [ValidatePattern('^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$')]
    [string]$Repository = 'jackgan90/Asterhand',
    [ValidatePattern('^[A-Za-z0-9][A-Za-z0-9._-]*$')]
    [string]$ReleaseTag,
    [string]$PackagePath,
    [string]$ManifestPath,
    [string]$LocalBuildPath,
    [string]$LocalRuntimePath,
    [switch]$InitializeLocalCache,
    [scriptblock]$BeforeLocalActivation,
    [scriptblock]$VerifyLocalInstall,
    [ValidatePattern('^[a-f0-9]{64}$')][string]$ExpectedSourceDigest,
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\Asterhand'),
    [string]$DataDir = (Join-Path $env:APPDATA 'Asterhand'),
    [switch]$SkipTailscale,
    [switch]$InstallTailscale,
    [switch]$NoStart,
    [switch]$StopRunning,
    [switch]$StartAfterInstall,
    [switch]$LoginAtStartup,
    [ValidateSet('Auto','Create','Skip','Keep')]
    [string]$DesktopShortcut = 'Auto'
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Set-StrictMode -Version Latest
if ($NoStart -and $StartAfterInstall) { throw 'NoStart and StartAfterInstall cannot be combined.' }
if ($InstallTailscale -and $SkipTailscale) { throw 'InstallTailscale and SkipTailscale cannot be combined.' }
if ($LocalBuildPath -or $InitializeLocalCache) {
    foreach ($name in @('Version','Repository','ReleaseTag','PackagePath','ManifestPath')) {
        if ($PSBoundParameters.ContainsKey($name)) { throw 'Local directory mode cannot select a release or ZIP.' }
    }
} elseif ($LocalRuntimePath -or $BeforeLocalActivation) { throw 'Local runtime and source guard require a local directory candidate.' }
if ($LocalBuildPath -and (-not $LocalRuntimePath -or $InitializeLocalCache)) { throw 'Choose local initialization or a candidate with its runtime.' }
if ($InitializeLocalCache -and ($StopRunning -or $StartAfterInstall -or $BeforeLocalActivation -or $LocalRuntimePath -or $VerifyLocalInstall)) { throw 'Local cache initialization cannot activate a node.' }
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
if (-not [Environment]::Is64BitOperatingSystem -or $env:PROCESSOR_ARCHITECTURE -eq 'ARM64') {
    throw 'This release supports Windows x64. Windows ARM64 is not yet validated.'
}
if ([Environment]::OSVersion.Version.Major -lt 10) { throw 'Windows 10 or later is required.' }

function Resolve-FileSystemPath([string]$Path) {
    $provider = $null
    $drive = $null
    $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path, [ref]$provider, [ref]$drive)
    if ($provider.Name -ne 'FileSystem') { throw 'Installation paths must use the FileSystem provider.' }
    return $resolved
}

function Get-InstallRelease([string]$Repository, [string]$Version, [string]$ReleaseTag,
    [string]$PackagePath, [string]$ManifestPath, [string]$Cache) {
    $requestedVersion = $Version -replace '^v', ''
    if (-not $ManifestPath -and $PackagePath) {
        $ManifestPath = Join-Path (Split-Path -Parent $PackagePath) 'release-manifest.json'
    }
    if (-not $ManifestPath) {
        if ($requestedVersion -and -not $ReleaseTag) { $ReleaseTag = 'v' + $requestedVersion }
        if (-not $ReleaseTag) {
            try {
                $latest = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repository/releases/latest" `
                    -Headers @{Accept='application/vnd.github+json';'User-Agent'='Asterhand-Installer'} -TimeoutSec 30
            } catch {
                throw "Cannot resolve the latest stable release for $Repository. Check network/API availability and that a stable release exists. Use -Version or -ReleaseTag for a published prerelease. $($_.Exception.Message)"
            }
            if ($latest.draft -ne $false -or $latest.prerelease -ne $false) {
                throw 'Latest must identify a published stable release.'
            }
            $ReleaseTag = [string]$latest.tag_name
        }
        if ($ReleaseTag -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$') { throw 'Invalid release tag.' }
        $ManifestPath = Join-Path $Cache "manifest-$ReleaseTag.json"
        Invoke-WebRequest -Uri "https://github.com/$Repository/releases/download/$ReleaseTag/release-manifest.json" `
            -OutFile $ManifestPath -UseBasicParsing
    }
    $manifest = Get-Content -LiteralPath $ManifestPath -Raw | ConvertFrom-Json
    if ($manifest.schema -ne 1 -or $manifest.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$') {
        throw 'Unsupported release manifest schema or version.'
    }
    if ($requestedVersion -and $manifest.version -ne $requestedVersion) { throw 'Release manifest version mismatch.' }
    $manifestTag = $manifest.PSObject.Properties['tag']
    $manifestRepository = $manifest.PSObject.Properties['repository']
    if (-not $ReleaseTag) {
        $ReleaseTag = if ($manifestTag) { [string]$manifestTag.Value } else { 'v' + $manifest.version }
    }
    if ($ReleaseTag -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$') { throw 'Invalid release tag.' }
    if ($manifestTag -and $manifestTag.Value -ne $ReleaseTag) { throw 'Release manifest tag mismatch.' }
    if ($manifestRepository -and $manifestRepository.Value -ne $Repository) { throw 'Release manifest repository mismatch.' }
    return [pscustomobject]@{
        version = [string]$manifest.version
        tag = $ReleaseTag
        base = "https://github.com/$Repository/releases/download/$ReleaseTag"
        manifest = $manifest
    }
}

function Resolve-AppDirectory([string]$Path) {
    $resolved = Resolve-FileSystemPath $Path
    $volumeRoot = [IO.Path]::GetPathRoot($resolved)
    if ($resolved.TrimEnd('\') -eq $volumeRoot.TrimEnd('\') -or
        $resolved.TrimEnd('\') -eq $env:USERPROFILE.TrimEnd('\')) {
        throw 'Use a dedicated application directory, not a drive root or user home.'
    }
    if ($resolved.Contains('"') -or $resolved.Contains("`r") -or $resolved.Contains("`n")) {
        throw 'Invalid application directory.'
    }
    return $resolved
}

function Assert-ChildPath([string]$Path, [string]$Parent) {
    $resolved = [IO.Path]::GetFullPath($Path)
    $prefix = [IO.Path]::GetFullPath($Parent).TrimEnd('\') + '\'
    if (-not $resolved.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
        throw "Path is outside the intended application directory: $resolved"
    }
    return $resolved
}

function Assert-SeparateDirectories([string]$Program, [string]$Data) {
    $programPath = [IO.Path]::GetFullPath($Program).TrimEnd('\')
    $dataPath = [IO.Path]::GetFullPath($Data).TrimEnd('\')
    if ($programPath -eq $dataPath -or
        $programPath.StartsWith($dataPath + '\', [StringComparison]::OrdinalIgnoreCase) -or
        $dataPath.StartsWith($programPath + '\', [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Program and data directories must be separate and must not contain one another.'
    }
}

function Get-VerifiedFile([string]$Url, [string]$Destination, [string]$SHA256) {
    if (Test-Path -LiteralPath $Destination) {
        if ((Get-FileHash -LiteralPath $Destination -Algorithm SHA256).Hash -eq $SHA256) { return }
    }
    $partial = $Destination + '.partial'
    Invoke-WebRequest -Uri $Url -OutFile $partial -UseBasicParsing
    if ((Get-FileHash -LiteralPath $partial -Algorithm SHA256).Hash -ne $SHA256) {
        Remove-Item -LiteralPath $partial -Force
        throw "Checksum verification failed: $Url"
    }
    Move-Item -LiteralPath $partial -Destination $Destination -Force
}

function Expand-SafePackage([string]$Archive, [string]$Destination) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead($Archive)
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $processed = 0
    $nextProgress = 5
    try {
        foreach ($entry in $zip.Entries) {
            $processed++
            if ($watch.Elapsed.TotalSeconds -ge $nextProgress) {
                Write-Host ("Extracting: {0}/{1} entries, {2:n1}s elapsed" -f $processed, $zip.Entries.Count, $watch.Elapsed.TotalSeconds)
                $nextProgress = $watch.Elapsed.TotalSeconds + 5
            }
            if ($entry.FullName.Contains(':') -or [IO.Path]::IsPathRooted($entry.FullName)) {
                throw 'Unsafe path in release archive.'
            }
            $target = Assert-ChildPath (Join-Path $Destination $entry.FullName) $Destination
            $longPath = if ($target.StartsWith('\\')) { '\\?\UNC\' + $target.Substring(2) } else { '\\?\' + $target }
            if ($entry.FullName.EndsWith('/')) {
                [IO.Directory]::CreateDirectory($longPath) | Out-Null
                continue
            }
            [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($longPath)) | Out-Null
            $inputStream = $entry.Open()
            try {
                $outputStream = [IO.File]::Open($longPath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
                try { $inputStream.CopyTo($outputStream); $outputStream.Flush() }
                finally { $outputStream.Dispose() }
            } finally { $inputStream.Dispose() }
        }
    } finally { $zip.Dispose() }
}

function Initialize-Tailscale([string]$Cache, $Dependency) {
    $tailscale = Join-Path $env:ProgramFiles 'Tailscale\tailscale.exe'
    if (-not (Test-Path -LiteralPath $tailscale)) {
        Write-Host 'Cross-NAT access uses Tailscale. The official installer needs Windows administrator approval.'
        Write-Host 'It installs a system network service. Asterhand will not change your router or enable unattended mode.'
        $msi = Join-Path $Cache ("tailscale-setup-$($Dependency.version)-amd64.msi")
        Get-VerifiedFile $Dependency.windows_amd64_url $msi $Dependency.windows_amd64_sha256
        $signature = Get-AuthenticodeSignature -LiteralPath $msi
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'Tailscale') {
            throw 'The Tailscale installer signature is not valid for Tailscale.'
        }
        $installer = Start-Process msiexec.exe -ArgumentList @('/i', ('"' + $msi + '"'), '/passive', '/norestart') -Verb RunAs -WindowStyle Hidden -Wait -PassThru
        if ($installer.ExitCode -notin @(0, 3010)) { throw "Tailscale install failed: $($installer.ExitCode)" }
        if ($installer.ExitCode -eq 3010) { Write-Warning 'Windows requested a restart to finish Tailscale installation.' }
    } else { Write-Host 'Reusing the installed Tailscale client; it will not be upgraded automatically.' }
    if (-not (Test-Path -LiteralPath $tailscale)) { throw 'Tailscale installation did not produce the expected client. Restart Windows if requested, then rerun install.ps1.' }
    & $tailscale version
    if ($LASTEXITCODE -ne 0) { throw 'Installed Tailscale client failed its version check.' }
}

function Get-InstalledVCRuntime {
    $newest = $null
    foreach ($view in @([Microsoft.Win32.RegistryView]::Registry64, [Microsoft.Win32.RegistryView]::Registry32)) {
        $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, $view)
        try {
            $key = $base.OpenSubKey('SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64')
            if ($null -eq $key) { continue }
            try {
                if ($key.GetValue('Installed') -ne 1) { continue }
                $version = $null
                if ([version]::TryParse(([string]$key.GetValue('Version')).TrimStart('v'), [ref]$version)) {
                    if ($null -eq $newest -or $version -gt $newest) { $newest = $version }
                }
            } finally { $key.Dispose() }
        } finally { $base.Dispose() }
    }
    return $newest
}

function Initialize-VCRuntime([string]$Cache, $Dependency) {
    $minimum = [version]$Dependency.version
    $installed = Get-InstalledVCRuntime
    if ($null -ne $installed -and $installed -ge $minimum) {
        Write-Host "Reusing Microsoft VC++ x64 runtime $installed."
        return
    }
    Write-Host "Native runtime components require Microsoft VC++ x64 $minimum. Windows administrator approval is required."
    $installerPath = Join-Path $Cache ("vc_redist.$minimum.x64.exe")
    Get-VerifiedFile $Dependency.windows_amd64_url $installerPath $Dependency.windows_amd64_sha256
    $signature = Get-AuthenticodeSignature -LiteralPath $installerPath
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'Microsoft Corporation') {
        throw 'The VC++ runtime installer signature is not valid for Microsoft.'
    }
    $installer = Start-Process $installerPath -ArgumentList @('/install', '/passive', '/norestart') -Verb RunAs -WindowStyle Hidden -Wait -PassThru
    if ($installer.ExitCode -notin @(0, 3010, 1638)) { throw "VC++ runtime installation failed: $($installer.ExitCode)" }
    $installed = Get-InstalledVCRuntime
    if ($null -eq $installed -or $installed -lt $minimum) { throw 'Microsoft VC++ runtime is still missing or too old. Restart Windows if requested, then rerun install.ps1.' }
    if ($installer.ExitCode -eq 3010) { Write-Warning 'Windows requested a restart to complete the VC++ runtime installation.' }
}

function Get-InstalledWebView2 {
    $newest = $null
    # Match the pure-Go loader: stable Runtime, system installation before user.
    foreach ($hive in @([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryHive]::CurrentUser)) {
        foreach ($view in @([Microsoft.Win32.RegistryView]::Registry32)) {
            $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey($hive, $view)
            try {
                $key = $base.OpenSubKey('SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}')
                if ($null -eq $key) { continue }
                try {
                    $version = $null
                    if ([version]::TryParse([string]$key.GetValue('pv'), [ref]$version)) {
                        if ($version -gt [version]'0.0.0.0') { return $version }
                    }
                } finally { $key.Dispose() }
            } finally { $base.Dispose() }
        }
    }
    return $newest
}

function Initialize-WebView2([string]$Cache, $Dependency) {
    $minimum = [version]$Dependency.minimum_runtime_version
    $installed = Get-InstalledWebView2
    if ($null -ne $installed -and $installed -ge $minimum) {
        Write-Host "Reusing shared WebView2 Runtime $installed; its update policy is unchanged."
        return
    }
    $installerPath = Join-Path $Cache ("webview2-standalone-$($Dependency.version)-x64.exe")
    Get-VerifiedFile $Dependency.windows_amd64_url $installerPath $Dependency.windows_amd64_sha256
    $signature = Get-AuthenticodeSignature -LiteralPath $installerPath
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'Microsoft Corporation') {
        throw 'The WebView2 standalone installer signature is not valid for Microsoft.'
    }
    # A standard-user invocation installs per-user. Never request elevation or
    # change the shared updater policy, and never restart the active node here.
    $installer = Start-Process $installerPath -ArgumentList @('/silent', '/install') -WindowStyle Hidden -Wait -PassThru
    if ($installer.ExitCode -ne 0) { throw "WebView2 preparation failed ($($installer.ExitCode)); the running node was retained. Complete any Windows restart separately, then retry." }
    $installed = Get-InstalledWebView2
    if ($null -eq $installed -or $installed -lt $minimum) { throw 'WebView2 is still unavailable; the running node was retained.' }
}

function Test-WindowsNativeModules([string]$Directory, $Dependencies) {
    $paths = @()
    foreach ($module in $Dependencies.windows_native_modules) {
        if ($module -notmatch '^runtime/node_modules/[A-Za-z0-9@_./-]+\.node$' -or $module -match '(^|/)\.\.(/|$)') { throw 'Invalid native module check path.' }
        $path = Assert-ChildPath (Join-Path $Directory $module) $Directory
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Missing native runtime module: $module" }
        $paths += $path
    }
    if ($paths.Count -eq 0) { throw 'The Windows bundle must declare native component checks.' }
    $node = Join-Path $Directory 'runtime/node/node.exe'
    & $node -e 'for (const file of process.argv.slice(1)) require(file);' @paths
    if ($LASTEXITCODE -ne 0) { throw 'Native runtime module loading failed. Check the Microsoft VC++ runtime installation.' }
}

function Initialize-InstallNative {
    if ('Asterhand.InstallNative' -as [type]) { return }
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;
namespace Asterhand {
    public static class InstallNative {
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
        static extern SafeFileHandle CreateFile(string path, uint access, uint share, IntPtr security, uint creation, uint flags, IntPtr template);
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
        static extern uint GetFinalPathNameByHandle(SafeFileHandle handle, StringBuilder path, uint size, uint flags);
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, ExactSpelling=true, SetLastError=true)]
        static extern int LCMapStringEx(string locale, uint flags, string source, int length, StringBuilder destination, int capacity, IntPtr version, IntPtr reserved, IntPtr sort);
        [DllImport("kernel32.dll", SetLastError=true)]
        static extern SafeFileHandle OpenProcess(uint access, bool inherit, int pid);
        [DllImport("kernel32.dll", SetLastError=true)]
        static extern bool GetProcessTimes(SafeFileHandle handle, out long created, out long exited, out long kernel, out long user);
        [DllImport("kernel32.dll", SetLastError=true)]
        static extern bool GetExitCodeProcess(SafeFileHandle handle, out uint code);
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
        static extern bool QueryFullProcessImageName(SafeFileHandle handle, uint flags, StringBuilder path, ref uint size);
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
        public static string LaunchLockKey(string path) {
            // Match internal/launch's Windows filesystem casing, not .NET's
            // Unicode casing tables. Hash the resulting string as UTF-8.
            string source = CanonicalDirectory(path);
            const uint lowercase = 0x00000100;
            // Include the terminator for StringBuilder marshalling on .NET Framework.
            int count = LCMapStringEx("", lowercase, source, -1, null, 0, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero);
            if (count == 0) throw new Win32Exception(Marshal.GetLastWin32Error());
            var result = new StringBuilder(count);
            if (LCMapStringEx("", lowercase, source, -1, result, result.Capacity, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero) == 0)
                throw new Win32Exception(Marshal.GetLastWin32Error());
            return result.ToString();
        }
        // Hold the directory without delete sharing while traversing its children.
        // Never open the target of a reparse point during removal.
        public static SafeFileHandle PinDirectory(string path) {
            const uint listDirectory = 1, shareReadWrite = 3, backupAndOpenReparsePoint = 0x02200000;
            var h = CreateFile(path, listDirectory, shareReadWrite, IntPtr.Zero, 3, backupAndOpenReparsePoint, IntPtr.Zero);
            if (h.IsInvalid) throw new Win32Exception(Marshal.GetLastWin32Error());
            try {
                var attrs = File.GetAttributes(path);
                if ((attrs & (FileAttributes.Directory | FileAttributes.ReparsePoint)) != FileAttributes.Directory)
                    throw new IOException("Expected a plain directory: " + path);
                return h;
            } catch { h.Dispose(); throw; }
        }
        [StructLayout(LayoutKind.Sequential)]
        struct FileStandardInfo {
            public long allocationSize, endOfFile;
            public uint numberOfLinks;
            public byte deletePending, directory;
        }
        [DllImport("kernel32.dll", SetLastError=true)]
        static extern bool GetFileInformationByHandleEx(SafeFileHandle file, int infoClass, out FileStandardInfo info, uint length);
        public sealed class VisitProgress {
            readonly Stopwatch watch;
            readonly Func<double> clock;
            readonly Action<string, long, double> report;
            readonly double interval;
            double next;
            public long Files;
            public string Phase;
            public VisitProgress(double firstDelay, double interval, Action<string, long, double> report, Func<double> clock) {
                this.watch = clock == null ? Stopwatch.StartNew() : null;
                this.clock = clock;
                this.next = firstDelay;
                this.interval = interval > 0 ? interval : 10.0;
                this.report = report;
            }
            public void ResetPhase(string phase) {
                Phase = phase;
                Files = 0;
            }
            public void Step(bool countFile) {
                if (countFile) Files++;
                if (report == null) return;
                double now = clock != null ? clock() : watch.Elapsed.TotalSeconds;
                if (now < next) return;
                do { next += interval; } while (next <= now);
                report(Phase, Files, now);
            }
        }
        public static VisitProgress CreateProgress(double firstDelay, double interval, Action<string, long, double> report, Func<double> clock) {
            return new VisitProgress(firstDelay, interval, report, clock);
        }
        static void CheckRetiredFile(string path) {
            // Request DELETE | FILE_READ_ATTRIBUTES with exclusive sharing and
            // no reparse traversal. Avoiding GENERIC_READ prevents real-time AV
            // content scans while still enforcing NTFS share conflicts, delete
            // permissions, and link-count checks without clearing ReadOnly.
            const uint deleteAndReadAttributes = 0x00010080;
            using (var h = CreateFile(path, deleteAndReadAttributes, 0, IntPtr.Zero, 3, 0x00200000, IntPtr.Zero)) {
                if (h.IsInvalid) throw new Win32Exception(Marshal.GetLastWin32Error());
                FileStandardInfo info;
                if (!GetFileInformationByHandleEx(h, 1, out info, (uint)Marshal.SizeOf(typeof(FileStandardInfo))))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
                if (info.numberOfLinks != 1) throw new IOException("Shared file: " + path);
            }
        }
        // Check the entire tree before changing any files. During the second
        // pass the shared runtime link has already been unlinked by itself.
        public static void VisitVersion(string path, bool skipRuntimeLink, bool remove) {
            VisitVersion(path, skipRuntimeLink, remove, null);
        }
        public static void VisitVersion(string path, bool skipRuntimeLink, bool remove, VisitProgress progress) {
            // Match Expand-SafePackage. Native CreateFile still enforces MAX_PATH
            // on otherwise valid, deeply nested Node dependencies.
            if (!path.StartsWith(@"\\?\", StringComparison.Ordinal)) {
                path = path.StartsWith(@"\\", StringComparison.Ordinal)
                    ? @"\\?\UNC\" + path.Substring(2) : @"\\?\" + path;
            }
            using (PinDirectory(path)) {
                foreach (var entry in new DirectoryInfo(path).EnumerateFileSystemInfos()) {
                    if (skipRuntimeLink && entry.Name == "runtime") continue;
                    if ((entry.Attributes & FileAttributes.ReparsePoint) != 0)
                        throw new IOException("Unexpected link in version: " + entry.FullName);
                    if (entry is DirectoryInfo) {
                        VisitVersion(entry.FullName, false, remove, progress);
                        if (remove) Directory.Delete(entry.FullName, false);
                        if (progress != null) progress.Step(false);
                    } else if (!remove) {
                        CheckRetiredFile(entry.FullName);
                        if (progress != null) progress.Step(true);
                    } else {
                        if ((entry.Attributes & FileAttributes.ReadOnly) != 0)
                            entry.Attributes &= ~FileAttributes.ReadOnly;
                        entry.Delete();
                        if (progress != null) progress.Step(true);
                    }
                }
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
    }
}
'@
}

function Get-InstallFolder([string]$Kind) {
    $folder = if ($Kind -eq 'Desktop') { 'DesktopDirectory' } else { 'Startup' }
    $path = [Environment]::GetFolderPath($folder)
    if (-not $path) { throw "The current user's $Kind folder is unavailable." }
    return $path
}

function Get-InstallShortcut([string]$Path) {
    return (New-Object -ComObject WScript.Shell).CreateShortcut($Path)
}

function Test-OwnedShortcut([string]$Path, [string]$Program) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $false }
    $link = Get-InstallShortcut $Path
    if ($link.TargetPath -eq (Join-Path $Program 'AsterhandLauncher.exe')) { return $true }
    $powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    $legacy = '-NoProfile -WindowStyle Hidden -File "' + (Join-Path $Program 'start.ps1') + '" -NoBrowser'
    return $link.TargetPath -eq $powershell -and $link.Arguments -eq $legacy
}

function Test-InstallerInteractive {
    if ($Host.Name -ne 'ConsoleHost' -or -not [Environment]::UserInteractive) { return $false }
    if ([Environment]::GetCommandLineArgs() -match '^-NonInteractive$') { return $false }
    try { return -not ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) }
    catch { return $false }
}

function Select-DesktopShortcut([string]$Mode, [bool]$HasLauncher, [bool]$Upgrade, [bool]$Owned) {
    if (-not $HasLauncher) {
        if ($Mode -eq 'Create') { throw 'This older package has no desktop launcher. Select a newer package or use -DesktopShortcut Skip.' }
        Write-Host 'This package uses the legacy start.ps1 entry; no desktop icon will be created.'
        return $false
    }
    if ($Mode -eq 'Create') { return $true }
    if ($Mode -eq 'Skip') { return $false }
    if ($Mode -eq 'Keep' -or $Upgrade) { return $Owned }
    if (-not (Test-InstallerInteractive)) {
        Write-Host 'Non-interactive installation: desktop icon skipped. Use -DesktopShortcut Create to request one.'
        return $false
    }
    $answer = Read-Host 'Create an Asterhand desktop icon? [Y/n]'
    if ($answer -notmatch '^(?i:y|yes|n|no)?$') { throw 'Choose Y or N, or specify -DesktopShortcut Create/Skip.' }
    return $answer -notmatch '^(?i:n|no)$'
}

function Set-InstallShortcut([string]$Path, [string]$Program, [bool]$Startup, [bool]$HasLauncher) {
    if ((Test-Path -LiteralPath $Path) -and -not (Test-OwnedShortcut $Path $Program)) {
        throw "A shortcut belonging to another application or installation already exists: $Path"
    }
    New-Item -ItemType Directory -Path (Split-Path -Parent $Path) -Force | Out-Null
    $shortcut = Get-InstallShortcut $Path
    if ($HasLauncher) {
        $shortcut.TargetPath = Join-Path $Program 'AsterhandLauncher.exe'
        $shortcut.Arguments = if ($Startup) { '--no-browser' } else { '' }
        $shortcut.IconLocation = $shortcut.TargetPath + ',0'
    } else {
        $shortcut.TargetPath = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
        $shortcut.Arguments = '-NoProfile -WindowStyle Hidden -File "' + (Join-Path $Program 'start.ps1') + '" -NoBrowser'
    }
    $shortcut.WorkingDirectory = $Program
    $shortcut.Description = 'Asterhand - personal assistant across your devices'
    $shortcut.WindowStyle = 7
    $shortcut.Save()
}

function Get-StartupApprovalSubkey { return 'Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder' }
function Get-StartupApprovalSnapshot([string]$Name) {
    $ro = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey((Get-StartupApprovalSubkey), $false)
    if ($null -eq $ro) { return $null }
    try { return $ro.GetValue($Name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) } finally { $ro.Dispose() }
}
function Restore-StartupApprovalOverride([string]$Name, $PreviousValue) {
    if ($null -eq $PreviousValue) { return }
    $rw = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey((Get-StartupApprovalSubkey), $true)
    if ($null -eq $rw) { return }
    try { $rw.SetValue($Name, $PreviousValue, [Microsoft.Win32.RegistryValueKind]::Binary) } finally { $rw.Dispose() }
}
function Open-StartupApprovalWriteKey([string]$Name) {
    $subkey = Get-StartupApprovalSubkey
    $ro = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($subkey, $false)
    if ($null -eq $ro) { return $null }
    try { if ($null -eq $ro.GetValue($Name)) { return $null } } finally { $ro.Dispose() }
    $rw = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($subkey, $true)
    if ($null -eq $rw) { throw "Cannot write Windows startup approval registry key: HKCU:\$subkey" }
    return $rw
}
function Test-StartupApprovalClearable([string]$Name) { $k = Open-StartupApprovalWriteKey $Name; if ($null -ne $k) { $k.Dispose() } }
function Clear-StartupApprovalOverride([string]$Name) {
    $k = Open-StartupApprovalWriteKey $Name; if ($null -eq $k) { return }
    try { $k.DeleteValue($Name, $false) } finally { $k.Dispose() }
}
function Enter-InstallMutex([string]$Name, [int]$TimeoutMs, [string]$TimeoutMessage) {
    $mutex = New-Object Threading.Mutex($false, $Name)
    $acquired = $false
    try {
        try { $acquired = $mutex.WaitOne($TimeoutMs) } catch [Threading.AbandonedMutexException] { $acquired = $true }
        if (-not $acquired) { throw $TimeoutMessage }
        return $mutex
    } finally { if (-not $acquired) { $mutex.Dispose() } }
}
function Enter-InstallStartupLock([string]$StartupDir) {
    return Enter-InstallMutex (Get-StartupMutexName $StartupDir) 5000 'Another Asterhand startup update is in progress. Retry shortly.'
}
function Exit-InstallStartupLock($Mutex) { if ($null -ne $Mutex) { try { $Mutex.ReleaseMutex() } finally { $Mutex.Dispose() } } }
function Assert-InstallShortcutsReady([string]$Program, [bool]$DesktopEnabled, [bool]$EnableStartup) {
    $desktopPath = Join-Path (Get-InstallFolder 'Desktop') 'Asterhand.lnk'
    if ($DesktopEnabled -and (Test-Path -LiteralPath $desktopPath) -and -not (Test-OwnedShortcut $desktopPath $Program)) {
        throw "Asterhand will not overwrite a shortcut from another installation: $desktopPath"
    }
    $startupPath = Join-Path (Get-InstallFolder 'Startup') 'Asterhand.lnk'
    $mutex = Enter-InstallStartupLock (Get-InstallFolder 'Startup')
    try {
        $ownedStartup = Test-OwnedShortcut $startupPath $Program
        if (($EnableStartup -or $ownedStartup) -and (Test-Path -LiteralPath $startupPath) -and -not $ownedStartup) {
            throw "Asterhand will not overwrite a shortcut from another installation: $startupPath"
        }
        if ($EnableStartup) { Test-StartupApprovalClearable 'Asterhand.lnk' }
    } finally { Exit-InstallStartupLock $mutex }
}
function Update-InstallShortcuts([string]$Program, [bool]$DesktopEnabled, [bool]$HasLauncher, [bool]$EnableStartup) {
    $desktopPath = Join-Path (Get-InstallFolder 'Desktop') 'Asterhand.lnk'
    $startupDir = Get-InstallFolder 'Startup'; $startupPath = Join-Path $startupDir 'Asterhand.lnk'; $startupApplied = $false
    $mutex = Enter-InstallStartupLock $startupDir
    try {
        Assert-InstallShortcutsReady $Program $DesktopEnabled $EnableStartup
        $ownedDesktop = Test-OwnedShortcut $desktopPath $Program; $ownedStartup = Test-OwnedShortcut $startupPath $Program
        $startupApplied = ($EnableStartup -or $ownedStartup)
        try {
            if ($DesktopEnabled) { Set-InstallShortcut $desktopPath $Program $false $HasLauncher }
            elseif ($ownedDesktop) { Remove-Item -LiteralPath $desktopPath -Force }
            if ($startupApplied) {
                Set-InstallShortcut $startupPath $Program $true $HasLauncher
                if ($EnableStartup) { Clear-StartupApprovalOverride 'Asterhand.lnk' }
            }
        } catch {
            if ($startupApplied -and -not $ownedStartup -and (Test-OwnedShortcut $startupPath $Program)) { Remove-Item -LiteralPath $startupPath -Force -ErrorAction SilentlyContinue }
            if ($DesktopEnabled -and -not $ownedDesktop -and (Test-OwnedShortcut $desktopPath $Program)) { Remove-Item -LiteralPath $desktopPath -Force -ErrorAction SilentlyContinue }
            throw
        }
    } finally { Exit-InstallStartupLock $mutex }
    Write-Host ('Desktop icon: ' + $(if ($DesktopEnabled) { 'created/preserved' } else { 'skipped' }))
    if ($startupApplied) { Write-Host 'Startup after this Windows user logs in is enabled; no window will open automatically.' }
}

function Get-InstallMutexName([string]$Prefix, [string]$Path) {
    Initialize-InstallNative
    $canonical = [Asterhand.InstallNative]::LaunchLockKey($Path)
    $sha = [Security.Cryptography.SHA256]::Create()
    try { $digest = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($canonical)) }
    finally { $sha.Dispose() }
    return $Prefix + ([BitConverter]::ToString($digest).Replace('-', '').ToLowerInvariant())
}

function Get-LaunchMutexName([string]$Data) { return Get-InstallMutexName 'Local\AsterhandLaunch-' $Data }

function Get-StartupMutexName([string]$StartupDir) { return Get-InstallMutexName 'Local\AsterhandStartup-' $StartupDir }

function Assert-NoPendingLaunch([string]$Data) {
    $path = Join-Path $Data 'launch-state.json'
    if (-not (Test-Path -LiteralPath $path)) { return }
    try {
        $record = Get-Content -LiteralPath $path -Raw | ConvertFrom-Json
        if ($record.pid -le 0 -or $record.created -le 0 -or -not [IO.Path]::IsPathRooted($record.executable)) { throw 'Invalid launch record.' }
        if ([Asterhand.InstallNative]::LaunchStillRunning($record.pid, $record.created, $record.executable)) {
            throw 'Asterhand is still running or starting.'
        }
    } catch { throw "Cannot safely activate this installation. Stop the node and inspect $path before retrying. $($_.Exception.Message)" }
}

function Invoke-InstallNodeAPI([string]$Address, [string]$Path, [string]$Method, $Cookies, $Body, [string]$CSRF) {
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

function Stop-InstallNode([string]$Data, [string]$Program) {
    $runtimePath = Join-Path $Data 'runtime.json'
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    # A launch may not have published runtime.json yet. Preserve uncertain state.
    while (-not (Test-Path -LiteralPath $runtimePath)) {
        try { Assert-NoPendingLaunch $Data; return }
        catch {
            if ([DateTime]::UtcNow -ge $deadline) { throw }
            Start-Sleep -Milliseconds 200
        }
    }
    $context = Get-InstallNodeContext $Data $Program
    if ($null -eq $context) { return }
    try {
        Write-Host 'Stopping this installation node; local in-flight work will require reconciliation after restart.'
        $null = Invoke-InstallNodeAPI $context.origin '/api/stop' 'POST' $context.cookies @{} $context.csrf
        if (-not $context.process.WaitForExit(30000)) { throw 'The node did not stop within 30 seconds. Inspect its logs and retry.' }
    } finally { $context.process.Dispose() }
}

function Get-InstallNodeContext([string]$Data, [string]$Program) {
    $runtime = Get-Content -LiteralPath (Join-Path $Data 'runtime.json') -Raw | ConvertFrom-Json
    if ($runtime.pid -le 0) { throw 'Invalid node process ID; inspect runtime.json.' }
    $process = Get-Process -Id $runtime.pid -ErrorAction SilentlyContinue
    if ($null -eq $process) { return }
    try {
        $executable = $process.MainModule.FileName
        $created = $process.StartTime.ToFileTimeUtc()
        Initialize-InstallNative
        $versions = [Asterhand.InstallNative]::CanonicalDirectory((Join-Path $Program 'versions'))
        $parent = [Asterhand.InstallNative]::CanonicalDirectory((Split-Path -Parent $executable))
        $null = Assert-ChildPath $parent $versions
        if ((Split-Path -Leaf $executable) -ne 'asterhand.exe') { throw 'The running process is not owned by this installation.' }
        if (-not [Asterhand.InstallNative]::LaunchStillRunning($runtime.pid, $created, $executable)) { throw 'Node process identity changed.' }
        $address = [uri]('http://' + $runtime.address)
        $ip = $null
        if ($address.UserInfo -or $address.AbsolutePath -ne '/' -or $address.Query -or $address.Fragment -or
            -not [Net.IPAddress]::TryParse($address.DnsSafeHost, [ref]$ip) -or -not [Net.IPAddress]::IsLoopback($ip)) {
            throw 'The node address must be a loopback IP and port.'
        }
        $origin = $address.GetLeftPart([UriPartial]::Authority)
        $cookies = New-Object Net.CookieContainer
        $health = Invoke-InstallNodeAPI $origin '/health' 'GET' $cookies $null ''
        $config = Get-Content -LiteralPath (Join-Path $Data 'config.json') -Raw | ConvertFrom-Json
        $healthPID = $health.PSObject.Properties['pid']
        if (-not $config.node_id -or $health.node_id -ne $config.node_id -or ($healthPID -and $healthPID.Value -ne $runtime.pid)) {
            throw 'The node health identity does not match the installation.'
        }
        if (-not [Asterhand.InstallNative]::LaunchStillRunning($runtime.pid, $created, $executable)) { throw 'Node process identity changed.' }
        $token = [IO.File]::ReadAllText((Join-Path $Data 'web-login.token'))
        $login = Invoke-InstallNodeAPI $origin '/api/login' 'POST' $cookies @{token=$token} ''
        $token = $null
        return @{process=$process;origin=$origin;cookies=$cookies;csrf=$login.csrf;executable=$executable}
    } catch { $process.Dispose(); throw }
}

function Enter-InstallActivation([string[]]$DataDirectories, [string]$Program, [switch]$StopRunning) {
    $held = [pscustomobject]@{mutexes=(New-Object Collections.ArrayList);files=(New-Object Collections.ArrayList)}
    try {
        $targets = @{}
        foreach ($data in $DataDirectories) {
            New-Item -ItemType Directory -Path $data -Force | Out-Null
            $targets[(Get-LaunchMutexName $data)] = $data
        }
        foreach ($name in @($targets.Keys | Sort-Object)) {
            $mutex = Enter-InstallMutex $name 20000 'Asterhand is starting or another installation is active. Wait for it to finish, then retry.'
            $held.mutexes.Add($mutex) | Out-Null
            $data = $targets[$name]
            if ($StopRunning) { Stop-InstallNode $data $Program }
            Assert-NoPendingLaunch $data
            $lockPath = Join-Path $data 'service.lock'
            $options = if (Test-Path -LiteralPath $lockPath) { [IO.FileOptions]::None } else { [IO.FileOptions]::DeleteOnClose }
            try { $lock = New-Object IO.FileStream($lockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 1, $options) }
            catch { throw "Asterhand is running, or its data directory is not writable. Stop the node before installing: $data" }
            $held.files.Add($lock) | Out-Null
        }
        return $held
    } catch { Exit-InstallActivation $held; throw }
}

function Exit-InstallActivation($Held) {
    if ($null -eq $Held) { return }
    foreach ($file in $Held.files) { $file.Dispose() }
    foreach ($mutex in $Held.mutexes) { $mutex.ReleaseMutex(); $mutex.Dispose() }
}

function Publish-InstallDirectory([string]$Source, [string]$Destination) {
    $delays = @(100, 200, 400, 800)
    for ($attempt = 0; ; $attempt++) {
        try {
            # Move-Item can fall back to moving files through the runtime junction.
            [IO.Directory]::Move($Source, $Destination)
            return
        } catch {
            $code = $_.Exception.GetBaseException().HResult
            # Windows may report access denied when a descendant has an open handle.
            if ($attempt -ge $delays.Count -or $code -notin @(0x80070005, 0x80070020, 0x80070021)) { throw }
            Write-Host ("Retrying installation directory rename in {0} ms (0x{1:X8}): {2}" -f $delays[$attempt], $code, $Destination)
            Start-Sleep -Milliseconds $delays[$attempt]
        }
    }
}

function Write-AtomicInstallFile([string]$Destination, [scriptblock]$Writer) {
    $temporary = $Destination + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        & $Writer $temporary
        if (Test-Path -LiteralPath $Destination) { [IO.File]::Replace($temporary, $Destination, [NullString]::Value) }
        else { [IO.File]::Move($temporary, $Destination) }
    } finally { if (Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary -Force } }
}

function Publish-InstallFile([string]$Source, [string]$Destination) {
    Write-AtomicInstallFile $Destination { param($temporary) Copy-Item -LiteralPath $Source -Destination $temporary }
}

function Write-InstallRecord($Record, [string]$Destination) {
    Write-AtomicInstallFile $Destination { param($temporary) $Record | ConvertTo-Json | Set-Content -LiteralPath $temporary -Encoding UTF8 }
}

function Resolve-InstallCanonicalPath([string]$Path) {
    Initialize-InstallNative
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
    if ($null -ne $item) { return [Asterhand.InstallNative]::CanonicalDirectory($Path) }
    $parent = Split-Path -Parent $Path
    if (-not $parent -or $parent -eq $Path) { throw 'Cannot resolve installation path.' }
    return Join-Path (Resolve-InstallCanonicalPath $parent) (Split-Path -Leaf $Path)
}

function Assert-LocalInstallFile([string]$Root, [string]$Relative) {
    if ($Relative -notmatch '^[^:\\]+$' -or $Relative -match '(^/|(^|/)\.{1,2}(/|$)|//|[. ](/|$))') { throw 'Invalid local receipt path.' }
    $path = $Root
    foreach ($part in @('') + @($Relative.Split('/'))) {
        if ($part) { $path = Join-Path $path $part }
        $item = Get-Item -LiteralPath $path -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected local candidate reparse point.' }
    }
    if ($item.PSIsContainer) { throw 'Local receipt requires a regular file.' }
    return $item
}

function Assert-LocalInstallFiles([string]$Root, $Files) {
    $seen = @{}
    if (@($Files).Count -eq 0) { throw 'Empty local file receipt.' }
    foreach ($file in $Files) {
        if ($seen.ContainsKey($file.path) -or $file.sha256 -notmatch '^[a-f0-9]{64}$' -or $file.size -lt 0) { throw 'Invalid or duplicate local receipt.' }
        $seen[$file.path] = $true
        $item = Assert-LocalInstallFile $Root $file.path
        if ($item.Length -ne $file.size -or (Get-FileHash -LiteralPath $item.FullName).Hash -ne $file.sha256) { throw "Local checksum mismatch: $($file.path)" }
    }
}

function Assert-LocalApplicationInventory([string]$Root, $Files) {
    $expected = @{'local-build.json'=$true}
    foreach ($file in $Files) { $expected[$file.path] = $true }
    $pending = New-Object 'Collections.Generic.Stack[string]'
    $pending.Push($Root)
    $count = 0
    while ($pending.Count) {
        foreach ($item in Get-ChildItem -LiteralPath $pending.Pop() -Force) {
            if ($item.FullName -eq (Join-Path $Root 'runtime')) { continue }
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected application reparse point.' }
            if ($item.PSIsContainer) { $pending.Push($item.FullName); continue }
            $relative = $item.FullName.Substring($Root.TrimEnd('\').Length+1).Replace('\','/')
            if (-not $expected.ContainsKey($relative)) { throw "Unexpected application file: $relative" }
            $count++
        }
    }
    if ($count -ne $expected.Count) { throw 'Application file inventory mismatch.' }
}

function Get-LocalInstallId([string]$AppHash, [string]$Generation, [string]$RuntimeHash) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($AppHash+':'+$Generation+':'+$RuntimeHash)))).Replace('-','').ToLowerInvariant() }
    finally { $sha.Dispose() }
}

function Read-LocalInstallCandidate([string]$Application, [string]$Runtime, [string]$Program) {
    $manifestFile = Assert-LocalInstallFile $Application 'local-build.json'
    $app = Get-Content -LiteralPath $manifestFile.FullName -Raw | ConvertFrom-Json
    if ($app.schema -ne 1 -or $app.kind -ne 'local-application' -or $app.source_sha256 -notmatch '^[a-f0-9]{64}$' -or
        $app.dependency_key -notmatch '^[a-f0-9]{64}$' -or $app.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$') { throw 'Invalid local application identity.' }
    Assert-LocalInstallFiles $Application $app.files
    Assert-LocalApplicationInventory $Application $app.files
    if (Test-Path -LiteralPath (Join-Path $Application 'runtime')) { throw 'Application input must not supply a runtime directory.' }
    foreach ($required in @('asterhand.exe','asterhand-mcp.exe','asterhand-cli.exe','AsterhandLauncher.exe','AsterhandInputHost.exe','input-host.json','AsterhandManagementHost.exe','management-host.json',
        'AsterhandRecorder.exe','recorder.json','AsterhandMediaDecoder.exe','media-decoder.json','packaging/dependencies.json','packaging/runtime-lock.json','packaging/start.ps1','packaging/configure-firewall.ps1')) {
        if ($required -notin @($app.files.path)) { throw "Missing local application entry: $required" }
    }
    foreach ($manifest in @('input-host.json','management-host.json','recorder.json','media-decoder.json')) {
        $identity = Get-Content -LiteralPath (Join-Path $Application $manifest) -Raw | ConvertFrom-Json
        $wrongHash = $manifest -eq 'management-host.json' -and $identity.sha256 -ne (Get-FileHash -LiteralPath (Join-Path $Application 'AsterhandManagementHost.exe')).Hash
        if ($wrongHash -or $identity.schema -ne 1 -or $identity.version -ne $app.version -or
            $identity.source_sha256 -ne $app.source_sha256) { throw "Local application identity does not match $manifest." }
    }
    $generation = Split-Path -Leaf $Runtime
    $runtimeRoot = Join-Path $Program 'local-runtimes'
    if ($generation -notmatch ('^'+$app.dependency_key+'-[a-f0-9]{32}$') -or
        $Runtime -ne (Join-Path $runtimeRoot $generation)) { throw 'Runtime generation is outside this installation.' }
    $receiptFile = Assert-LocalInstallFile $runtimeRoot ($generation+'/runtime-receipt.json')
    $runtimeReceipt = Get-Content -LiteralPath $receiptFile.FullName -Raw | ConvertFrom-Json
    if ($runtimeReceipt.schema -ne 1 -or $runtimeReceipt.key -ne $app.dependency_key -or $runtimeReceipt.generation -ne $generation -or
        $runtimeReceipt.catalog_sha256 -ne (Get-FileHash -LiteralPath (Join-Path $Application 'packaging/dependencies.json')).Hash) { throw 'Runtime receipt identity mismatch.' }
    Assert-LocalInstallFiles $Runtime $runtimeReceipt.files
    if ((Get-FileHash -LiteralPath (Join-Path $Runtime 'package-lock.json')).Hash -ne (Get-FileHash -LiteralPath (Join-Path $Application 'packaging/runtime-lock.json')).Hash) { throw 'Runtime lock mismatch.' }
    $requiredPaths = @('node/node.exe','package.json','package-lock.json')
    $catalog = Get-Content -LiteralPath (Join-Path $Application 'packaging/dependencies.json') -Raw | ConvertFrom-Json
    foreach ($component in $catalog.components) {
        $prefix = 'node_modules/' + $component.package + '/'
        $requiredPaths += $prefix + 'package.json'
        $metadataFile = Assert-LocalInstallFile $Runtime ($prefix+'package.json')
        $metadata = Get-Content -LiteralPath $metadataFile.FullName -Raw | ConvertFrom-Json
        foreach ($name in @('main','module','bin')) {
            $property = $metadata.PSObject.Properties[$name]
            if (-not $property) { continue }
            $entries = if ($property.Value -is [string]) { @($property.Value) } else { @($property.Value.PSObject.Properties.Value) }
            foreach ($entry in $entries) { $requiredPaths += $prefix + ($entry -replace '^\./','') }
        }
    }
    foreach ($module in $catalog.windows_native_modules) {
        if (-not $module.StartsWith('runtime/')) { throw 'Invalid native module path.' }
        $requiredPaths += $module.Substring(8)
    }
    foreach ($required in $requiredPaths) {
        if ($required -notin @($runtimeReceipt.files.path)) { throw 'Missing critical runtime receipt entry.' }
    }
    $appHash = (Get-FileHash -LiteralPath $manifestFile.FullName).Hash.ToLowerInvariant()
    $runtimeHash = (Get-FileHash -LiteralPath $receiptFile.FullName).Hash.ToLowerInvariant()
    $id = Get-LocalInstallId $appHash $generation $runtimeHash
    return @{app=$app;id=$id;runtime=$Runtime;generation=$generation;runtime_sha256=$runtimeHash;application_sha256=$appHash}
}

function Assert-LocalVersion([string]$Directory, $Local) {
    Assert-LocalInstallFiles $Directory $Local.app.files
    Assert-LocalApplicationInventory $Directory $Local.app.files
    if ((Get-FileHash -LiteralPath (Join-Path $Directory 'local-build.json')).Hash -ne $Local.application_sha256) { throw 'Installed application receipt mismatch.' }
    $link = Get-Item -LiteralPath (Join-Path $Directory 'runtime') -Force
    if (-not ($link.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $link.LinkType -ne 'Junction' -or
        [Asterhand.InstallNative]::CanonicalDirectory($link.FullName) -ne [Asterhand.InstallNative]::CanonicalDirectory($Local.runtime)) { throw 'Installed runtime junction mismatch.' }
}

function Assert-InstallBundleHealthy([string]$Directory, [string]$ExpectedVersion, [string]$VersionError, [string]$BundleError) {
    $candidate = Join-Path $Directory 'asterhand.exe'
    if ((& $candidate version) -ne $ExpectedVersion -or $LASTEXITCODE -ne 0) { throw $VersionError }
    & $candidate bundle-check --directory $Directory
    if ($LASTEXITCODE -ne 0) { throw $BundleError }
}

function Resolve-InstallCandidate([string]$InstallDir, [string]$Cache, [string]$Repository, [string]$Version,
    [string]$ReleaseTag, [string]$PackagePath, [string]$ManifestPath, [string]$LocalBuildPath,
    [string]$LocalRuntimePath, [string]$ExpectedSourceDigest) {
    if ($LocalBuildPath) {
        $local = Read-LocalInstallCandidate $LocalBuildPath $LocalRuntimePath $InstallDir
        if ($ExpectedSourceDigest -and $ExpectedSourceDigest -ne $local.app.source_sha256) { throw 'Local source identity mismatch.' }
        Write-Host "Installing local application $($local.app.version) ($($local.app.source_sha256.Substring(0,12)))."
        return @{ version = $local.app.version; versionName = ('local-' + $local.id); expectedSourceDigest = $local.app.source_sha256; local = $local; package = $null; packagePath = $PackagePath }
    }
    $release = Get-InstallRelease $Repository $Version $ReleaseTag $PackagePath $ManifestPath $Cache
    Write-Host "Installing Asterhand $($release.version) from $Repository ($($release.tag))."
    $package = @($release.manifest.packages | Where-Object { $_.os -eq 'windows' -and $_.arch -eq 'amd64' })
    if ($package.Count -ne 1 -or $package[0].sha256 -notmatch '^[a-fA-F0-9]{64}$') { throw 'Missing or invalid Windows package manifest.' }
    $package = $package[0]
    if ($package.file -notmatch '^asterhand-[A-Za-z0-9.-]+-windows-amd64\.zip$') { throw 'Invalid release package filename.' }
    if (-not $PackagePath) {
        $PackagePath = Join-Path $Cache $package.file
        Get-VerifiedFile "$($release.base)/$($package.file)" $PackagePath $package.sha256
    }
    if ((Get-FileHash -LiteralPath $PackagePath -Algorithm SHA256).Hash -ne $package.sha256) { throw 'Release package checksum mismatch.' }
    if ((Get-Item -LiteralPath $PackagePath).Length -ne $package.size) { throw 'Release package size mismatch.' }
    return @{ version = $release.version; versionName = ($release.version + '-' + $package.sha256.Substring(0, 12)); expectedSourceDigest = $ExpectedSourceDigest; local = $null; package = $package; packagePath = $PackagePath }
}

function Install-CandidateVersion([string]$VersionDir, [string]$Staging, $Candidate, [string]$LocalBuildPath) {
    if (-not (Test-Path -LiteralPath $VersionDir)) {
        if ($LocalBuildPath) {
            New-Item -ItemType Directory -Path $Staging | Out-Null
            foreach ($file in $Candidate.local.app.files) {
                $target = Assert-ChildPath (Join-Path $Staging $file.path) $Staging
                [IO.Directory]::CreateDirectory((Split-Path -Parent $target)) | Out-Null
                Copy-Item -LiteralPath (Join-Path $LocalBuildPath $file.path) -Destination $target
            }
            Copy-Item -LiteralPath (Join-Path $LocalBuildPath 'local-build.json') -Destination $Staging
            New-Item -ItemType Junction -Path (Join-Path $Staging 'runtime') -Target $Candidate.local.runtime | Out-Null
            Assert-LocalVersion $Staging $Candidate.local
        } else {
            Write-Host 'Extracting the verified runtime bundle. This may take several minutes.'
            Expand-SafePackage $Candidate.packagePath $Staging
        }
        Assert-InstallBundleHealthy $Staging $Candidate.version 'Asterhand version check failed.' 'Bundled dependency check failed.'
        Publish-InstallDirectory $Staging $VersionDir
    }
    if ($LocalBuildPath) { Assert-LocalVersion $VersionDir $Candidate.local }
    Assert-InstallBundleHealthy $VersionDir $Candidate.version 'Installed Asterhand version check failed.' 'Installed bundle health check failed.'
}

function Publish-InstallActivation([string]$InstallDir, [string]$DataDir, [string]$VersionDir, $Candidate,
    [string]$LocalBuildPath, $Previous, [string]$RecordPath, [string]$DesktopShortcut, [bool]$LoginAtStartup) {
    $hasLauncher = Test-Path -LiteralPath (Join-Path $VersionDir 'AsterhandLauncher.exe') -PathType Leaf
    $hasMCP = Test-Path -LiteralPath (Join-Path $VersionDir 'asterhand-mcp.exe') -PathType Leaf
    $hasCLI = Test-Path -LiteralPath (Join-Path $VersionDir 'asterhand-cli.exe') -PathType Leaf
    $desktopPath = Join-Path (Get-InstallFolder 'Desktop') 'Asterhand.lnk'
    $desktopEnabled = Select-DesktopShortcut $DesktopShortcut $hasLauncher ($null -ne $Previous) (Test-OwnedShortcut $desktopPath $InstallDir)
    $startupPath = Join-Path (Get-InstallFolder 'Startup') 'Asterhand.lnk'
    $startupLock = Enter-InstallStartupLock (Get-InstallFolder 'Startup')
    try {
        Assert-InstallShortcutsReady $InstallDir $desktopEnabled $LoginAtStartup
        $desktopOwnedBefore = Test-OwnedShortcut $desktopPath $InstallDir; $startupOwnedBefore = Test-OwnedShortcut $startupPath $InstallDir
        $approvalBefore = if ($LoginAtStartup) { Get-StartupApprovalSnapshot 'Asterhand.lnk' } else { $null }
        $pairs = @(@('packaging\start.ps1','start.ps1'), @('packaging\configure-firewall.ps1','configure-firewall.ps1'))
        if ($hasLauncher) { $pairs += ,@('AsterhandLauncher.exe','AsterhandLauncher.exe') }
        if ($hasMCP) { $pairs += ,@('asterhand-mcp.exe','asterhand-mcp.exe') }
        if ($hasCLI) { $pairs += ,@('asterhand-cli.exe','asterhand-cli.exe') }
        $publishedEntries = @()
        foreach ($pair in $pairs) { $dst = Join-Path $InstallDir $pair[1]; Publish-InstallFile (Join-Path $VersionDir $pair[0]) $dst; $publishedEntries += $dst }
        try {
            Update-InstallShortcuts $InstallDir $desktopEnabled $hasLauncher $LoginAtStartup
            $launch = @{ schema = 1; version = $Candidate.version; executable = (Join-Path $VersionDir 'asterhand.exe'); data = $DataDir; desktop_shortcut = $desktopEnabled }
            if ($LocalBuildPath) {
                $launch.local_build_sha256 = $Candidate.local.application_sha256; $launch.runtime_generation = $Candidate.local.generation; $launch.source_sha256 = $Candidate.local.app.source_sha256
            } else { $launch.package_sha256 = $Candidate.package.sha256 }
            Write-InstallRecord $launch $RecordPath
        } catch {
            if (-not $desktopOwnedBefore -and (Test-OwnedShortcut $desktopPath $InstallDir)) { Remove-Item -LiteralPath $desktopPath -Force -ErrorAction SilentlyContinue }
            if (-not $startupOwnedBefore -and (Test-OwnedShortcut $startupPath $InstallDir)) { Remove-Item -LiteralPath $startupPath -Force -ErrorAction SilentlyContinue }
            if ($null -ne $approvalBefore) { Restore-StartupApprovalOverride 'Asterhand.lnk' $approvalBefore }
            if ($null -eq $Previous) { foreach ($entry in $publishedEntries) { Remove-Item -LiteralPath $entry -Force -ErrorAction SilentlyContinue } }
            throw
        }
    } finally { Exit-InstallStartupLock $startupLock }
}

function Get-ReferencedInstallVersions([string]$Versions) {
    # Win32_Process may still list an exiting helper without its image path.
    # Refresh the whole snapshot once. Persistent uncertainty prevents removal.
    foreach ($attempt in 1..2) {
        $processes = @(Get-CimInstance -ClassName Win32_Process -Property Name,ExecutablePath,CommandLine -OperationTimeoutSec 10 -ErrorAction Stop)
        if (-not $processes.Count) { throw 'Process inventory is unavailable.' }
        $unknown = $processes | Where-Object { -not $_.ExecutablePath -and $_.Name -match '^(Asterhand.*|node)\.exe$' } | Select-Object -First 1
        if (-not $unknown) { break }
        if ($attempt -eq 2) { throw "Cannot check a running $($unknown.Name)." }
        Start-Sleep -Milliseconds 150
    }
    $used = @{}
    # Include command lines: an interpreter may live outside the version that supplied its script.
    # Identical builds in independent installations can have the same leaf name.
    $pattern = '(?i)' + [regex]::Escape($Versions + '\') + '([a-z0-9.-]+)(?=[\\"\s]|$)'
    foreach ($process in $processes) {
        $exe = [string]$process.ExecutablePath
        if ($exe.Contains('~')) { $exe = [Asterhand.InstallNative]::CanonicalDirectory($exe) }
        foreach ($text in @($exe, [string]$process.CommandLine)) {
            foreach ($match in [regex]::Matches($text.Replace('/','\'), $pattern)) { $used[$match.Groups[1].Value] = $true }
        }
    }
    return $used
}

function Assert-InstalledVersionDirectory([string]$Versions, [IO.DirectoryInfo]$Directory) {
    if ($Directory.Parent.FullName -ne $Versions -or
        $Directory.Name -cnotmatch '^(local-[a-f0-9]{64}|[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?-[a-f0-9]{12})$') {
        throw 'Unrecognized version directory.'
    }
    $path = Assert-ChildPath $Directory.FullName $Versions
    foreach ($file in @('asterhand.exe','packaging/dependencies.json','packaging/runtime-lock.json','packaging/start.ps1')) {
        $null = Assert-LocalInstallFile $path $file
    }
    $runtime = Get-Item -LiteralPath (Join-Path $path 'runtime') -Force -ErrorAction Stop
    if (-not $runtime.PSIsContainer) { throw 'Missing runtime directory.' }
    if ($Directory.Name.StartsWith('local-')) {
        $app = Assert-LocalInstallFile $path 'local-build.json'
        $shared = Join-Path (Split-Path -Parent $Versions) 'local-runtimes'
        if ($runtime.LinkType -ne 'Junction') { throw 'Expected a shared runtime junction.' }
        $target = [Asterhand.InstallNative]::CanonicalDirectory($runtime.FullName)
        if ([IO.Path]::GetDirectoryName($target) -ne $shared -or
            [IO.Path]::GetFileName($target) -cnotmatch '^[a-f0-9]{64}-[a-f0-9]{32}$') {
            throw 'Unexpected runtime junction target.'
        }
        $generation = [IO.Path]::GetFileName($target)
        $receipt = Assert-LocalInstallFile $shared ($generation+'/runtime-receipt.json')
        $appHash = (Get-FileHash -LiteralPath $app.FullName -ErrorAction Stop).Hash.ToLowerInvariant()
        $runtimeHash = (Get-FileHash -LiteralPath $receipt.FullName -ErrorAction Stop).Hash.ToLowerInvariant()
        if ($Directory.Name -cne ('local-' + (Get-LocalInstallId $appHash $generation $runtimeHash))) {
            throw 'Directory name does not match installation receipts.'
        }
    } else {
        $null = Assert-LocalInstallFile $path 'runtime/node/node.exe'
    }
}

function Remove-RetiredInstallVersion([string]$Versions, [IO.DirectoryInfo]$Directory, [hashtable]$Inventory,
    $Progress = $null, [string]$ProgressPrefix = '') {
    Assert-InstalledVersionDirectory $Versions $Directory
    $path = $Directory.FullName
    $shared = $Directory.Name.StartsWith('local-')
    if ($null -ne $Progress) { $Progress.ResetPhase($ProgressPrefix + ': checking') }
    [Asterhand.InstallNative]::VisitVersion($path, $shared, $false, $Progress)
    # A full ZIP can contain tens of thousands of files. Refresh after a
    # long preflight or a previous slow removal, before detaching this entry.
    if ($Inventory.age.ElapsedMilliseconds -ge 1000) {
        $Inventory.used = Get-ReferencedInstallVersions $Versions
        $Inventory.age.Restart()
        if ($Inventory.used.ContainsKey($Directory.Name)) { return $false }
    }
    # A sharing violation must leave the original name and runtime intact.
    $retired = Assert-ChildPath (Join-Path $Versions ('.retired-' + [guid]::NewGuid().ToString('N'))) $Versions
    [IO.Directory]::Move($path, $retired)
    try {
        if ($shared) {
            $pin = [Asterhand.InstallNative]::PinDirectory($retired)
            try { [IO.Directory]::Delete((Join-Path $retired 'runtime'), $false) }
            finally { $pin.Dispose() }
        }
        if ($null -ne $Progress) { $Progress.ResetPhase($ProgressPrefix + ': removing') }
        [Asterhand.InstallNative]::VisitVersion($retired, $false, $true, $Progress)
        [IO.Directory]::Delete($retired, $false)
        return $true
    } catch {
        throw "Could not finish removing '$retired': $($_.Exception.Message)"
    }
}

function Invoke-InstallVersionRetention([string]$Program, [string]$Activated, [hashtable]$ProgressOptions = $null) {
    $guard = $programPin = $versionsPin = $null
    try {
        Initialize-InstallNative
        $programPin = [Asterhand.InstallNative]::PinDirectory($Program)
        # Activation releases its lock before starting the node. Never race a
        # subsequent install or prune based on a stale activation record.
        $lock = Join-Path $Program '.activation.lock'
        if (Test-Path -LiteralPath $lock) {
            $null = Assert-LocalInstallFile $Program '.activation.lock'
            $guard = [IO.File]::Open($lock, [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
        } else {
            $guard = [IO.FileStream]::new($lock, [IO.FileMode]::CreateNew, [IO.FileAccess]::ReadWrite,
                [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose)
        }
        $versions = Join-Path $Program 'versions'
        $versionsPin = [Asterhand.InstallNative]::PinDirectory($versions)
        $marker = Assert-LocalInstallFile $Program '.asterhand-install'
        $recordFile = Assert-LocalInstallFile $Program 'installation.json'
        $record = Get-Content -LiteralPath $recordFile.FullName -Raw | ConvertFrom-Json
        if ((Get-Content -LiteralPath $marker.FullName -Raw).Trim() -ne 'Asterhand installer schema 1' -or
            $record.schema -ne 1 -or $record.executable -ne (Join-Path $Activated 'asterhand.exe') -or
            -not [IO.Path]::IsPathRooted($record.data)) { throw 'Installation record changed.' }
        Assert-SeparateDirectories $Program (Resolve-InstallCanonicalPath $record.data)
        $active = Get-Item -LiteralPath $Activated -Force -ErrorAction Stop
        Assert-InstalledVersionDirectory $versions $active
        $list = @(Get-ChildItem -LiteralPath $versions -Directory -Force -ErrorAction Stop)
        if ($list.Count -le 3) { return }
        $known = foreach ($dir in $list) {
            if ($dir.Name -notmatch '^(?:local-|[0-9])') { continue }
            try {
                Assert-InstalledVersionDirectory $versions $dir
                $dir
            } catch { Write-Warning "Keeping '$($dir.Name)': $($_.Exception.Message)" -WarningAction Continue }
        }
        $older = @($known | Sort-Object CreationTimeUtc,Name -Descending | Select-Object -Skip 3)
        if (-not $older.Count) { return }
        $inventory = @{used=(Get-ReferencedInstallVersions $versions); age=[Diagnostics.Stopwatch]::StartNew()}
        $candidates = @($older | Where-Object { $_.FullName -ne $active.FullName -and -not $inventory.used.ContainsKey($_.Name) })
        $progress = $null
        if ($candidates.Count) {
            $firstDelay = if ($ProgressOptions -and $ProgressOptions.ContainsKey('FirstDelaySeconds')) { [double]$ProgressOptions.FirstDelaySeconds } else { 5.0 }
            $interval = if ($ProgressOptions -and $ProgressOptions.ContainsKey('IntervalSeconds')) { [double]$ProgressOptions.IntervalSeconds } else { 10.0 }
            $clock = if ($ProgressOptions -and $ProgressOptions.ContainsKey('Clock')) { [Func[double]]$ProgressOptions.Clock } else { $null }
            $report = if ($ProgressOptions -and $ProgressOptions.ContainsKey('Report')) { [Action[string,long,double]]$ProgressOptions.Report } else {
                [Action[string,long,double]]{ param($phase, $files, $elapsed) Write-Host ("{0} ({1} files, {2:n1}s elapsed)" -f $phase, $files, $elapsed) }
            }
            $progress = [Asterhand.InstallNative]::CreateProgress($firstDelay, $interval, $report, $clock)
        }
        $removed = 0
        $index = 0
        foreach ($dir in $candidates) {
            $index++
            if ($inventory.used.ContainsKey($dir.Name)) { continue }
            try {
                $prefix = "Cleaning old version $index/$($candidates.Count) ($($dir.Name))"
                if (Remove-RetiredInstallVersion $versions $dir $inventory $progress $prefix) { $removed++ }
            } catch { Write-Warning "Version cleanup skipped '$($dir.Name)': $($_.Exception.Message)" -WarningAction Continue }
        }
        Write-Host "Removed $removed old Asterhand version(s). Kept the latest three and all active versions."
    } catch {
        Write-Warning "Skipping Asterhand version cleanup: $($_.Exception.Message)" -WarningAction Continue
    } finally {
        if ($versionsPin) { $versionsPin.Dispose() }
        if ($guard) { $guard.Dispose() }
        if ($programPin) { $programPin.Dispose() }
    }
}

function Remove-InstallStaging([string]$Staging, [string]$InstallDir) {
    try {
        if (-not $Staging -or -not (Test-Path -LiteralPath $Staging)) { return }
        $safeStaging = Assert-ChildPath $Staging $InstallDir
        if ((Split-Path -Leaf $safeStaging) -notlike '.staging-*' -or
            ([IO.File]::GetAttributes($safeStaging) -band [IO.FileAttributes]::ReparsePoint)) { throw 'Refusing unexpected cleanup target.' }
        $runtimePath = Join-Path $safeStaging 'runtime'
        try { $runtimeAttributes = [IO.File]::GetAttributes($runtimePath) }
        catch [IO.FileNotFoundException], [IO.DirectoryNotFoundException] { $runtimeAttributes = 0 }
        if ($runtimeAttributes -band [IO.FileAttributes]::ReparsePoint) { [IO.Directory]::Delete($runtimePath) }
        Remove-Item -LiteralPath $safeStaging -Recurse -Force
    } catch { Write-Warning "Could not clean installation staging directory '$Staging': $($_.Exception.Message)" -WarningAction Continue }
}

if ($PackagePath) { $PackagePath = Resolve-FileSystemPath $PackagePath }
if ($ManifestPath) { $ManifestPath = Resolve-FileSystemPath $ManifestPath }
if ($LocalBuildPath) { $LocalBuildPath = Resolve-FileSystemPath $LocalBuildPath }
if ($LocalRuntimePath) { $LocalRuntimePath = Resolve-FileSystemPath $LocalRuntimePath }
$InstallDir = Resolve-AppDirectory $InstallDir
if (-not $PSBoundParameters.ContainsKey('DataDir')) {
    $previousPath = Join-Path $InstallDir 'installation.json'
    if (Test-Path -LiteralPath $previousPath) {
        $previousRecord = Get-Content -LiteralPath $previousPath -Raw | ConvertFrom-Json
        if ($previousRecord.schema -ne 1 -or -not [IO.Path]::IsPathRooted([string]$previousRecord.data)) { throw 'Invalid existing installation record.' }
        $DataDir = [string]$previousRecord.data
    }
}
$DataDir = Resolve-AppDirectory $DataDir
Assert-SeparateDirectories $InstallDir $DataDir
$InstallDir = Resolve-AppDirectory (Resolve-InstallCanonicalPath $InstallDir)
$DataDir = Resolve-AppDirectory (Resolve-InstallCanonicalPath $DataDir)
Assert-SeparateDirectories $InstallDir $DataDir
if ((Test-Path -LiteralPath $InstallDir) -and @(Get-ChildItem -LiteralPath $InstallDir -Force).Count -gt 0 -and
    -not (Test-Path -LiteralPath (Join-Path $InstallDir '.asterhand-install'))) {
    throw 'Installation directory is nonempty and is not owned by Asterhand.'
}
New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
$activation = $installationGuard = $staging = $null
try {
    $guardPath = Join-Path $InstallDir '.activation.lock'
    try { $installationGuard = New-Object IO.FileStream($guardPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose) }
    catch { throw 'Another installation is preparing or activating this directory. Wait for it to finish, then retry.' }
    $marker = Join-Path $InstallDir '.asterhand-install'
    if (-not (Test-Path -LiteralPath $marker)) {
        if (@(Get-ChildItem -LiteralPath $InstallDir -Force | Where-Object Name -ne '.activation.lock').Count) { throw 'Installation directory became nonempty and is not owned by Asterhand.' }
        Set-Content -LiteralPath $marker -Value 'Asterhand installer schema 1' -Encoding ASCII
    } elseif ((Get-Item -LiteralPath $marker -Force).Attributes -band [IO.FileAttributes]::ReparsePoint -or
        (Get-Content -LiteralPath $marker -Raw).Trim() -ne 'Asterhand installer schema 1') { throw 'Invalid installation ownership marker.' }
    if ($InitializeLocalCache) { return $InstallDir }
    $cache = Join-Path $InstallDir 'downloads'
    New-Item -ItemType Directory -Path $cache -Force | Out-Null
    $candidate = Resolve-InstallCandidate $InstallDir $cache $Repository $Version $ReleaseTag $PackagePath $ManifestPath $LocalBuildPath $LocalRuntimePath $ExpectedSourceDigest
    $Version = $candidate.version
    if ($LocalBuildPath) { $ExpectedSourceDigest = $candidate.expectedSourceDigest }
    $versions = Join-Path $InstallDir 'versions'
    if ((Test-Path -LiteralPath $versions) -and ((Get-Item -LiteralPath $versions -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Versions directory must not be a reparse point.' }
    New-Item -ItemType Directory -Path $versions -Force | Out-Null
    $versionDir = Assert-ChildPath (Join-Path $versions $candidate.versionName) $versions
    $staging = Assert-ChildPath (Join-Path $InstallDir ('.staging-' + [guid]::NewGuid().ToString('N'))) $InstallDir
    Install-CandidateVersion $versionDir $staging $candidate $LocalBuildPath
    $dependencies = Get-Content -LiteralPath (Join-Path $versionDir 'packaging\dependencies.json') -Raw | ConvertFrom-Json
    Initialize-VCRuntime $cache $dependencies.vc_runtime
    if ($dependencies.PSObject.Properties['webview2']) { Initialize-WebView2 $cache $dependencies.webview2 }
    Test-WindowsNativeModules $versionDir $dependencies
    if ($InstallTailscale) { Initialize-Tailscale $cache $dependencies.tailscale }
    $recordPath = Join-Path $InstallDir 'installation.json'
    $previous = if (Test-Path -LiteralPath $recordPath) { Get-Content -LiteralPath $recordPath -Raw | ConvertFrom-Json } else { $null }
    $directories = @($DataDir)
    if ($null -ne $previous) { $directories += Resolve-AppDirectory ([string]$previous.data) }
    if ($BeforeLocalActivation) { $null = & $BeforeLocalActivation }
    Write-Host 'Candidate verified; activating the installation.'
    $activation = Enter-InstallActivation $directories $InstallDir -StopRunning:$StopRunning
    Assert-SeparateDirectories ([Asterhand.InstallNative]::CanonicalDirectory($InstallDir)) ([Asterhand.InstallNative]::CanonicalDirectory($DataDir))
    Publish-InstallActivation $InstallDir $DataDir $versionDir $candidate $LocalBuildPath $previous $recordPath $DesktopShortcut ([bool]$LoginAtStartup)
    Write-Host "Installed Asterhand $Version. Data and credentials are preserved in $DataDir."
    Write-Host "Startup entry: $InstallDir\start.ps1"
    if (-not $InstallTailscale) { Write-Host 'Tailscale is optional and was not installed. Pass -InstallTailscale if you later need cross-NAT networking.' }
    Write-Host 'If incoming connections are blocked, configure the Tailscale-only firewall rule. Reapply it when an upgrade changes the executable path.'
    Write-Host "  & '$InstallDir\configure-firewall.ps1'"
    Write-Host 'Installation complete. Use the desktop icon or start.ps1 when you are ready to configure this node.'
    Write-Host 'Model credentials, workspace authorization, and optional cross-device networking are separate setup steps.'
} finally {
    Exit-InstallActivation $activation
    if ($null -ne $installationGuard) { $installationGuard.Dispose() }
    Remove-InstallStaging $staging $InstallDir
}
if ($StartAfterInstall) {
    Write-Host 'Starting the installed node and waiting for its health check.'
    & (Join-Path $InstallDir 'start.ps1')
    if ($ExpectedSourceDigest) {
        $context = Get-InstallNodeContext $DataDir $InstallDir
        if ($null -eq $context) { throw 'Installed node exited before source verification.' }
        try {
            if ($context.executable -ne (Join-Path $versionDir 'asterhand.exe')) { throw 'Startup reused a different installation version.' }
            $info = Invoke-InstallNodeAPI $context.origin '/api/info' 'GET' $context.cookies $null ''
            if ($info.source_sha256 -ne $ExpectedSourceDigest) { throw 'Running node source digest does not match the intended build.' }
            Write-Host "Verified running source: $ExpectedSourceDigest"
        } finally { $context.process.Dispose() }
    }
}
# Local installs may still need to start the node outside the installer.
if ($VerifyLocalInstall) { & $VerifyLocalInstall }
Invoke-InstallVersionRetention $InstallDir $versionDir
