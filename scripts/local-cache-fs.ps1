#requires -Version 7.0
function Initialize-LocalCacheNative {
    if (-not $IsWindows -or ('Asterhand.LocalCacheNative' -as [type])) { return }
    Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;

namespace Asterhand {
    public static class LocalCacheNative {
        const uint FILE_LIST_DIRECTORY = 0x0001;
        const uint FILE_READ_ATTRIBUTES = 0x0080;
        const uint FILE_WRITE_ATTRIBUTES = 0x0100;
        const uint DELETE_ACCESS = 0x00010000;
        const uint SYNCHRONIZE = 0x00100000;
        const uint FILE_SHARE_READ = 0x00000001;
        const uint FILE_SHARE_ALL = 0x00000007;
        const uint OPEN_EXISTING = 3;
        const uint FILE_FLAG_BACKUP_SEMANTICS = 0x02000000;
        const uint FILE_FLAG_OPEN_REPARSE_POINT = 0x00200000;
        const uint FILE_ATTRIBUTE_READONLY = 0x00000001;
        const uint FILE_ATTRIBUTE_DIRECTORY = 0x00000010;
        const uint FILE_ATTRIBUTE_REPARSE_POINT = 0x00000400;
        const int FileBasicInfo = 0;
        const int FileDispositionInfo = 4;

        [StructLayout(LayoutKind.Sequential)]
        struct FILETIME { public uint Low; public uint High; }

        [StructLayout(LayoutKind.Sequential)]
        struct BY_HANDLE_FILE_INFORMATION {
            public uint FileAttributes;
            public FILETIME CreationTime, LastAccessTime, LastWriteTime;
            public uint VolumeSerialNumber, FileSizeHigh, FileSizeLow, NumberOfLinks, FileIndexHigh, FileIndexLow;
        }

        [StructLayout(LayoutKind.Sequential)]
        struct FILE_BASIC_INFO {
            public long CreationTime, LastAccessTime, LastWriteTime, ChangeTime;
            public uint FileAttributes;
        }

        [StructLayout(LayoutKind.Sequential)]
        struct FILE_DISPOSITION_INFO {
            [MarshalAs(UnmanagedType.U1)]
            public bool DeleteFile;
        }

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        static extern SafeFileHandle CreateFileW(string path, uint access, uint share, IntPtr security, uint creation, uint flags, IntPtr template);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        static extern uint GetFinalPathNameByHandleW(SafeFileHandle handle, StringBuilder path, uint size, uint flags);

        [DllImport("kernel32.dll", SetLastError = true)]
        static extern bool GetFileInformationByHandle(SafeFileHandle handle, out BY_HANDLE_FILE_INFORMATION info);

        [DllImport("kernel32.dll", SetLastError = true)]
        static extern bool SetFileInformationByHandle(SafeFileHandle handle, int infoClass, ref FILE_BASIC_INFO info, uint size);

        [DllImport("kernel32.dll", SetLastError = true)]
        static extern bool SetFileInformationByHandle(SafeFileHandle handle, int infoClass, ref FILE_DISPOSITION_INFO info, uint size);

        static string ToExtended(string path) {
            if (path.StartsWith(@"\\?\")) return path;
            if (path.StartsWith(@"\\")) return @"\\?\UNC\" + path.Substring(2);
            return @"\\?\" + path;
        }

        static string NormalizeFinal(string raw) {
            if (raw.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase)) raw = @"\\" + raw.Substring(8);
            else if (raw.StartsWith(@"\\?\")) raw = raw.Substring(4);
            string root = Path.GetPathRoot(raw);
            if (!String.IsNullOrEmpty(root) && raw.Length > root.Length) raw = raw.TrimEnd('\\');
            return raw;
        }

        static string GetHandleFinalPath(SafeFileHandle handle) {
            var sb = new StringBuilder(32768);
            uint count = GetFinalPathNameByHandleW(handle, sb, (uint)sb.Capacity, 0);
            if (count == 0 || count >= sb.Capacity) throw new Win32Exception(Marshal.GetLastWin32Error());
            return NormalizeFinal(sb.ToString());
        }

        public static string CanonicalPath(string path) {
            string full = Path.GetFullPath(path);
            string root = Path.GetPathRoot(full);
            if (!String.IsNullOrEmpty(root) && full.Length > root.Length) full = full.TrimEnd('\\');
            using (var handle = CreateFileW(ToExtended(full), 0, FILE_SHARE_ALL, IntPtr.Zero, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, IntPtr.Zero)) {
                if (handle.IsInvalid) {
                    int err = Marshal.GetLastWin32Error();
                    if (err == 2 || err == 3) {
                        string parent = Path.GetDirectoryName(full);
                        string name = Path.GetFileName(full);
                        if (!String.IsNullOrEmpty(parent) && !String.IsNullOrEmpty(name)) {
                            return Path.Combine(CanonicalPath(parent), name);
                        }
                    }
                    throw new Win32Exception(err);
                }
                return GetHandleFinalPath(handle);
            }
        }

        static bool IsStrictlyInside(string child, string parent) {
            string p = parent.TrimEnd('\\') + "\\";
            return child.StartsWith(p, StringComparison.OrdinalIgnoreCase);
        }

        static void ClearReadOnlyAndDelete(SafeFileHandle handle, uint attributes) {
            if ((attributes & FILE_ATTRIBUTE_READONLY) != 0) {
                var basic = new FILE_BASIC_INFO { FileAttributes = attributes & ~FILE_ATTRIBUTE_READONLY };
                if (basic.FileAttributes == 0) basic.FileAttributes = 0x80;
                if (!SetFileInformationByHandle(handle, FileBasicInfo, ref basic, (uint)Marshal.SizeOf(typeof(FILE_BASIC_INFO)))) {
                    throw new Win32Exception(Marshal.GetLastWin32Error());
                }
            }
            var disp = new FILE_DISPOSITION_INFO { DeleteFile = true };
            if (!SetFileInformationByHandle(handle, FileDispositionInfo, ref disp, (uint)Marshal.SizeOf(typeof(FILE_DISPOSITION_INFO)))) {
                throw new Win32Exception(Marshal.GetLastWin32Error());
            }
        }

        static void DeleteEntryNoFollow(string entryPath, string allowedParentCanonical, Action<string> beforeChildren) {
            uint access = FILE_LIST_DIRECTORY | FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | DELETE_ACCESS | SYNCHRONIZE;
            uint flags = FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT;
            using (var handle = CreateFileW(ToExtended(entryPath), access, FILE_SHARE_READ, IntPtr.Zero, OPEN_EXISTING, flags, IntPtr.Zero)) {
                if (handle.IsInvalid) {
                    int err = Marshal.GetLastWin32Error();
                    if (err == 2 || err == 3) return;
                    throw new Win32Exception(err);
                }
                BY_HANDLE_FILE_INFORMATION info;
                if (!GetFileInformationByHandle(handle, out info)) throw new Win32Exception(Marshal.GetLastWin32Error());
                if ((info.FileAttributes & FILE_ATTRIBUTE_REPARSE_POINT) != 0) {
                    throw new IOException("Refusing to traverse or remove reparse point: " + entryPath);
                }
                string finalPath = GetHandleFinalPath(handle);
                if (!String.IsNullOrEmpty(allowedParentCanonical) && !IsStrictlyInside(finalPath, allowedParentCanonical)) {
                    throw new IOException("Refusing to remove path outside allowed parent: " + finalPath);
                }
                if ((info.FileAttributes & FILE_ATTRIBUTE_DIRECTORY) != 0) {
                    if (beforeChildren != null) beforeChildren(finalPath);
                    var children = new List<string>(Directory.EnumerateFileSystemEntries(ToExtended(finalPath)));
                    foreach (string child in children) {
                        DeleteEntryNoFollow(NormalizeFinal(child), allowedParentCanonical, null);
                    }
                }
                ClearReadOnlyAndDelete(handle, info.FileAttributes);
            }
        }

        public static void DeleteTreeNoFollow(string targetPath, string allowedParent, Action<string> beforeChildren) {
            string allowedCanon = String.IsNullOrEmpty(allowedParent) ? "" : CanonicalPath(allowedParent);
            DeleteEntryNoFollow(Path.GetFullPath(targetPath), allowedCanon, beforeChildren);
        }
    }
}
'@
}

function Get-LocalPathComparison {
    if ($IsWindows) { return [StringComparison]::OrdinalIgnoreCase }
    return [StringComparison]::Ordinal
}

function Trim-LocalPathEnd([string]$Path) {
    $root = [IO.Path]::GetPathRoot($Path)
    if ($IsWindows) {
        if ($Path.Length -le $root.Length) { return $Path }
        return $Path.TrimEnd('\','/')
    }
    if ($Path -eq '/') { return $Path }
    return $Path.TrimEnd('/')
}

function Test-LocalPathInside([string]$Candidate, [string]$Parent, [switch]$UnixStyle) {
    if ($UnixStyle -or -not $IsWindows) {
        $candFull = if ($Candidate -eq '/') { '/' } else { $Candidate.TrimEnd('/') }
        $parentFull = if ($Parent -eq '/') { '/' } else { $Parent.TrimEnd('/') }
        if ($candFull.Equals($parentFull, [StringComparison]::Ordinal)) { return $true }
        $prefix = if ($parentFull -eq '/') { '/' } else { $parentFull + '/' }
        return $candFull.StartsWith($prefix, [StringComparison]::Ordinal)
    }
    $candFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Candidate))
    $parentFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Parent))
    if ($candFull.Equals($parentFull, [StringComparison]::OrdinalIgnoreCase)) { return $true }
    $prefix = $parentFull.TrimEnd('\','/') + '\'
    return $candFull.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)
}

