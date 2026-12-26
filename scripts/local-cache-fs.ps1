#requires -Version 7.0
. (Join-Path $PSScriptRoot 'local-dev-tool.ps1')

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

function Get-DefaultLocalBuildCacheDir {
    return (Get-AsterhandDevToolDefaultCacheDir)
}

function Write-LocalRecord($Record, [string]$Path) {
    $json = $Record | ConvertTo-Json -Depth 12
    $null = Invoke-AsterhandDevTool -Arguments @('cache', 'write-record', '--path', $Path) -InputJson $json
}

function Assert-NoReparseSegments([string]$FullPath) {
    $null = Invoke-AsterhandDevTool -Arguments @('cache', 'check-no-reparse', '--path', $FullPath)
}

function Assert-LocalCacheSubpath([string]$CacheRoot, [string]$Relative, [ValidateSet('Any','Directory','File')][string]$ExpectedKind = 'Any') {
    if ([string]::IsNullOrEmpty($Relative)) { throw "Invalid local cache subpath: $Relative" }
    $res = Invoke-AsterhandDevTool -Arguments @('cache', 'assert-subpath', '--workspace', $CacheRoot, '--rel', $Relative, '--kind', $ExpectedKind)
    return [string]$res.path
}

function Resolve-LocalFileSystemPath([string]$RawPath) {
    if ($RawPath.Contains('"') -or $RawPath.Contains("`r") -or $RawPath.Contains("`n")) {
        throw 'Invalid local build cache directory.'
    }
    $provider = $null
    $drive = $null
    $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($RawPath, [ref]$provider, [ref]$drive)
    if ($provider.Name -ne 'FileSystem') { throw 'Local build cache directory must use the FileSystem provider.' }
    return [IO.Path]::GetFullPath($resolved)
}

function Resolve-LocalBuildCacheDir([string]$ExplicitCacheDir, [switch]$ExplicitSpecified) {
    $argsList = [Collections.Generic.List[string]]::new()
    $argsList.AddRange([string[]]@('cache', 'resolve-dir'))
    if ($ExplicitSpecified -or $ExplicitCacheDir) {
        $argsList.Add('--explicit-specified')
        if ([string]::IsNullOrWhiteSpace($ExplicitCacheDir)) {
            $argsList.AddRange([string[]]@('--explicit', ''))
        } else {
            $argsList.AddRange([string[]]@('--explicit', (Resolve-LocalFileSystemPath $ExplicitCacheDir)))
        }
    } elseif (Test-Path -LiteralPath Env:\ASTERHAND_LOCAL_CACHE_DIR) {
        $envVal = [Environment]::GetEnvironmentVariable('ASTERHAND_LOCAL_CACHE_DIR')
        if ([string]::IsNullOrWhiteSpace($envVal)) {
            $argsList.AddRange([string[]]@('--env-dir', ''))
        } else {
            $argsList.AddRange([string[]]@('--env-dir', (Resolve-LocalFileSystemPath $envVal)))
        }
    }
    $res = Invoke-AsterhandDevTool -Arguments $argsList.ToArray()
    return @{ path = [string]$res.path; is_default = [bool]$res.is_default }
}

function Assert-LocalBuildCacheSeparate([string]$CacheDir, [string]$Repository, [string]$InstallDir, [string]$DataDir) {
    $null = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'assert-separate',
        '--workspace', $CacheDir,
        '--repo', $Repository,
        '--install', $InstallDir,
        '--data', $DataDir
    )
}

function Move-LocalDirectoryWithRetry([string]$Source, [string]$Destination, [string]$Label = 'directory') {
    $null = Invoke-AsterhandDevTool -Arguments @('cache', 'move-dir', '--src', $Source, '--dst', $Destination, '--label', $Label)
}

function Copy-LocalCacheTree([string]$Source, [string]$Destination, [string]$Label = '') {
    $tag = if ($Label) { $Label } else { Split-Path -Leaf $Source }
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $res = Invoke-AsterhandDevTool -Arguments @('cache', 'copy-tree', '--src', $Source, '--dst', $Destination, '--label', $Label) -ProgressLabel ("Copying $tag")
    Write-Host ("[done] Copied {0}: {1} files, {2:n1}s" -f $tag, $res.copied_files, $watch.Elapsed.TotalSeconds)
}

function Remove-LocalCacheTree([string]$Directory, [string]$AllowedParent = '') {
    $argsList = [Collections.Generic.List[string]]::new()
    $argsList.AddRange([string[]]@('cache', 'remove-tree', '--path', $Directory))
    if ($AllowedParent) { $argsList.AddRange([string[]]@('--root', $AllowedParent)) }
    $null = Invoke-AsterhandDevTool -Arguments $argsList.ToArray()
}

function Get-LocalFileDigest([string]$Root, [IO.FileInfo]$File) {
    return @{
        path   = [IO.Path]::GetRelativePath($Root, $File.FullName).Replace('\', '/')
        size   = $File.Length
        sha256 = (Get-FileHash -LiteralPath $File.FullName).Hash.ToLowerInvariant()
    }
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
    $payload = @{ files = @($Files) } | ConvertTo-Json -Depth 6
    $null = Invoke-AsterhandDevTool -Arguments @('cache', 'verify-digests', '--root', $Root) -InputJson $payload
}
