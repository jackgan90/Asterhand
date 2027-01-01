#requires -Version 7.0
# Thin pure-PowerShell Go bootstrapper and JSON runner for cmd/asterhand-dev.
. (Join-Path $PSScriptRoot 'local-dev-tool-go.ps1')

$script:AsterhandDevToolSessionPath = ''

function Get-AsterhandDevToolDefaultCacheDir {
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

function Trim-BootstrapPathEnd([string]$Path) {
    $root = [IO.Path]::GetPathRoot($Path)
    if ($IsWindows) {
        if ($Path.Length -le $root.Length) { return $Path }
        return $Path.TrimEnd('\', '/')
    }
    if ($Path -eq '/') { return $Path }
    return $Path.TrimEnd('/')
}

function Test-BootstrapPathInside([string]$Candidate, [string]$Parent) {
    $cmp = if ($IsWindows) { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    $candFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($Candidate))
    $parentFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($Parent))
    if ($candFull.Equals($parentFull, $cmp)) { return $true }
    $sep = if ($IsWindows) { '\' } else { '/' }
    $prefix = $parentFull.TrimEnd('\', '/') + $sep
    return $candFull.StartsWith($prefix, $cmp)
}

function Assert-AsterhandDevToolNoReparse([string]$FullPath) {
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

function Resolve-BootstrapCacheTarget {
    param(
        [string]$ExplicitCacheDir = '',
        [switch]$ExplicitSpecified
    )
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
        $raw = Get-AsterhandDevToolDefaultCacheDir
    }
    if ($raw.Contains('"') -or $raw.Contains("`r") -or $raw.Contains("`n")) {
        throw 'Invalid local build cache directory.'
    }
    $prov = $null; $drv = $null
    $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($raw, [ref]$prov, [ref]$drv)
    if ($prov.Name -ne 'FileSystem') { throw 'Local build cache directory must use the FileSystem provider.' }
    $full = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($resolved))
    $root = Trim-BootstrapPathEnd ([IO.Path]::GetPathRoot($full))
    $cmp = if ($IsWindows) { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    $homeDir = if ($IsWindows) { $env:USERPROFILE } else { $HOME }
    if ($full.Equals($root, $cmp) -or ($homeDir -and $full.Equals((Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($homeDir))), $cmp))) {
        throw 'Use a dedicated local build cache directory, not a drive root or user home.'
    }
    Assert-AsterhandDevToolNoReparse $full
    if (Test-Path -LiteralPath $full) {
        $item = Get-Item -LiteralPath $full -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Local build cache directory must not be a reparse point: $full" }
        if (-not $item.PSIsContainer) { throw "Local build cache path is not a directory: $full" }
    }
    return @{ path = $full; is_default = $isDefault }
}

function Resolve-BootstrapPhysicalPath([string]$InputPath, [int]$Depth = 0) {
    $raw = [IO.Path]::GetFullPath($InputPath)
    if ($raw.StartsWith('\\?\UNC\', [StringComparison]::OrdinalIgnoreCase)) { $raw = '\\' + $raw.Substring(8) }
    elseif ($raw.StartsWith('\\?\')) { $raw = $raw.Substring(4) }
    $full = Trim-BootstrapPathEnd $raw
    if ($Depth -ge 16) { return $full }
    $root = [IO.Path]::GetPathRoot($full)
    if ($full.Length -le $root.Length) { return $full }
    $rest = $full.Substring($root.Length)
    $sepPattern = if ($IsWindows) { '[/\\]' } else { '/' }
    $parts = @($rest -split $sepPattern | Where-Object { $_ })
    $current = $root
    for ($i = 0; $i -lt $parts.Count; $i++) {
        $current = Join-Path $current $parts[$i]
        if (-not (Test-Path -LiteralPath $current)) {
            for ($j = $i + 1; $j -lt $parts.Count; $j++) { $current = Join-Path $current $parts[$j] }
            return (Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($current)))
        }
        $item = Get-Item -LiteralPath $current -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            $resolved = try { $item.ResolveLinkTarget($true) } catch { try { $item.ResolveLinkTarget($false) } catch { $null } }
            if ($null -ne $resolved) {
                $rebuilt = $resolved.FullName
                if ($rebuilt.StartsWith('\\?\UNC\', [StringComparison]::OrdinalIgnoreCase)) { $rebuilt = '\\' + $rebuilt.Substring(8) }
                elseif ($rebuilt.StartsWith('\\?\')) { $rebuilt = $rebuilt.Substring(4) }
                for ($j = $i + 1; $j -lt $parts.Count; $j++) { $rebuilt = Join-Path $rebuilt $parts[$j] }
                $cmp = if ($IsWindows) { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
                if (-not $rebuilt.Equals($full, $cmp)) {
                    return (Resolve-BootstrapPhysicalPath $rebuilt ($Depth + 1))
                }
            }
        }
    }
    return (Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($current)))
}

function Write-BootstrapAtomicJson($Record, [string]$Path) {
    $parent = Split-Path -Parent $Path
    if ($parent) { [IO.Directory]::CreateDirectory($parent) | Out-Null }
    $tmp = $Path + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        $json = ($Record | ConvertTo-Json -Depth 12) + "`n"
        [IO.File]::WriteAllText($tmp, $json, [Text.UTF8Encoding]::new($false))
        [IO.File]::Move($tmp, $Path, $true)
    } finally {
        if (Test-Path -LiteralPath $tmp) { try { Remove-Item -LiteralPath $tmp -Force } catch { } }
    }
}

function Assert-BootstrapCacheSeparatePrecheck([string]$CacheDir, [string]$Repository, [string]$InstallDir, [string]$DataDir) {
    $cacheCanon = Resolve-BootstrapPhysicalPath $CacheDir
    $repoCanon = Resolve-BootstrapPhysicalPath $Repository
    $cmp = if ($IsWindows) { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    if ($cacheCanon.Equals($repoCanon, $cmp) -or (Test-BootstrapPathInside $repoCanon $cacheCanon)) {
        throw 'Local build cache directory must not equal or contain the source repository.'
    }
    if (Test-BootstrapPathInside $cacheCanon $repoCanon) {
        $rel = [IO.Path]::GetRelativePath($repoCanon, $cacheCanon).Replace('\', '/')
        $first = ($rel -split '/')[0]
        if ($IsWindows) { $first = $first.ToLowerInvariant() }
        if ($first -notin @('out', 'bin', 'dist', 'work', 'local', 'data', 'artifacts')) {
            throw "Local build cache directory inside the repository must reside under an excluded output directory (such as out/), not '$rel'."
        }
    }
    $others = [Collections.Generic.List[string]]::new()
    $recordedData = ''
    if ($InstallDir) {
        $instCanon = Resolve-BootstrapPhysicalPath $InstallDir
        $others.Add($instCanon)
        $recordPath = Join-Path $instCanon 'installation.json'
        if (Test-Path -LiteralPath $recordPath -PathType Leaf) {
            try {
                $recText = ([IO.File]::ReadAllText($recordPath, [Text.UTF8Encoding]::new($false))).TrimStart([char]0xFEFF)
                $rec = $recText | ConvertFrom-Json
                if ($rec.PSObject.Properties['data'] -and $rec.data -and [IO.Path]::IsPathRooted([string]$rec.data)) {
                    $recordedData = [string]$rec.data
                    $others.Add((Resolve-BootstrapPhysicalPath $recordedData))
                }
            } catch { }
        }
    }
    $effectiveData = if ($DataDir) { $DataDir } elseif ($recordedData) { $recordedData } elseif ($IsWindows -and $env:APPDATA) { Join-Path $env:APPDATA 'Asterhand' } else { '' }
    if ($effectiveData) { $others.Add((Resolve-BootstrapPhysicalPath $effectiveData)) }
    foreach ($other in $others) {
        if ((Test-BootstrapPathInside $cacheCanon $other) -or (Test-BootstrapPathInside $other $cacheCanon)) {
            throw "Local build cache directory must be separate from installation and data directories: $other"
        }
    }
}

function Test-ValidNativeDevToolBinary([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $false }
    try {
        $item = Get-Item -LiteralPath $Path -Force
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.Length -lt 64) { return $false }
        if ($IsWindows) {
            $fs = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
            try {
                $hdr = New-Object byte[] 2
                if ($fs.Read($hdr, 0, 2) -ne 2 -or $hdr[0] -ne 0x4D -or $hdr[1] -ne 0x5A) { return $false }
            } finally { $fs.Dispose() }
        }
        return $true
    } catch { return $false }
}

function Get-AsterhandDevToolSourceHash([string]$RepositoryRoot) {
    $rootFull = [IO.Path]::GetFullPath($RepositoryRoot)
    $entries = [Collections.Generic.List[object]]::new()
    foreach ($relFile in @('go.mod', 'go.sum')) {
        $p = Join-Path $rootFull $relFile
        if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { throw "Missing required devtool build input: $p" }
        $item = Get-Item -LiteralPath $p -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Devtool build input cannot be a reparse point: $relFile" }
        $entries.Add(@{ rel = $relFile; full = $item.FullName; size = $item.Length })
    }
    foreach ($relDir in @('cmd/asterhand-dev', 'internal/devtool', 'internal/buildinfo', 'internal/platform/winfs',
            'internal/platform/wincom', 'internal/platform/bundleverify', 'internal/i18n')) {
        $dirPath = Join-Path $rootFull $relDir
        if (-not (Test-Path -LiteralPath $dirPath -PathType Container)) { throw "Missing required devtool source directory: $dirPath" }
        $dirItem = Get-Item -LiteralPath $dirPath -Force
        if ($dirItem.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Devtool source directory cannot be a reparse point: $relDir" }
        foreach ($child in Get-ChildItem -LiteralPath $dirPath -Recurse -File -Force) {
            if ($child.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Devtool source file cannot be a reparse point: $($child.FullName)" }
            $rel = [IO.Path]::GetRelativePath($rootFull, $child.FullName).Replace('\', '/')
            # bundleverify imports i18n, which embeds all locale catalogs.
            $goSource = $child.Extension -eq '.go' -and -not $child.Name.EndsWith('_test.go', [StringComparison]::OrdinalIgnoreCase)
            if (-not $goSource -and $rel -notlike 'internal/i18n/locales/*') { continue }
            $entries.Add(@{ rel = $rel; full = $child.FullName; size = $child.Length })
        }
    }
    $arch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    $os = if ($IsWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
    $lines = [Collections.Generic.List[string]]::new()
    $lines.Add('schema:v2')
    $lines.Add("target:$os/$arch")
    foreach ($entry in ($entries | Sort-Object -Property @{ Expression = { $_.rel } })) {
        $fileHash = (Get-FileHash -LiteralPath $entry.full -Algorithm SHA256).Hash.ToLowerInvariant()
        $lines.Add("$($entry.rel):$($entry.size):$fileHash")
    }
    $digest = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes(($lines -join "`n")))).ToLowerInvariant()
    return $digest.Substring(0, 16)
}

function Get-AsterhandDevToolCachedPath([string]$RepositoryRoot, [string]$CacheRoot) {
    $hash16 = Get-AsterhandDevToolSourceHash $RepositoryRoot
    $ext = if ($IsWindows) { '.exe' } else { '' }
    return (Join-Path (Join-Path $CacheRoot 'tools') ("asterhand-dev-v2-$hash16$ext"))
}

function Publish-AsterhandDevToolBinary([string]$SourceBinary, [string]$TargetBinary) {
    if (-not (Test-ValidNativeDevToolBinary $SourceBinary)) {
        throw "Refusing to publish invalid asterhand-dev binary: $SourceBinary"
    }
    $toolsDir = Split-Path -Parent $TargetBinary
    Assert-AsterhandDevToolNoReparse $toolsDir
    Assert-AsterhandDevToolNoReparse $TargetBinary
    [IO.Directory]::CreateDirectory($toolsDir) | Out-Null
    if (Test-ValidNativeDevToolBinary $TargetBinary) { return $TargetBinary }
    $tmpCopy = Join-Path $toolsDir ('.' + (Split-Path -Leaf $TargetBinary) + '.' + [guid]::NewGuid().ToString('N') + '.tmp')
    try {
        [IO.File]::Copy($SourceBinary, $tmpCopy, $true)
        try {
            [IO.File]::Move($tmpCopy, $TargetBinary, $false)
        } catch {
            if (-not (Test-ValidNativeDevToolBinary $TargetBinary)) {
                [IO.File]::Move($tmpCopy, $TargetBinary, $true)
            }
        }
        return $TargetBinary
    } finally {
        if (Test-Path -LiteralPath $tmpCopy) { try { Remove-Item -LiteralPath $tmpCopy -Force } catch { } }
    }
}

function Invoke-BootstrapGoBuild {
    param(
        [Parameter(Mandatory)][string]$RepositoryRoot,
        [Parameter(Mandatory)][string]$GoExecutable,
        [Parameter(Mandatory)][string]$OutputPath,
        [string]$GoBuildCache = '',
        [string]$GoModCache = ''
    )
    $hostOS = if ($IsWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
    $rawArch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    $hostArch = switch ($rawArch) { 'x64' { 'amd64' } 'arm64' { 'arm64' } default { $rawArch } }
    $pinned = [ordered]@{
        GOOS        = $hostOS
        GOARCH      = $hostArch
        CGO_ENABLED = '0'
        GOAMD64     = if ($hostArch -eq 'amd64') { 'v1' } else { '' }
        GOTOOLCHAIN = 'local'
        GOWORK      = 'off'
        GOFLAGS     = ''
    }
    if ($GoBuildCache) { $pinned['GOCACHE'] = $GoBuildCache }
    if ($GoModCache) { $pinned['GOMODCACHE'] = $GoModCache }
    $saved = @{}
    foreach ($k in $pinned.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
    $utf8 = [Text.UTF8Encoding]::new($false)
    $psi = [Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $GoExecutable
    $psi.WorkingDirectory = $RepositoryRoot
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = $utf8
    $psi.StandardErrorEncoding = $utf8
    foreach ($a in @('build', '-o', $OutputPath, './cmd/asterhand-dev')) { $null = $psi.ArgumentList.Add($a) }
    try {
        foreach ($entry in $pinned.GetEnumerator()) { [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value) }
        $watch = [Diagnostics.Stopwatch]::StartNew()
        $proc = [Diagnostics.Process]::new()
        $proc.StartInfo = $psi
        try {
            $null = $proc.Start()
            $stdoutTask = $proc.StandardOutput.ReadToEndAsync()
            $stderrTask = $proc.StandardError.ReadToEndAsync()
            while (-not $proc.WaitForExit(5000)) {
                Write-Host ("[running] Build asterhand-dev tool: {0:n1}s elapsed" -f $watch.Elapsed.TotalSeconds)
            }
            $stdout = $stdoutTask.GetAwaiter().GetResult().Trim()
            $stderr = $stderrTask.GetAwaiter().GetResult().Trim()
            if ($proc.ExitCode -ne 0) {
                $detail = (@($stderr, $stdout) | Where-Object { $_ }) -join "`n"
                throw "Failed to build cmd/asterhand-dev: $detail"
            }
        } finally { $proc.Dispose() }
        if (-not (Test-ValidNativeDevToolBinary $OutputPath)) {
            throw "Built asterhand-dev binary failed native format verification: $OutputPath"
        }
    } finally {
        foreach ($entry in $saved.GetEnumerator()) { [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value) }
    }
}

function Resolve-BootstrapGoCacheDirs {
    param(
        [Parameter(Mandatory)][string]$CacheRoot,
        [Parameter(Mandatory)][string]$RepositoryRoot,
        [Parameter(Mandatory)][bool]$AllowLegacy,
        [Parameter(Mandatory)][bool]$NoPublish,
        [Parameter(Mandatory)][string]$StagingParent,
        [Parameter(Mandatory)][string]$SharedGoBuild,
        [Parameter(Mandatory)][string]$SharedGoModules
    )
    $tempWorkDir = ''
    $goBuild = ''
    $goMod = ''
    if ($NoPublish) {
        # Before .run.lock / separation verification, NEVER write to $env:GOCACHE, $env:GOMODCACHE, <workspace>, or legacy out/cache.
        $tempWorkDir = Join-Path $StagingParent ('go-cache-' + [guid]::NewGuid().ToString('N'))
        $goBuild = Join-Path $tempWorkDir 'go-build'
        $tempMod = Join-Path $tempWorkDir 'go-modules'
        [IO.Directory]::CreateDirectory($goBuild) | Out-Null
        [IO.Directory]::CreateDirectory($tempMod) | Out-Null
        $null = Seed-BootstrapTempModCache $CacheRoot $RepositoryRoot $AllowLegacy $tempMod $env:GOMODCACHE
        return @{ temp_dir = $tempWorkDir; go_build = $goBuild; go_mod = $tempMod }
    }
    if (-not $env:GOCACHE) {
        if ($AllowLegacy -and -not (Test-Path -LiteralPath $SharedGoBuild -PathType Container)) {
            $tempWorkDir = Join-Path ([IO.Path]::GetTempPath()) ('asterhand-dev-cache-' + [guid]::NewGuid().ToString('N'))
            $goBuild = Join-Path $tempWorkDir 'go-build'
            [IO.Directory]::CreateDirectory($goBuild) | Out-Null
        } else {
            $goBuild = $SharedGoBuild
        }
    }
    if (-not $env:GOMODCACHE) {
        if (Test-Path -LiteralPath $SharedGoModules -PathType Container) {
            $goMod = $SharedGoModules
        } elseif ($AllowLegacy) {
            if (-not $tempWorkDir) {
                $tempWorkDir = Join-Path ([IO.Path]::GetTempPath()) ('asterhand-dev-cache-' + [guid]::NewGuid().ToString('N'))
            }
            $tempMod = Join-Path $tempWorkDir 'go-modules'
            [IO.Directory]::CreateDirectory($tempMod) | Out-Null
            $goMod = if (Seed-BootstrapTempModCache '' $RepositoryRoot $true $tempMod) { $tempMod } else { $SharedGoModules }
        } else {
            $goMod = $SharedGoModules
        }
    }
    return @{ temp_dir = $tempWorkDir; go_build = $goBuild; go_mod = $goMod }
}

function Resolve-AsterhandDevTool {
    param(
        [string]$RepositoryRoot = '',
        [string]$CacheDir = '',
        [switch]$CacheDirSpecified,
        [string]$Go = '',
        [switch]$RequirePinnedGo,
        [switch]$NoPublish,
        [string]$TempOutputDir = ''
    )
    if (-not [string]::IsNullOrWhiteSpace($env:ASTERHAND_DEV_TOOL) -and (Test-ValidNativeDevToolBinary $env:ASTERHAND_DEV_TOOL)) {
        return [IO.Path]::GetFullPath($env:ASTERHAND_DEV_TOOL)
    }
    $repoRoot = if ($RepositoryRoot) { [IO.Path]::GetFullPath($RepositoryRoot) } else { Split-Path -Parent $PSScriptRoot }
    $cacheTarget = Resolve-BootstrapCacheTarget -ExplicitCacheDir $CacheDir -ExplicitSpecified:$CacheDirSpecified
    $cacheRoot = $cacheTarget.path
    $allowLegacy = [bool]$cacheTarget.is_default
    $target = Get-AsterhandDevToolCachedPath $repoRoot $cacheRoot
    Assert-AsterhandDevToolNoReparse $target
    if (Test-ValidNativeDevToolBinary $target) { return $target }

    # Always reject reparse points / junctions on shared Go cache subdirectories before running go build.
    $sharedGoBuild = Join-Path $cacheRoot 'go-build'
    $sharedGoModules = Join-Path $cacheRoot 'go-modules'
    Assert-AsterhandDevToolNoReparse $sharedGoBuild
    Assert-AsterhandDevToolNoReparse $sharedGoModules

    $ext = if ($IsWindows) { '.exe' } else { '' }
    $ephemeralDir = ''
    $stagingParent = if ($NoPublish) {
        if ($TempOutputDir) { $TempOutputDir } else {
            $ephemeralDir = Join-Path ([IO.Path]::GetTempPath()) ('asterhand-dev-bootstrap-' + [guid]::NewGuid().ToString('N'))
            $ephemeralDir
        }
    } else {
        Join-Path $cacheRoot 'toolchains/go'
    }
    $goInfo = $null
    $cacheEnv = $null
    $tmpTarget = ''
    $succeeded = $false
    try {
        $goInfo = Resolve-AsterhandDevToolGo -RepositoryRoot $repoRoot -CacheRoot $cacheRoot -ExplicitGo $Go -RequirePinnedGo:$RequirePinnedGo -AllowLegacyImport:$allowLegacy -StagingParent $stagingParent
        $buildDir = if ($NoPublish) { $stagingParent } else { Join-Path $cacheRoot 'tools' }
        [IO.Directory]::CreateDirectory($buildDir) | Out-Null
        $tmpTarget = Join-Path $buildDir ('.asterhand-dev-' + [guid]::NewGuid().ToString('N') + ".tmp$ext")
        $cacheEnv = Resolve-BootstrapGoCacheDirs -CacheRoot $cacheRoot -RepositoryRoot $repoRoot -AllowLegacy $allowLegacy -NoPublish ([bool]$NoPublish) -StagingParent $stagingParent -SharedGoBuild $sharedGoBuild -SharedGoModules $sharedGoModules
        Invoke-BootstrapGoBuild -RepositoryRoot $repoRoot -GoExecutable $goInfo.executable -OutputPath $tmpTarget -GoBuildCache $cacheEnv.go_build -GoModCache $cacheEnv.go_mod
        if ($NoPublish) {
            $finalTemp = Join-Path $buildDir ("asterhand-dev$ext")
            [IO.File]::Move($tmpTarget, $finalTemp, $true)
            $succeeded = $true
            return $finalTemp
        }
        $published = Publish-AsterhandDevToolBinary $tmpTarget $target
        if ($goInfo.staged_dir) { Publish-BootstrapGoToolchain $cacheRoot $goInfo.staged_dir $goInfo.catalog }
        $succeeded = $true
        return $published
    } finally {
        if ($tmpTarget -and (Test-Path -LiteralPath $tmpTarget)) { try { Remove-Item -LiteralPath $tmpTarget -Force } catch { } }
        if ($cacheEnv -and $cacheEnv.temp_dir) { Remove-BootstrapTempDirectory $cacheEnv.temp_dir }
        if ($goInfo -and $goInfo.staged_dir) { Remove-BootstrapTempDirectory $goInfo.staged_dir }
        if ($ephemeralDir -and (-not $NoPublish -or -not $succeeded)) { Remove-BootstrapTempDirectory $ephemeralDir }
    }
}

function Invoke-AsterhandDevToolBinary {
    param(
        [Parameter(Mandatory)][string]$Executable,
        [Parameter(Mandatory)][AllowEmptyString()][string[]]$Arguments,
        [string]$InputJson = '',
        [switch]$HasInputJson,
        [switch]$AsHashtable,
        [string]$ProgressLabel = ''
    )
    $utf8 = [Text.UTF8Encoding]::new($false)
    $psi = [Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $Executable
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.RedirectStandardInput = [bool]$HasInputJson
    $psi.StandardOutputEncoding = $utf8
    $psi.StandardErrorEncoding = $utf8
    foreach ($arg in $Arguments) { $null = $psi.ArgumentList.Add($arg) }

    $proc = [Diagnostics.Process]::new()
    $proc.StartInfo = $psi
    $watch = [Diagnostics.Stopwatch]::StartNew()
    try {
        $null = $proc.Start()
        $stdoutTask = $proc.StandardOutput.ReadToEndAsync()
        $stderrTask = $proc.StandardError.ReadToEndAsync()
        if ($HasInputJson) {
            $bytes = $utf8.GetBytes($InputJson)
            $proc.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
            $proc.StandardInput.BaseStream.Flush()
            $proc.StandardInput.Close()
        }
        if ($ProgressLabel) {
            while (-not $proc.WaitForExit(5000)) {
                Write-Host ("[running] {0}: {1:n1}s elapsed" -f $ProgressLabel, $watch.Elapsed.TotalSeconds)
            }
        } else {
            $proc.WaitForExit()
        }
        $stdout = $stdoutTask.GetAwaiter().GetResult()
        $stderr = $stderrTask.GetAwaiter().GetResult()
        if ($proc.ExitCode -ne 0) {
            $detail = $stderr.Trim()
            if (-not $detail) { $detail = $stdout.Trim() }
            if (-not $detail) { $detail = "asterhand-dev exited with code $($proc.ExitCode)." }
            throw $detail
        }
        $trimmed = $stdout.Trim()
        if (-not $trimmed) { return $null }
        if ($AsHashtable) { return ($trimmed | ConvertFrom-Json -AsHashtable) }
        return ($trimmed | ConvertFrom-Json)
    } finally { $proc.Dispose() }
}

function Invoke-AsterhandDevTool {
    param(
        [Parameter(Mandatory)][AllowEmptyString()][string[]]$Arguments,
        [string]$InputJson = '',
        [switch]$AsHashtable,
        [string]$RepositoryRoot = '',
        [string]$ProgressLabel = ''
    )
    $exe = ''
    if (-not [string]::IsNullOrWhiteSpace($env:ASTERHAND_DEV_TOOL) -and (Test-ValidNativeDevToolBinary $env:ASTERHAND_DEV_TOOL)) {
        $exe = [IO.Path]::GetFullPath($env:ASTERHAND_DEV_TOOL)
    } elseif ($script:AsterhandDevToolSessionPath -and (Test-ValidNativeDevToolBinary $script:AsterhandDevToolSessionPath)) {
        $exe = $script:AsterhandDevToolSessionPath
    } else {
        $exe = Resolve-AsterhandDevTool -RepositoryRoot $RepositoryRoot
        $script:AsterhandDevToolSessionPath = $exe
    }
    $hasInput = $PSBoundParameters.ContainsKey('InputJson')
    return (Invoke-AsterhandDevToolBinary -Executable $exe -Arguments $Arguments -InputJson $InputJson -HasInputJson:$hasInput -AsHashtable:$AsHashtable -ProgressLabel $ProgressLabel)
}