function Resolve-LocalCanonicalPath([string]$Path) {
    $full = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Path))
    if ($IsWindows) {
        Initialize-LocalCacheNative
        return (Trim-LocalPathEnd ([Asterhand.LocalCacheNative]::CanonicalPath($full)))
    }
    return $full
}

function Write-LocalRecord($Record, [string]$Path) {
    $parent = Split-Path -Parent $Path
    if ($parent) { [IO.Directory]::CreateDirectory($parent) | Out-Null }
    $temporary = $Path + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        $Record | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $temporary -Encoding utf8NoBOM
        [IO.File]::Move($temporary, $Path, $true)
    } finally { if (Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary -Force } }
}

function Get-DefaultLocalBuildCacheDir {
    if ($IsWindows) {
        if (-not $env:LOCALAPPDATA) { throw 'LOCALAPPDATA is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.' }
        return (Join-Path $env:LOCALAPPDATA 'Asterhand\Cache\local-build')
    }
    if ($IsMacOS) {
        if (-not $HOME) { throw 'HOME is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.' }
        return (Join-Path $HOME 'Library/Caches/Asterhand/local-build')
    }
    $xdg = if ($env:XDG_CACHE_HOME -and $env:XDG_CACHE_HOME.StartsWith('/')) { $env:XDG_CACHE_HOME }
        elseif ($HOME) { Join-Path $HOME '.cache' }
        else { '' }
    if (-not $xdg) { throw 'XDG_CACHE_HOME/HOME is unavailable; specify -CacheDir or ASTERHAND_LOCAL_CACHE_DIR.' }
    return (Join-Path $xdg 'asterhand/local-build')
}

