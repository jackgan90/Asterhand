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

function Get-GitCanonicalCommonDir([string]$GitExe, [string]$WorktreePath) {
    $lines = @(& $GitExe -C $WorktreePath rev-parse --git-common-dir 2>$null)
    if ($LASTEXITCODE -ne 0 -or $lines.Count -eq 0 -or -not $lines[0]) { return '' }
    $trimmed = ([string]$lines[0]).Trim()
    $abs = if ([IO.Path]::IsPathRooted($trimmed)) { $trimmed } else { Join-Path $WorktreePath $trimmed }
    return (Resolve-LocalCanonicalPath $abs)
}

function Resolve-LegacyRepositoryRoots([string]$Repository) {
    $roots = [Collections.Generic.List[string]]::new()
    $comparer = if ($IsWindows) { [StringComparer]::OrdinalIgnoreCase } else { [StringComparer]::Ordinal }
    $cmp = Get-LocalPathComparison
    $seen = [Collections.Generic.HashSet[string]]::new($comparer)
    $primary = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Repository))
    if ($seen.Add($primary)) { $roots.Add($primary) }
    $git = Get-Command git -ErrorAction SilentlyContinue
    if ($git) {
        try {
            $commonCanon = Get-GitCanonicalCommonDir $git.Source $primary
            if (-not $commonCanon) { return @($roots) }
            $tryAddMain = {
                param([string]$CandidatePath)
                if (-not $CandidatePath) { return $false }
                $candFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($CandidatePath))
                if ($candFull.Equals($commonCanon, $cmp)) { return $false }
                if (-not (Test-Path -LiteralPath $candFull -PathType Container)) { return $false }
                if (-not (Test-Path -LiteralPath (Join-Path $candFull '.git'))) { return $false }
                if ($IsWindows) { try { Assert-NoReparseSegments $candFull } catch { return $false } }
                $candCommon = Get-GitCanonicalCommonDir $git.Source $candFull
                if (-not $candCommon -or -not $candCommon.Equals($commonCanon, $cmp)) { return $false }
                if ($seen.Add($candFull)) { $roots.Add($candFull) }
                return $true
            }
            $coreLines = @(& $git.Source -C $primary config --get core.worktree 2>$null)
            if ($LASTEXITCODE -eq 0 -and $coreLines.Count -gt 0 -and $coreLines[0]) {
                $wtVal = ([string]$coreLines[0]).Trim()
                $wtPath = if ([IO.Path]::IsPathRooted($wtVal)) { $wtVal } else { Join-Path $commonCanon $wtVal }
                if (& $tryAddMain $wtPath) { return @($roots) }
            }
            # Only inspect the first entry from `git worktree list --porcelain` (the main worktree per Git contract).
            $lines = @(& $git.Source -C $primary worktree list --porcelain 2>$null)
            if ($LASTEXITCODE -eq 0 -and $lines.Count -gt 0) {
                $firstPath = ''; $firstBare = $false
                foreach ($line in ($lines + @(''))) {
                    if ($line -match '^worktree (.+)$') { $firstPath = $Matches[1].Trim(); $firstBare = $false }
                    elseif ($line -eq 'bare') { $firstBare = $true }
                    elseif ($line -eq '') {
                        if ($firstPath -and -not $firstBare) { $null = & $tryAddMain $firstPath }
                        break
                    }
                }
            }
        } catch { }
    }
    return @($roots)
}

function Test-LocalGoVersion([string]$Executable, [string]$ExpectedVersion) {
    $savedToolchain = $env:GOTOOLCHAIN
    try {
        $env:GOTOOLCHAIN = 'local'
        $ver = & $Executable version 2>$null
        return ($LASTEXITCODE -eq 0 -and ($ver -join "`n") -match ('go'+[regex]::Escape($ExpectedVersion)+'\s'))
    } catch { return $false }
    finally { $env:GOTOOLCHAIN = $savedToolchain }
}

