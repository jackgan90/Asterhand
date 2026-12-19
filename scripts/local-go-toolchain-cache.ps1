#requires -Version 7.0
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
            Move-LocalDirectoryWithRetry $staging $target 'legacy Go toolchain'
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
            $source = Join-Path $root $RelativeLegacyPath
            if (-not (Test-Path -LiteralPath $source -PathType Container)) { continue }
            if ($IsWindows) {
                Assert-NoReparseSegments ([IO.Path]::GetFullPath($legacyLocal))
                Assert-NoReparseSegments ([IO.Path]::GetFullPath($source))
            }
            $preCheckEntry = [IO.Directory]::EnumerateFileSystemEntries($source) | Select-Object -First 1
            if (-not $preCheckEntry) { continue }
            $lockPath = Join-Path $legacyLocal '.run.lock'
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($lockPath)) }
            # Acquire legacy .run.lock (OpenOrCreate) only after confirming a non-empty legacy cache exists,
            # so absent/empty caches never create a lock file while concurrent legacy install-local runs stay blocked.
            $legacyLock = [IO.File]::Open($lockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
            if (-not (Test-Path -LiteralPath $source -PathType Container)) { continue }
            if ($IsWindows) { Assert-NoReparseSegments ([IO.Path]::GetFullPath($source)) }
            $nonEmpty = [IO.Directory]::EnumerateFileSystemEntries($source) | Select-Object -First 1
            if (-not $nonEmpty) { continue }
            $parent = Split-Path -Parent $destination
            [IO.Directory]::CreateDirectory($parent) | Out-Null
            $staging = $destination + '.importing-' + [guid]::NewGuid().ToString('N')
            Copy-LocalCacheTree $source $staging ("legacy $Label")
            if (Test-Path -LiteralPath $destination) { continue }
            Move-LocalDirectoryWithRetry $staging $destination ("legacy $Label")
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