function Assert-NoReparseSegments([string]$FullPath) {
    $root = [IO.Path]::GetPathRoot($FullPath)
    $rest = $FullPath.Substring($root.Length)
    $sepPattern = if ($IsWindows) { '[/\\]' } else { '/' }
    $parts = @($rest -split $sepPattern | Where-Object { $_ })
    $current = $root
    for ($i = 0; $i -lt $parts.Count; $i++) {
        $current = Join-Path $current $parts[$i]
        if (-not (Test-Path -LiteralPath $current)) { break }
        $item = Get-Item -LiteralPath $current -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "Local build cache path contains a reparse point: $current"
        }
        if ($i -lt ($parts.Count - 1) -and -not $item.PSIsContainer) {
            throw "Local build cache ancestor is not a directory: $current"
        }
    }
}

function Assert-LocalCacheSubpath([string]$CacheRoot, [string]$Relative, [ValidateSet('Any','Directory','File')][string]$ExpectedKind = 'Any') {
    if (-not $Relative -or $Relative -match '(^[/\\]|^[A-Za-z]:|(^|[/\\])\.{1,2}([/\\]|$)|[\\]{2}|[/]{2})') {
        throw "Invalid local cache subpath: $Relative"
    }
    Assert-NoReparseSegments $CacheRoot
    $parts = @($Relative -split '[/\\]' | Where-Object { $_ })
    $current = $CacheRoot
    for ($i = 0; $i -lt $parts.Count; $i++) {
        $current = Join-Path $current $parts[$i]
        if (-not (Test-Path -LiteralPath $current)) { continue }
        $item = Get-Item -LiteralPath $current -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "Local build cache subpath contains a reparse point: $current"
        }
        $isLeaf = ($i -eq ($parts.Count - 1))
        if (-not $isLeaf -and -not $item.PSIsContainer) {
            throw "Local build cache ancestor is not a directory: $current"
        }
        if ($isLeaf) {
            if ($ExpectedKind -eq 'Directory' -and -not $item.PSIsContainer) { throw "Expected local cache directory: $current" }
            if ($ExpectedKind -eq 'File' -and $item.PSIsContainer) { throw "Expected local cache file: $current" }
        }
    }
    return [IO.Path]::GetFullPath($current)
}