function Get-LocalGoToolchainCriticalFiles([string]$GoRoot) {
    $files = [Collections.Generic.List[IO.FileInfo]]::new()
    foreach ($rel in @('VERSION','go.env')) {
        $p = Join-Path $GoRoot $rel
        if (Test-Path -LiteralPath $p -PathType Leaf) { $files.Add((Get-Item -LiteralPath $p -Force)) }
    }
    foreach ($sub in @('bin','pkg/tool')) {
        $dir = Join-Path $GoRoot $sub
        if (-not (Test-Path -LiteralPath $dir -PathType Container)) { continue }
        $pending = [Collections.Generic.Stack[string]]::new()
        $pending.Push($dir)
        while ($pending.Count) {
            foreach ($entry in Get-ChildItem -LiteralPath $pending.Pop() -Force) {
                if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected reparse point in Go toolchain: $($entry.FullName)" }
                if ($entry.PSIsContainer) { $pending.Push($entry.FullName) }
                else { $files.Add($entry) }
            }
        }
    }
    return @($files | Sort-Object FullName)
}

function Write-LocalGoToolchainReceipt([string]$ToolchainDir, $Catalog) {
    $goRoot = Join-Path $ToolchainDir 'toolchain/go'
    $critical = @(Get-LocalGoToolchainCriticalFiles $goRoot | ForEach-Object { Get-LocalFileDigest $ToolchainDir $_ })
    if ($critical.Count -eq 0) { throw 'Go toolchain contains no verifiable critical files.' }
    $receipt = @{
        schema = 2
        version = [string]$Catalog.go.version
        archive_sha256 = ([string]$Catalog.go.windows_amd64_sha256).ToLowerInvariant()
        files = $critical
    }
    Write-LocalRecord $receipt (Join-Path $ToolchainDir 'toolchain-receipt.json')
}