function Resolve-LocalBuildCacheDir([string]$ExplicitCacheDir, [switch]$ExplicitSpecified) {
    $isDefault = $false
    $raw = ''
    if ($ExplicitSpecified -or $ExplicitCacheDir) {
        if ([string]::IsNullOrWhiteSpace($ExplicitCacheDir)) { throw 'Explicit -CacheDir must not be empty.' }
        $raw = $ExplicitCacheDir
    } elseif (Test-Path -LiteralPath Env:\ASTERHAND_LOCAL_CACHE_DIR) {
        $envVal = [Environment]::GetEnvironmentVariable('ASTERHAND_LOCAL_CACHE_DIR')
        if ([string]::IsNullOrWhiteSpace($envVal)) { throw 'ASTERHAND_LOCAL_CACHE_DIR must not be empty when set.' }
        $raw = $envVal
    } else {
        $isDefault = $true
        $raw = Get-DefaultLocalBuildCacheDir
    }
    $provider = $null
    $drive = $null
    $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($raw, [ref]$provider, [ref]$drive)
    if ($provider.Name -ne 'FileSystem') { throw 'Local build cache directory must use the FileSystem provider.' }
    if ($resolved.Contains('"') -or $resolved.Contains("`r") -or $resolved.Contains("`n")) { throw 'Invalid local build cache directory.' }
    $full = Trim-LocalPathEnd ([IO.Path]::GetFullPath($resolved))
    $root = Trim-LocalPathEnd ([IO.Path]::GetPathRoot($full))
    $cmp = Get-LocalPathComparison
    $homeDir = if ($IsWindows) { $env:USERPROFILE } else { $HOME }
    if ($full.Equals($root, $cmp) -or ($homeDir -and $full.Equals((Trim-LocalPathEnd ([IO.Path]::GetFullPath($homeDir))), $cmp))) {
        throw 'Use a dedicated local build cache directory, not a drive root or user home.'
    }
    if ($IsWindows) { Assert-NoReparseSegments $full }
    if (Test-Path -LiteralPath $full) {
        $item = Get-Item -LiteralPath $full -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Local build cache directory must not be a reparse point: $full" }
        if (-not $item.PSIsContainer) { throw "Local build cache path is not a directory: $full" }
    }
    return @{ path = $full; is_default = $isDefault }
}

function Assert-LocalBuildCacheSeparate([string]$CacheDir, [string]$Repository, [string]$InstallDir, [string]$DataDir) {
    $cacheCanon = Resolve-LocalCanonicalPath $CacheDir
    $repoCanon = Resolve-LocalCanonicalPath $Repository
    $cmp = Get-LocalPathComparison
    if ($cacheCanon.Equals($repoCanon, $cmp) -or (Test-LocalPathInside $repoCanon $cacheCanon)) {
        throw 'Local build cache directory must not equal or contain the source repository.'
    }
    if (Test-LocalPathInside $cacheCanon $repoCanon) {
        $rel = [IO.Path]::GetRelativePath($repoCanon, $cacheCanon).Replace('\','/')
        $firstSegment = ($rel -split '/')[0]
        $allowedRepoCacheRoots = @('out','bin','dist','work','local','data','artifacts')
        if ($firstSegment -notin $allowedRepoCacheRoots) {
            throw "Local build cache directory inside the repository must reside under an excluded output directory (such as out/), not '$rel'."
        }
    }
    $others = [Collections.Generic.List[string]]::new()
    $recordedData = ''
    if ($InstallDir) {
        $instCanon = Resolve-LocalCanonicalPath $InstallDir
        $others.Add($instCanon)
        $recordPath = Join-Path $instCanon 'installation.json'
        if (Test-Path -LiteralPath $recordPath -PathType Leaf) {
            try {
                $rec = Get-Content -LiteralPath $recordPath -Raw | ConvertFrom-Json
                if ($rec.PSObject.Properties['data'] -and $rec.data -and [IO.Path]::IsPathRooted([string]$rec.data)) {
                    $recordedData = [string]$rec.data
                    $others.Add((Resolve-LocalCanonicalPath $recordedData))
                }
            } catch { }
        }
    }
    $effectiveData = if ($DataDir) { $DataDir } elseif ($recordedData) { $recordedData } elseif ($IsWindows -and $env:APPDATA) { Join-Path $env:APPDATA 'Asterhand' } else { '' }
    if ($effectiveData) { $others.Add((Resolve-LocalCanonicalPath $effectiveData)) }
    foreach ($other in $others) {
        if ((Test-LocalPathInside $cacheCanon $other) -or (Test-LocalPathInside $other $cacheCanon)) {
            throw "Local build cache directory must be separate from installation and data directories: $other"
        }
    }
}

function Move-LocalDirectoryWithRetry([string]$Source, [string]$Destination, [string]$Label = 'directory') {
    # Match Publish-InstallDirectory in the standalone installer. An open child (e.g. AV scan) can cause access denied.
    $delays = @(100, 200, 400, 800)
    for ($attempt = 0; ; $attempt++) {
        try {
            [IO.Directory]::Move($Source, $Destination)
            return
        } catch {
            $code = $_.Exception.GetBaseException().HResult
            if ($attempt -ge $delays.Count -or $code -notin @(0x80070005, 0x80070020, 0x80070021)) { throw }
            Write-Host ("Retrying {0} rename in {1} ms (0x{2:X8}): {3}" -f $Label, $delays[$attempt], $code, $Source)
            Start-Sleep -Milliseconds $delays[$attempt]
        }
    }
}

function Copy-LocalCacheTree([string]$Source, [string]$Destination, [string]$Label = '') {
    if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($Source)) }
    $sourceInfo = Get-Item -LiteralPath $Source -Force
    if ($sourceInfo.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Copy source is a reparse point: $Source" }
    if (-not $sourceInfo.PSIsContainer) { throw "Copy source must be a directory: $Source" }
    $tag = if ($Label) { $Label } else { $sourceInfo.Name }
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $nextProgress = 5
    $count = 0
    $pending = [Collections.Generic.Stack[string]]::new()
    $pending.Push($sourceInfo.FullName)
    while ($pending.Count) {
        $directory = $pending.Pop()
        $relative = [IO.Path]::GetRelativePath($sourceInfo.FullName, $directory)
        $target = if ($relative -eq '.') { $Destination } else { Join-Path $Destination $relative }
        [IO.Directory]::CreateDirectory($target) | Out-Null
        foreach ($entry in [IO.DirectoryInfo]::new($directory).EnumerateFileSystemInfos()) {
            if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Copy source contains a reparse point: $($entry.FullName)" }
            if ($entry -is [IO.DirectoryInfo]) { $pending.Push($entry.FullName) }
            else { [IO.File]::Copy($entry.FullName, (Join-Path $target $entry.Name), $false); $count++ }
            if ($watch.Elapsed.TotalSeconds -ge $nextProgress) {
                Write-Host ("[copying] {0}: {1} files, {2:n1}s elapsed" -f $tag, $count, $watch.Elapsed.TotalSeconds)
                $nextProgress = $watch.Elapsed.TotalSeconds + 5
            }
        }
    }
    Write-Host ("[done] Copied {0}: {1} files, {2:n1}s" -f $tag, $count, $watch.Elapsed.TotalSeconds)
}