function Test-LocalGoToolchain([string]$Workspace, $Catalog) {
    $relativeDir = 'toolchains/go/' + $Catalog.go.version
    try {
        $dir = Assert-LocalCacheSubpath $Workspace $relativeDir 'Directory'
        if (-not (Test-Path -LiteralPath $dir -PathType Container)) { return $null }
        $receiptPath = Assert-LocalCacheSubpath $Workspace ($relativeDir + '/toolchain-receipt.json') 'File'
        $exePath = Assert-LocalCacheSubpath $Workspace ($relativeDir + '/toolchain/go/bin/go.exe') 'File'
        if (-not (Test-Path -LiteralPath $receiptPath -PathType Leaf) -or -not (Test-Path -LiteralPath $exePath -PathType Leaf)) { return $null }
        $receipt = Get-Content -LiteralPath $receiptPath -Raw | ConvertFrom-Json
        $expectedArchive = ([string]$Catalog.go.windows_amd64_sha256).ToLowerInvariant()
        if ($receipt.schema -ne 2 -or $receipt.version -ne $Catalog.go.version -or $receipt.archive_sha256 -ne $expectedArchive) { return $null }
        Assert-LocalFileDigests $dir $receipt.files
        $actualPaths = @(Get-LocalGoToolchainCriticalFiles (Join-Path $dir 'toolchain/go') | ForEach-Object { [IO.Path]::GetRelativePath($dir, $_.FullName).Replace('\','/') })
        if (@(Compare-Object $actualPaths @($receipt.files.path)).Count -ne 0) { return $null }
        if (-not (Test-LocalGoVersion $exePath $Catalog.go.version)) { return $null }
        return $exePath
    } catch { return $null }
}

function Copy-AndVerifyZipStream([string]$SourceZip, [string]$DestinationZip, [string]$ExpectedSha256) {
    $inStream = [IO.File]::Open($SourceZip, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $outStream = [IO.File]::Open($DestinationZip, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
        $hasher = [Security.Cryptography.IncrementalHash]::CreateHash([Security.Cryptography.HashAlgorithmName]::SHA256)
        try {
            $buffer = New-Object byte[] 65536
            while (($read = $inStream.Read($buffer, 0, $buffer.Length)) -gt 0) {
                $hasher.AppendData($buffer, 0, $read)
                $outStream.Write($buffer, 0, $read)
            }
            $outStream.Flush()
            $actual = [Convert]::ToHexString($hasher.GetHashAndReset()).ToLowerInvariant()
            return ($actual -eq $ExpectedSha256.ToLowerInvariant())
        } finally {
            $hasher.Dispose()
            $outStream.Dispose()
        }
    } finally { $inStream.Dispose() }
}

function Expand-SafeLocalArchive([string]$ArchivePath, [string]$Destination) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $destFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Destination))
    $zip = [IO.Compression.ZipFile]::OpenRead($ArchivePath)
    try {
        foreach ($entry in $zip.Entries) {
            if ($entry.FullName.Contains(':') -or [IO.Path]::IsPathRooted($entry.FullName)) { throw 'Unsafe path in Go archive.' }
            $target = [IO.Path]::GetFullPath((Join-Path $destFull $entry.FullName))
            if (-not (Test-LocalPathInside $target $destFull)) { throw "Archive entry escapes destination: $($entry.FullName)" }
            if ($entry.FullName.EndsWith('/')) {
                [IO.Directory]::CreateDirectory($target) | Out-Null
                continue
            }
            [IO.Directory]::CreateDirectory((Split-Path -Parent $target)) | Out-Null
            $src = $entry.Open()
            try {
                $dst = [IO.File]::Open($target, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
                try { $src.CopyTo($dst) } finally { $dst.Dispose() }
            } finally { $src.Dispose() }
        }
    } finally { $zip.Dispose() }
}

function Find-LegacyGoArchiveCandidates($Catalog, [string[]]$LegacyRoots) {
    $candidates = [Collections.Generic.List[string]]::new()
    $comparer = if ($IsWindows) { [StringComparer]::OrdinalIgnoreCase } else { [StringComparer]::Ordinal }
    $seen = [Collections.Generic.HashSet[string]]::new($comparer)
    foreach ($root in $LegacyRoots) {
        try {
            $legacyLocal = Join-Path $root 'out/local-install'
            if (-not (Test-Path -LiteralPath $legacyLocal -PathType Container)) { continue }
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($legacyLocal)) }
            # go.json is an optional hint; corrupt/unreadable go.json must never prevent scanning go-*/go.zip.
            try {
                $legacyRecord = Join-Path $legacyLocal 'go.json'
                if (Test-Path -LiteralPath $legacyRecord -PathType Leaf) {
                    $recItem = Get-Item -LiteralPath $legacyRecord -Force
                    if (-not ($recItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                        $cached = Get-Content -LiteralPath $legacyRecord -Raw | ConvertFrom-Json
                        if ($cached.version -eq $Catalog.go.version -and $cached.executable) {
                            $exeFull = [IO.Path]::GetFullPath([string]$cached.executable)
                            if (Test-LocalPathInside $exeFull $legacyLocal) {
                                $goDir = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $exeFull)))
                                if ($goDir -and (Test-LocalPathInside $goDir $legacyLocal)) {
                                    $zip = Join-Path $goDir 'go.zip'
                                    if ((Test-Path -LiteralPath $zip -PathType Leaf) -and $seen.Add($zip)) { $candidates.Add($zip) }
                                }
                            }
                        }
                    }
                }
            } catch { }
            foreach ($dir in Get-ChildItem -LiteralPath $legacyLocal -Directory -Filter 'go-*' -ErrorAction SilentlyContinue) {
                if ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint) { continue }
                $zip = Join-Path $dir.FullName 'go.zip'
                if ((Test-Path -LiteralPath $zip -PathType Leaf) -and $seen.Add($zip)) { $candidates.Add($zip) }
            }
        } catch { continue }
    }
    return @($candidates)
}