function Remove-LocalCacheTree([string]$Directory, [string]$AllowedParent = '', [Action[string]]$BeforeChildren = $null) {
    $full = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Directory))
    if ($AllowedParent) {
        $parentFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($AllowedParent))
        $cmp = Get-LocalPathComparison
        if ($full.Equals($parentFull, $cmp) -or -not (Test-LocalPathInside $full $parentFull)) {
            throw "Refusing to remove path outside allowed parent: $full"
        }
    }
    if ($IsWindows) {
        Assert-NoReparseSegments $full
        if (-not (Test-Path -LiteralPath $full)) { return }
        Initialize-LocalCacheNative
        [Asterhand.LocalCacheNative]::DeleteTreeNoFollow($full, $AllowedParent, $BeforeChildren)
        return
    }
    if (-not (Test-Path -LiteralPath $full)) { return }
    $root = Get-Item -LiteralPath $full -Force
    if ($root.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Refusing to remove reparse point: $full" }
    Remove-Item -LiteralPath $full -Recurse -Force
}

function Get-LocalFileDigest([string]$Root, [IO.FileInfo]$File) {
    return @{path=[IO.Path]::GetRelativePath($Root,$File.FullName).Replace('\','/');size=$File.Length;sha256=(Get-FileHash -LiteralPath $File.FullName).Hash.ToLowerInvariant()}
}

function Assert-LocalPlainFile([string]$Root, [string]$Relative) {
    if ($Relative -notmatch '^[^:\\]+$' -or $Relative -match '(^/|(^|/)\.{1,2}(/|$)|//|[. ](/|$))') { throw "Invalid local receipt path: $Relative" }
    $path = $Root
    foreach ($part in @('') + @($Relative.Split('/'))) {
        if ($part) { $path = Join-Path $path $part }
        $item = Get-Item -LiteralPath $path -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected reparse point: $path" }
    }
    if ($item.PSIsContainer) { throw "Expected a regular file: $path" }
    return $item
}

function Assert-LocalFileDigests([string]$Root, $Files) {
    $seen = @{}
    if (@($Files).Count -eq 0) { throw 'Empty local file receipt.' }
    foreach ($file in $Files) {
        if ($seen.ContainsKey($file.path) -or $file.sha256 -notmatch '^[a-f0-9]{64}$' -or $file.size -lt 0) { throw 'Invalid or duplicate local file receipt.' }
        $seen[$file.path] = $true
        $item = Assert-LocalPlainFile $Root $file.path
        if ($item.Length -ne $file.size -or (Get-FileHash -LiteralPath $item.FullName).Hash -ne $file.sha256) { throw "Local file checksum mismatch: $($file.path)" }
    }
}