function Import-LegacyLocalGo($Catalog, [string]$Workspace, [string[]]$LegacyRoots) {
    $toolchainParent = Assert-LocalCacheSubpath $Workspace 'toolchains/go' 'Directory'
    $target = Assert-LocalCacheSubpath $Workspace ('toolchains/go/' + $Catalog.go.version) 'Directory'
    # Legacy import runs only when the versioned target directory does not exist; existing damaged targets recover via verified download.
    if (Test-Path -LiteralPath $target) { return $null }
    $expectedHash = ([string]$Catalog.go.windows_amd64_sha256).ToLowerInvariant()
    $candidates = @(Find-LegacyGoArchiveCandidates $Catalog $LegacyRoots)
    if ($candidates.Count -eq 0) { return $null }
    [IO.Directory]::CreateDirectory($toolchainParent) | Out-Null
    foreach ($zipPath in $candidates) {
        $staging = Join-Path $toolchainParent ('.importing-' + $Catalog.go.version + '-' + [guid]::NewGuid().ToString('N'))
        try {
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($zipPath)) }
            [IO.Directory]::CreateDirectory($staging) | Out-Null
            $stagedZip = Join-Path $staging 'go.zip'
            # Single-pass copy + SHA-256 verification into private staging eliminates TOCTOU between verify and extract.
            if (-not (Copy-AndVerifyZipStream $zipPath $stagedZip $expectedHash)) { continue }
            Expand-SafeLocalArchive $stagedZip (Join-Path $staging 'toolchain')
            Remove-Item -LiteralPath $stagedZip -Force
            $stagedExe = Join-Path $staging 'toolchain/go/bin/go.exe'
            if (-not (Test-LocalGoVersion $stagedExe $Catalog.go.version)) { throw 'Imported Go archive failed version check.' }
            Write-LocalGoToolchainReceipt $staging $Catalog
            if (Test-Path -LiteralPath $target) { return $null }
            [IO.Directory]::Move($staging, $target)
            $staging = $null
            Write-Host "Imported verified Go $($Catalog.go.version) archive into shared local build cache from '$zipPath'; old out/local-install was preserved and can be removed manually."
            return (Join-Path $target 'toolchain/go/bin/go.exe')
        } catch {
            Write-Host "Skipping legacy Go import from '$zipPath': $($_.Exception.Message)"
        } finally {
            if ($staging -and (Test-Path -LiteralPath $staging)) {
                try { Remove-LocalCacheTree $staging $toolchainParent } catch { }
            }
        }
    }
    return $null
}

function Import-LegacyGoCache([string]$Workspace, [string]$RelativeTarget, [string]$RelativeLegacyPath, [string[]]$LegacyRoots, [string]$Label) {
    $destination = $null
    try { $destination = Assert-LocalCacheSubpath $Workspace $RelativeTarget 'Directory' }
    catch { Write-Host "Skipping legacy $Label import: $($_.Exception.Message)"; return $false }
    if (Test-Path -LiteralPath $destination) { return $false }
    foreach ($root in $LegacyRoots) {
        $legacyLock = $null
        $staging = $null
        try {
            $legacyLocal = Join-Path $root 'out/local-install'
            if (-not (Test-Path -LiteralPath $legacyLocal -PathType Container)) { continue }
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($legacyLocal)) }
            $lockPath = Join-Path $legacyLocal '.run.lock'
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($lockPath)) }
            # Always acquire the checked legacy .run.lock (OpenOrCreate) so an older install-local cannot start writing mid-copy.
            $legacyLock = [IO.File]::Open($lockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
            $source = Join-Path $root $RelativeLegacyPath
            if (-not (Test-Path -LiteralPath $source -PathType Container)) { continue }
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($source)) }
            $nonEmpty = [IO.Directory]::EnumerateFileSystemEntries($source) | Select-Object -First 1
            if (-not $nonEmpty) { continue }
            $parent = Split-Path -Parent $destination
            [IO.Directory]::CreateDirectory($parent) | Out-Null
            $staging = $destination + '.importing-' + [guid]::NewGuid().ToString('N')
            Copy-LocalCacheTree $source $staging ("legacy $Label")
            if (Test-Path -LiteralPath $destination) { continue }
            [IO.Directory]::Move($staging, $destination)
            $staging = $null
            Write-Host "Imported legacy $Label into shared local build cache from '$source'; old out/cache was preserved and can be removed manually."
            return $true
        } catch {
            Write-Host "Skipping legacy $Label import from '$root': $($_.Exception.Message)"
        } finally {
            if ($null -ne $legacyLock) { $legacyLock.Dispose() }
            if ($staging -and (Test-Path -LiteralPath $staging)) {
                try { Remove-LocalCacheTree $staging $Workspace } catch { }
            }
        }
    }
    return $false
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

function Get-LocalApplicationFiles([string]$Directory) {
    $pending = [Collections.Generic.Stack[string]]::new()
    $pending.Push($Directory)
    while ($pending.Count) {
        foreach ($entry in Get-ChildItem -LiteralPath $pending.Pop() -Force) {
            if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected application reparse point: $($entry.FullName)" }
            if ($entry.PSIsContainer) { $pending.Push($entry.FullName) }
            elseif ($entry.FullName -ne (Join-Path $Directory 'local-build.json')) { $entry }
        }
    }
}

function New-LocalApplicationReceipt([string]$Directory, [string]$Source, [string]$DependencyKey) {
    $identity = Get-Content -LiteralPath (Join-Path $Directory 'input-host.json') -Raw | ConvertFrom-Json
    if ($identity.source_sha256 -ne $Source) { throw 'Application source identity mismatch.' }
    $files = @(Get-LocalApplicationFiles $Directory | Sort-Object FullName | ForEach-Object { Get-LocalFileDigest $Directory $_ })
    Write-LocalRecord @{schema=1;kind='local-application';version=$identity.version;source_sha256=$Source;dependency_key=$DependencyKey;files=$files} (Join-Path $Directory 'local-build.json')
}

function Publish-LocalApplicationDirectory([string]$Source, [string]$Destination) {
    # Match Publish-InstallDirectory in the standalone installer. An open child can cause access denied.
    $delays = @(100, 200, 400, 800)
    for ($attempt = 0; ; $attempt++) {
        try {
            [IO.Directory]::Move($Source, $Destination)
            return
        } catch {
            $code = $_.Exception.GetBaseException().HResult
            if ($attempt -ge $delays.Count -or $code -notin @(0x80070005, 0x80070020, 0x80070021)) { throw }
            Write-Host ("Retrying application cache rename in {0} ms (0x{1:X8}): {2}" -f $delays[$attempt], $code, $Source)
            Start-Sleep -Milliseconds $delays[$attempt]
        }
    }
}

function Test-LocalApplicationKey([string]$Key) {
    return ($Key -match '^[a-fA-F0-9]{64}(?:[a-fA-F0-9]{64})?-[a-fA-F0-9]{64}$')
}

function Get-ManagedLocalApplicationDir([string]$Workspace, [string]$Key) {
    if (-not (Test-LocalApplicationKey $Key)) { throw "Invalid local application cache key: $Key" }
    return (Assert-LocalCacheSubpath $Workspace ('applications/' + $Key) 'Directory')
}

function Read-LocalApplicationIndex([string]$Workspace) {
    $entries = @{}
    $nextSeq = [long]0
    $appsDir = Assert-LocalCacheSubpath $Workspace 'applications' 'Directory'
    $indexPath = Assert-LocalCacheSubpath $Workspace 'applications-index.json' 'File'
    if (Test-Path -LiteralPath $indexPath -PathType Leaf) {
        try {
            $doc = Get-Content -LiteralPath $indexPath -Raw | ConvertFrom-Json
            if ($doc.schema -eq 2 -and $null -ne $doc.entries) {
                if ($doc.PSObject.Properties['seq']) { $nextSeq = [long]$doc.seq }
                foreach ($prop in $doc.entries.PSObject.Properties) {
                    try {
                        $k = [string]$prop.Name
                        if (-not (Test-LocalApplicationKey $k)) { continue }
                        $val = $prop.Value
                        if ($null -eq $val -or -not $val.PSObject.Properties['directory'] -or -not $val.directory) { continue }
                        $dirText = [string]$val.directory
                        $dirFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($dirText))
                        # If the entry resides under applications/, strictly bind it to the key-derived direct directory.
                        if (Test-LocalPathInside $dirFull $appsDir) {
                            $dirFull = Trim-LocalPathEnd (Join-Path $appsDir $k)
                        }
                        $sha = if ($val.PSObject.Properties['sha256']) { [string]$val.sha256 } else { '' }
                        if ($sha -notmatch '^[a-fA-F0-9]{64}$') { continue }
                        $rawUtc = if ($val.PSObject.Properties['last_used_utc']) { $val.last_used_utc } else { '' }
                        $utcText = if ($rawUtc -is [DateTime]) { $rawUtc.ToUniversalTime().ToString('o') } else { [string]$rawUtc }
                        $itemSeq = if ($val.PSObject.Properties['last_used_seq']) { [long]$val.last_used_seq } else { [long]0 }
                        if ($itemSeq -gt $nextSeq) { $nextSeq = $itemSeq }
                        $entries[$k] = @{
                            directory = $dirFull
                            sha256 = $sha.ToLowerInvariant()
                            last_used_utc = $utcText
                            last_used_seq = $itemSeq
                        }
                    } catch { continue }
                }
            }
        } catch { }
    }
    if (Test-Path -LiteralPath $appsDir -PathType Container) {
        foreach ($child in Get-ChildItem -LiteralPath $appsDir -Directory -ErrorAction SilentlyContinue) {
            try {
                if ($child.Attributes -band [IO.FileAttributes]::ReparsePoint) { continue }
                if (-not (Test-LocalApplicationKey $child.Name) -or $entries.ContainsKey($child.Name)) { continue }
                $sha = '0' * 64
                try {
                    $manifest = Join-Path $child.FullName 'local-build.json'
                    if (Test-Path -LiteralPath $manifest -PathType Leaf) {
                        $sha = (Get-FileHash -LiteralPath $manifest).Hash.ToLowerInvariant()
                    }
                } catch { }
                $entries[$child.Name] = @{
                    directory = $child.FullName
                    sha256 = $sha
                    last_used_utc = $child.LastWriteTimeUtc.ToString('o')
                    last_used_seq = [long]0
                }
            } catch { continue }
        }
    }
    if ($nextSeq -ge ([long]::MaxValue - 1024)) {
        $nextSeq = [long]0
        foreach ($rk in @($entries.Keys | Sort-Object { [long]$entries[$_].last_used_seq }, { [string]$entries[$_].last_used_utc }, { [string]$_ })) {
            $nextSeq++
            $entries[$rk].last_used_seq = $nextSeq
        }
    }
    return @{ entries = $entries; seq = $nextSeq }
}

function Write-LocalApplicationIndex([string]$Workspace, [hashtable]$Entries, [long]$Seq) {
    $indexPath = Assert-LocalCacheSubpath $Workspace 'applications-index.json' 'File'
    Write-LocalRecord @{ schema = 2; seq = $Seq; entries = $Entries } $indexPath
}

function Test-LocalApplicationRecord([string]$Workspace, $Record, [string]$Source, [string]$DependencyKey) {
    if (-not $Record.directory) { throw 'Missing application cache directory.' }
    $root = Trim-LocalPathEnd ([IO.Path]::GetFullPath([string]$Record.directory))
    $wsFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Workspace))
    if ($root.Equals($wsFull, (Get-LocalPathComparison)) -or -not (Test-LocalPathInside $root $wsFull)) {
        throw 'Application cache is outside its workspace.'
    }
    if ($IsWindows) { Assert-NoReparseSegments $root }
    $manifest = Assert-LocalPlainFile $root 'local-build.json'
    if ((Get-FileHash -LiteralPath $manifest.FullName).Hash -ne $Record.sha256) { throw 'Application receipt changed.' }
    $receipt = Get-Content -LiteralPath $manifest.FullName -Raw | ConvertFrom-Json
    if ($receipt.schema -ne 1 -or $receipt.kind -ne 'local-application' -or $receipt.source_sha256 -ne $Source -or $receipt.dependency_key -ne $DependencyKey) { return $null }
    Assert-LocalFileDigests $root $receipt.files
    if (@(Get-LocalApplicationFiles $root).Count -ne @($receipt.files).Count) { throw 'Unexpected application files.' }
    return $root
}

function Find-LocalApplication([string]$Workspace, [string]$Source, [string]$DependencyKey) {
    $key = "$Source-$DependencyKey"
    $index = Read-LocalApplicationIndex $Workspace
    $entries = $index.entries
    $seq = [long]$index.seq
    if ($entries.ContainsKey($key)) {
        try {
            $root = Test-LocalApplicationRecord $Workspace $entries[$key] $Source $DependencyKey
            if ($root) {
                $seq++
                $entries[$key].last_used_utc = (Get-Date).ToUniversalTime().ToString('o')
                $entries[$key].last_used_seq = $seq
                Write-LocalApplicationIndex $Workspace $entries $seq
                return $root
            }
        } catch {
            Write-Host "Application cache rejected; rebuilding: $($_.Exception.Message)"
            $entries.Remove($key)
            try { Write-LocalApplicationIndex $Workspace $entries $seq } catch { }
        }
        return $null
    }
    $legacyPath = Assert-LocalCacheSubpath $Workspace 'application.json' 'File'
    if (-not (Test-Path -LiteralPath $legacyPath -PathType Leaf)) { return $null }
    try {
        $record = Get-Content -LiteralPath $legacyPath -Raw | ConvertFrom-Json
        return (Test-LocalApplicationRecord $Workspace $record $Source $DependencyKey)
    } catch { Write-Host "Application cache rejected; rebuilding: $($_.Exception.Message)"; return $null }
}

function Save-LocalApplication([string]$Workspace, [string]$Directory, [int]$MaxEntries = 5) {
    $dirFull = Trim-LocalPathEnd ([IO.Path]::GetFullPath($Directory))
    if ($IsWindows) { Assert-NoReparseSegments $dirFull }
    $manifestFile = Assert-LocalPlainFile $dirFull 'local-build.json'
    $receipt = Get-Content -LiteralPath $manifestFile.FullName -Raw | ConvertFrom-Json
    $key = "$($receipt.source_sha256)-$($receipt.dependency_key)"
    if (-not (Test-LocalApplicationKey $key)) { throw "Invalid local application key: $key" }
    $hash = (Get-FileHash -LiteralPath $manifestFile.FullName).Hash.ToLowerInvariant()
    $index = Read-LocalApplicationIndex $Workspace
    $entries = $index.entries
    $seq = [long]$index.seq + 1
    $entries[$key] = @{
        directory = $dirFull
        sha256 = $hash
        last_used_utc = (Get-Date).ToUniversalTime().ToString('o')
        last_used_seq = $seq
    }
    if ($MaxEntries -gt 0 -and $entries.Count -gt $MaxEntries) {
        $appsDir = Assert-LocalCacheSubpath $Workspace 'applications' 'Directory'
        $ordered = @($entries.Keys | Where-Object { $_ -ne $key } | Sort-Object { [long]$entries[$_].last_used_seq }, { [string]$entries[$_].last_used_utc }, { [string]$_ })
        $toEvictCount = $entries.Count - $MaxEntries
        $evictKeys = @($ordered | Select-Object -First $toEvictCount)
        $retainedDirs = [Collections.Generic.HashSet[string]]::new($(if ($IsWindows) { [StringComparer]::OrdinalIgnoreCase } else { [StringComparer]::Ordinal }))
        $null = $retainedDirs.Add($dirFull)
        $null = $retainedDirs.Add((Trim-LocalPathEnd (Join-Path $appsDir $key)))
        foreach ($keepKey in $entries.Keys) {
            if ($keepKey -notin $evictKeys) {
                $null = $retainedDirs.Add((Trim-LocalPathEnd (Join-Path $appsDir $keepKey)))
                try { $null = $retainedDirs.Add((Trim-LocalPathEnd ([IO.Path]::GetFullPath([string]$entries[$keepKey].directory)))) } catch { }
            }
        }
        foreach ($evictKey in $evictKeys) {
            try {
                $derivedDir = Trim-LocalPathEnd (Get-ManagedLocalApplicationDir $Workspace $evictKey)
                if ($retainedDirs.Contains($derivedDir)) {
                    $entries.Remove($evictKey)
                    continue
                }
                if (Test-Path -LiteralPath $derivedDir) {
                    Remove-LocalCacheTree $derivedDir $appsDir
                }
                $entries.Remove($evictKey)
            } catch {
                $entries[$evictKey].last_used_seq = [long]0
                Write-Host "Could not evict stale application cache for '$evictKey' (retained for retry): $($_.Exception.Message)"
            }
        }
    }
    Write-LocalApplicationIndex $Workspace $entries $seq
}
