#requires -Version 7.0
# Pure-PowerShell Go toolchain discovery, schema-2 receipt verification,
# and offline legacy archive import helpers for scripts/local-dev-tool.ps1.

function Test-BootstrapGoVersion([string]$GoExecutable, [version]$MinimumVersion, [string]$ExactVersion = '') {
    $savedToolchain = $env:GOTOOLCHAIN
    try {
        $env:GOTOOLCHAIN = 'local'
        $raw = & $GoExecutable version 2>$null
        if ($LASTEXITCODE -ne 0) { return $false }
        $text = ($raw -join "`n")
        if ($ExactVersion) { return ($text -match ('go' + [regex]::Escape($ExactVersion) + '\s')) }
        if ($text -notmatch 'go(\d+\.\d+(?:\.\d+)?)') { return $false }
        $parsedText = $Matches[1]
        if (($parsedText -split '\.').Count -eq 2) { $parsedText += '.0' }
        $actual = [version]$parsedText
        if ($null -ne $MinimumVersion) { return ($actual -ge $MinimumVersion) }
        return $true
    } catch { return $false }
    finally { $env:GOTOOLCHAIN = $savedToolchain }
}

function Get-BootstrapGoConstraints([string]$RepositoryRoot) {
    $minVersion = $null
    $goModPath = Join-Path $RepositoryRoot 'go.mod'
    if (Test-Path -LiteralPath $goModPath -PathType Leaf) {
        $goMod = Get-Content -LiteralPath $goModPath -Raw
        if ($goMod -match '(?m)^go\s+(\d+\.\d+(?:\.\d+)?)') {
            $v = $Matches[1]
            if (($v -split '\.').Count -eq 2) { $v += '.0' }
            $minVersion = [version]$v
        }
    }
    $catalog = $null
    $catalogPath = Join-Path $RepositoryRoot 'packaging/dependencies.json'
    if (Test-Path -LiteralPath $catalogPath -PathType Leaf) {
        try {
            $doc = Get-Content -LiteralPath $catalogPath -Raw | ConvertFrom-Json
            if ($doc.PSObject.Properties['go'] -and $doc.go.version) {
                $catalog = @{
                    version = [string]$doc.go.version
                    sha256  = if ($doc.go.PSObject.Properties['windows_amd64_sha256']) { ([string]$doc.go.windows_amd64_sha256).ToLowerInvariant() } else { '' }
                }
            }
        } catch { }
    }
    return @{ min_version = $minVersion; catalog = $catalog }
}

function Get-BootstrapGoCriticalFiles([string]$GoRoot) {
    $files = [Collections.Generic.List[IO.FileInfo]]::new()
    foreach ($rel in @('VERSION', 'go.env')) {
        $p = Join-Path $GoRoot $rel
        if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { continue }
        $item = Get-Item -LiteralPath $p -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected reparse point in Go toolchain: $p" }
        $files.Add($item)
    }
    foreach ($sub in @('bin', 'pkg/tool')) {
        $dir = Join-Path $GoRoot $sub
        if (-not (Test-Path -LiteralPath $dir -PathType Container)) { continue }
        $dirItem = Get-Item -LiteralPath $dir -Force
        if ($dirItem.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected reparse point in Go toolchain: $dir" }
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

function Write-BootstrapGoReceipt([string]$ToolchainDir, $Catalog) {
    $goRoot = Join-Path $ToolchainDir 'toolchain/go'
    $critical = @(Get-BootstrapGoCriticalFiles $goRoot | ForEach-Object {
        @{
            path   = [IO.Path]::GetRelativePath($ToolchainDir, $_.FullName).Replace('\', '/')
            size   = $_.Length
            sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        }
    })
    if ($critical.Count -eq 0) { throw 'Go toolchain contains no verifiable critical files.' }
    $receipt = @{
        schema         = 2
        version        = [string]$Catalog.version
        archive_sha256 = ([string]$Catalog.sha256).ToLowerInvariant()
        files          = $critical
    }
    $receiptPath = Join-Path $ToolchainDir 'toolchain-receipt.json'
    $tmp = $receiptPath + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        [IO.File]::WriteAllText($tmp, (($receipt | ConvertTo-Json -Depth 8) + "`n"), [Text.UTF8Encoding]::new($false))
        [IO.File]::Move($tmp, $receiptPath, $true)
    } finally { if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force } }
}

function Test-BootstrapCachedGoToolchain([string]$CacheRoot, $Catalog, [version]$MinVersion) {
    if (-not $Catalog -or -not $Catalog.version -or -not $Catalog.sha256) { return $null }
    $dir = Join-Path $CacheRoot ('toolchains/go/' + $Catalog.version)
    $receiptPath = Join-Path $dir 'toolchain-receipt.json'
    $goRoot = Join-Path $dir 'toolchain/go'
    $exePath = Join-Path $goRoot $(if ($IsWindows) { 'bin/go.exe' } else { 'bin/go' })
    try {
        Assert-AsterhandDevToolNoReparse $dir
        if (-not (Test-Path -LiteralPath $dir -PathType Container)) { return $null }
        if (-not (Test-Path -LiteralPath $receiptPath -PathType Leaf) -or -not (Test-Path -LiteralPath $exePath -PathType Leaf)) { return $null }
        Assert-AsterhandDevToolNoReparse $receiptPath
        Assert-AsterhandDevToolNoReparse $exePath
        $receipt = (([IO.File]::ReadAllText($receiptPath, [Text.UTF8Encoding]::new($false))).TrimStart([char]0xFEFF)) | ConvertFrom-Json
        if ($receipt.schema -ne 2 -or $receipt.version -ne $Catalog.version -or
            ([string]$receipt.archive_sha256).ToLowerInvariant() -ne $Catalog.sha256.ToLowerInvariant()) { return $null }
        $receiptFiles = @($receipt.files)
        if ($receiptFiles.Count -eq 0) { return $null }
        $actualFiles = @(Get-BootstrapGoCriticalFiles $goRoot)
        if ($actualFiles.Count -ne $receiptFiles.Count) { return $null }
        $actualMap = @{}
        foreach ($f in $actualFiles) {
            $rel = [IO.Path]::GetRelativePath($dir, $f.FullName).Replace('\', '/')
            $actualMap[$rel.ToLowerInvariant()] = $f
        }
        foreach ($req in @('toolchain/go/bin/go.exe', 'toolchain/go/bin/gofmt.exe', 'toolchain/go/pkg/tool/windows_amd64/compile.exe', 'toolchain/go/pkg/tool/windows_amd64/link.exe', 'toolchain/go/pkg/tool/windows_amd64/asm.exe')) {
            if ($IsWindows -and -not $actualMap.ContainsKey($req)) { return $null }
        }
        $seen = @{}
        foreach ($rf in $receiptFiles) {
            $relKey = ([string]$rf.path).ToLowerInvariant()
            if (-not $relKey -or $seen.ContainsKey($relKey) -or -not $actualMap.ContainsKey($relKey)) { return $null }
            $seen[$relKey] = $true
            $fi = $actualMap[$relKey]
            if ($fi.Length -ne [long]$rf.size) { return $null }
            $actualHash = (Get-FileHash -LiteralPath $fi.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actualHash -ne ([string]$rf.sha256).ToLowerInvariant()) { return $null }
        }
        if (-not (Test-BootstrapGoVersion $exePath $MinVersion $Catalog.version)) { return $null }
        return $exePath
    } catch { return $null }
}

function Resolve-BootstrapLegacyRepoRoots([string]$RepositoryRoot) {
    $roots = [Collections.Generic.List[string]]::new()
    $cmp = if ($IsWindows) { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    $seen = [Collections.Generic.HashSet[string]]::new($(if ($IsWindows) { [StringComparer]::OrdinalIgnoreCase } else { [StringComparer]::Ordinal }))
    $primary = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($RepositoryRoot))
    if ($seen.Add($primary)) { $roots.Add($primary) }
    $git = Get-Command git -ErrorAction SilentlyContinue
    if (-not $git) { return @($roots) }
    try {
        $commonLines = @(& $git.Source -C $primary rev-parse --git-common-dir 2>$null)
        if ($LASTEXITCODE -ne 0 -or $commonLines.Count -eq 0 -or -not $commonLines[0]) { return @($roots) }
        $rawCommon = ([string]$commonLines[0]).Trim()
        $commonFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($(if ([IO.Path]::IsPathRooted($rawCommon)) { $rawCommon } else { Join-Path $primary $rawCommon })))
        $tryAdd = {
            param([string]$Candidate)
            if (-not $Candidate) { return $false }
            $candFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($Candidate))
            if ($candFull.Equals($commonFull, $cmp) -or -not (Test-Path -LiteralPath $candFull -PathType Container) -or -not (Test-Path -LiteralPath (Join-Path $candFull '.git'))) { return $false }
            try { Assert-AsterhandDevToolNoReparse $candFull } catch { return $false }
            $cLines = @(& $git.Source -C $candFull rev-parse --git-common-dir 2>$null)
            if ($LASTEXITCODE -ne 0 -or $cLines.Count -eq 0) { return $false }
            $cRaw = ([string]$cLines[0]).Trim()
            $cFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($(if ([IO.Path]::IsPathRooted($cRaw)) { $cRaw } else { Join-Path $candFull $cRaw })))
            if (-not $cFull.Equals($commonFull, $cmp)) { return $false }
            if ($seen.Add($candFull)) { $roots.Add($candFull) }
            return $true
        }
        $coreLines = @(& $git.Source -C $primary config --get core.worktree 2>$null)
        if ($LASTEXITCODE -eq 0 -and $coreLines.Count -gt 0 -and $coreLines[0]) {
            $wtVal = ([string]$coreLines[0]).Trim()
            $wtPath = if ([IO.Path]::IsPathRooted($wtVal)) { $wtVal } else { Join-Path $commonFull $wtVal }
            if (& $tryAdd $wtPath) { return @($roots) }
        }
        $wtLines = @(& $git.Source -C $primary worktree list --porcelain 2>$null)
        if ($LASTEXITCODE -eq 0 -and $wtLines.Count -gt 0) {
            $firstPath = ''; $firstBare = $false
            foreach ($line in ($wtLines + @(''))) {
                if ($line -match '^worktree (.+)$') { $firstPath = $Matches[1].Trim(); $firstBare = $false }
                elseif ($line -eq 'bare') { $firstBare = $true }
                elseif ($line -eq '') { if ($firstPath -and -not $firstBare) { $null = & $tryAdd $firstPath }; break }
            }
        }
    } catch { }
    return @($roots)
}

function Copy-AndHashBootstrapZip([string]$SourceZip, [string]$DestZip, [string]$ExpectedSha256) {
    $inStream = [IO.File]::Open($SourceZip, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $outStream = [IO.File]::Open($DestZip, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
        $hasher = [Security.Cryptography.IncrementalHash]::CreateHash([Security.Cryptography.HashAlgorithmName]::SHA256)
        try {
            $buf = New-Object byte[] 65536
            while (($n = $inStream.Read($buf, 0, $buf.Length)) -gt 0) {
                $hasher.AppendData($buf, 0, $n)
                $outStream.Write($buf, 0, $n)
            }
            $outStream.Flush()
            $actual = [Convert]::ToHexString($hasher.GetHashAndReset()).ToLowerInvariant()
            return ($actual -eq $ExpectedSha256.ToLowerInvariant())
        } finally { $hasher.Dispose(); $outStream.Dispose() }
    } finally { $inStream.Dispose() }
}

function Expand-BootstrapSafeZip([string]$ArchivePath, [string]$Destination) {
    $destFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($Destination))
    $zip = [IO.Compression.ZipFile]::OpenRead($ArchivePath)
    try {
        foreach ($entry in $zip.Entries) {
            if ($entry.FullName.Contains(':') -or [IO.Path]::IsPathRooted($entry.FullName)) { throw 'Unsafe path in Go archive.' }
            $target = [IO.Path]::GetFullPath((Join-Path $destFull $entry.FullName))
            if (-not (Test-BootstrapPathInside $target $destFull)) { throw "Archive entry escapes destination: $($entry.FullName)" }
            if ($entry.FullName.EndsWith('/')) { [IO.Directory]::CreateDirectory($target) | Out-Null; continue }
            [IO.Directory]::CreateDirectory((Split-Path -Parent $target)) | Out-Null
            $src = $entry.Open()
            try {
                $dst = [IO.File]::Open($target, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
                try { $src.CopyTo($dst) } finally { $dst.Dispose() }
            } finally { $src.Dispose() }
        }
    } finally { $zip.Dispose() }
}

function Import-BootstrapLegacyGoArchive([string]$StagingParent, $Catalog, [version]$MinVersion, [string[]]$LegacyRoots) {
    if (-not $Catalog -or -not $Catalog.version -or -not $Catalog.sha256) { return $null }
    $candidates = [Collections.Generic.List[string]]::new()
    $seen = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($root in $LegacyRoots) {
        $legacyLocal = Join-Path $root 'out/local-install'
        if (-not (Test-Path -LiteralPath $legacyLocal -PathType Container)) { continue }
        try { Assert-AsterhandDevToolNoReparse $legacyLocal } catch { continue }
        foreach ($dir in Get-ChildItem -LiteralPath $legacyLocal -Directory -Filter 'go-*' -ErrorAction SilentlyContinue) {
            if ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint) { continue }
            $z = Join-Path $dir.FullName 'go.zip'
            if ((Test-Path -LiteralPath $z -PathType Leaf) -and $seen.Add($z)) { $candidates.Add($z) }
        }
    }
    foreach ($zipPath in $candidates) {
        $staging = Join-Path $StagingParent ('.bootstrap-legacy-' + $Catalog.version + '-' + [guid]::NewGuid().ToString('N'))
        try {
            Assert-AsterhandDevToolNoReparse $zipPath
            [IO.Directory]::CreateDirectory($staging) | Out-Null
            $stagedZip = Join-Path $staging 'go.zip'
            if (-not (Copy-AndHashBootstrapZip $zipPath $stagedZip $Catalog.sha256)) {
                Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue
                continue
            }
            Expand-BootstrapSafeZip $stagedZip (Join-Path $staging 'toolchain')
            Remove-Item -LiteralPath $stagedZip -Force
            $stagedExe = Join-Path $staging 'toolchain/go/bin/go.exe'
            if (-not (Test-Path -LiteralPath $stagedExe -PathType Leaf) -or -not (Test-BootstrapGoVersion $stagedExe $MinVersion $Catalog.version)) {
                throw 'Legacy Go archive failed version verification.'
            }
            Write-BootstrapGoReceipt $staging $Catalog
            Write-Host "Imported verified Go $($Catalog.version) archive for bootstrap from '$zipPath'; old out/local-install was preserved."
            return @{ executable = $stagedExe; staged_dir = $staging; catalog = $Catalog; source_kind = 'legacy'; source_zip = $zipPath }
        } catch {
            if (Test-Path -LiteralPath $staging) { try { Remove-Item -LiteralPath $staging -Recurse -Force } catch { } }
        }
    }
    return $null
}

function Remove-BootstrapTempDirectory([string]$Directory) {
    if (-not $Directory -or -not (Test-Path -LiteralPath $Directory)) { return }
    try {
        $pending = [Collections.Generic.Stack[string]]::new()
        $pending.Push($Directory)
        while ($pending.Count) {
            $cur = $pending.Pop()
            $item = Get-Item -LiteralPath $cur -Force -ErrorAction SilentlyContinue
            if ($null -eq $item -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { continue }
            if ($item.Attributes -band [IO.FileAttributes]::ReadOnly) {
                $item.Attributes = $item.Attributes -band (-bnot [IO.FileAttributes]::ReadOnly)
            }
            if ($item.PSIsContainer) {
                foreach ($child in Get-ChildItem -LiteralPath $cur -Force -ErrorAction SilentlyContinue) {
                    $pending.Push($child.FullName)
                }
            }
        }
        Remove-Item -LiteralPath $Directory -Recurse -Force -ErrorAction SilentlyContinue
    } catch { }
}

function Copy-BootstrapSafeTree([string]$Source, [string]$Destination) {
    Assert-AsterhandDevToolNoReparse $Source
    $srcItem = Get-Item -LiteralPath $Source -Force
    if ($srcItem.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw "Bootstrap copy source is a reparse point: $Source"
    }
    if (-not $srcItem.PSIsContainer) {
        [IO.Directory]::CreateDirectory((Split-Path -Parent $Destination)) | Out-Null
        [IO.File]::Copy($srcItem.FullName, $Destination, $true)
        return
    }
    $pending = [Collections.Generic.Stack[string]]::new()
    $pending.Push($srcItem.FullName)
    while ($pending.Count) {
        $dir = $pending.Pop()
        $rel = [IO.Path]::GetRelativePath($srcItem.FullName, $dir)
        $targetDir = if ($rel -eq '.') { $Destination } else { Join-Path $Destination $rel }
        [IO.Directory]::CreateDirectory($targetDir) | Out-Null
        foreach ($entry in [IO.DirectoryInfo]::new($dir).EnumerateFileSystemInfos()) {
            if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) {
                throw "Bootstrap copy source contains a reparse point: $($entry.FullName)"
            }
            if ($entry -is [IO.DirectoryInfo]) { $pending.Push($entry.FullName) }
            else { [IO.File]::Copy($entry.FullName, (Join-Path $targetDir $entry.Name), $true) }
        }
    }
}

function Open-BootstrapLegacyLocks([string]$LegacyRoot) {
    $handles = [Collections.Generic.List[IO.FileStream]]::new()
    try {
        foreach ($relLock in @('out/local-install/.run.lock', 'out/.run.lock', 'out/cache/.run.lock')) {
            $lockPath = Join-Path $LegacyRoot $relLock
            if (-not (Test-Path -LiteralPath $lockPath -PathType Leaf)) { continue }
            Assert-AsterhandDevToolNoReparse $lockPath
            $fs = [IO.File]::Open($lockPath, [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
            $handles.Add($fs)
        }
        return ,$handles
    } catch {
        foreach ($h in $handles) { try { $h.Dispose() } catch { } }
        return $null
    }
}

function Copy-BootstrapMinimalModCache([string]$SourceModCache, [string]$DestModCache) {
    Assert-AsterhandDevToolNoReparse $SourceModCache
    if (-not (Test-Path -LiteralPath $SourceModCache -PathType Container)) { return $false }
    $copiedAny = $false
    $dlSrc = Join-Path $SourceModCache 'cache/download/golang.org/x/sys'
    if (Test-Path -LiteralPath $dlSrc -PathType Container) {
        Copy-BootstrapSafeTree $dlSrc (Join-Path $DestModCache 'cache/download/golang.org/x/sys')
        $copiedAny = $true
    }
    $pkgParent = Join-Path $SourceModCache 'golang.org/x'
    if (Test-Path -LiteralPath $pkgParent -PathType Container) {
        Assert-AsterhandDevToolNoReparse $pkgParent
        foreach ($dir in Get-ChildItem -LiteralPath $pkgParent -Directory -Filter 'sys@*' -Force -ErrorAction SilentlyContinue) {
            if ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint) {
                throw "Module cache contains a reparse point: $($dir.FullName)"
            }
            Copy-BootstrapSafeTree $dir.FullName (Join-Path $DestModCache ('golang.org/x/' + $dir.Name))
            $copiedAny = $true
        }
    }
    return $copiedAny
}

function Copy-BootstrapModCacheCandidate([string]$CandidateDir, [string[]]$LegacyRoots, [string]$TempModCache) {
    if (-not $CandidateDir -or -not (Test-Path -LiteralPath $CandidateDir -PathType Container)) { return $false }
    $candFull = Trim-BootstrapPathEnd ([IO.Path]::GetFullPath($CandidateDir))
    $candPhys = Resolve-BootstrapPhysicalPath $candFull
    $legacyLockRoot = ''
    foreach ($root in $LegacyRoots) {
        $outDir = Join-Path $root 'out'
        $outPhys = Resolve-BootstrapPhysicalPath $outDir
        if ((Test-BootstrapPathInside $candFull $outDir) -or (Test-BootstrapPathInside $candPhys $outPhys)) {
            $legacyLockRoot = $root
            break
        }
    }
    $locks = $null
    if ($legacyLockRoot) {
        $locks = Open-BootstrapLegacyLocks $legacyLockRoot
        if ($null -eq $locks) { return $false }
    }
    try {
        return (Copy-BootstrapMinimalModCache $candFull $TempModCache)
    } catch {
        return $false
    } finally {
        if ($null -ne $locks) { foreach ($h in $locks) { try { $h.Dispose() } catch { } } }
    }
}

function Seed-BootstrapTempModCache([string]$CacheRoot, [string]$RepositoryRoot, [bool]$AllowLegacy, [string]$TempModCache, [string]$ExternalGoModCache = '') {
    $legacyRoots = @(Resolve-BootstrapLegacyRepoRoots $RepositoryRoot)
    if ($ExternalGoModCache -and (Copy-BootstrapModCacheCandidate $ExternalGoModCache $legacyRoots $TempModCache)) { return $true }
    if ($CacheRoot -and (Copy-BootstrapModCacheCandidate (Join-Path $CacheRoot 'go-modules') $legacyRoots $TempModCache)) { return $true }
    if (-not $AllowLegacy) { return $false }
    foreach ($root in $legacyRoots) {
        if (Copy-BootstrapModCacheCandidate (Join-Path $root 'out/cache/go-modules') $legacyRoots $TempModCache) { return $true }
    }
    return $false
}

function Find-BootstrapLocalGo {
    param(
        [Parameter(Mandatory)][string]$RepositoryRoot,
        [Parameter(Mandatory)][string]$CacheRoot,
        [string]$ExplicitGo = '',
        [switch]$RequirePinnedGo
    )
    $constraints = Get-BootstrapGoConstraints $RepositoryRoot
    $minVer = $constraints.min_version
    $catalog = $constraints.catalog
    $pinnedVer = if ($catalog) { $catalog.version } else { '' }

    if ($ExplicitGo -and -not $ExplicitGo.EndsWith('.ps1', [StringComparison]::OrdinalIgnoreCase)) {
        $cmd = Get-Command $ExplicitGo -ErrorAction Stop
        $exact = if ($RequirePinnedGo -and $pinnedVer) { $pinnedVer } else { '' }
        if (Test-BootstrapGoVersion $cmd.Source $minVer $exact) {
            return @{ executable = $cmd.Source; staged_dir = ''; catalog = $catalog; source_kind = 'explicit' }
        }
        if ($RequirePinnedGo) { throw 'Explicit Go compiler version mismatch.' }
    }

    $sysGo = Get-Command go -ErrorAction SilentlyContinue
    if ($sysGo -and (Test-BootstrapGoVersion $sysGo.Source $minVer)) {
        return @{ executable = $sysGo.Source; staged_dir = ''; catalog = $catalog; source_kind = 'system' }
    }

    if ($catalog) {
        $verifiedCached = Test-BootstrapCachedGoToolchain $CacheRoot $catalog $minVer
        if ($verifiedCached) {
            return @{ executable = $verifiedCached; staged_dir = ''; catalog = $catalog; source_kind = 'cached' }
        }
    }
    return $null
}

function Resolve-AsterhandDevToolGo {
    param(
        [Parameter(Mandatory)][string]$RepositoryRoot,
        [Parameter(Mandatory)][string]$CacheRoot,
        [string]$ExplicitGo = '',
        [switch]$RequirePinnedGo,
        [switch]$AllowLegacyImport,
        [string]$StagingParent = ''
    )
    $local = Find-BootstrapLocalGo -RepositoryRoot $RepositoryRoot -CacheRoot $CacheRoot -ExplicitGo $ExplicitGo -RequirePinnedGo:$RequirePinnedGo
    if ($null -ne $local) { return $local }

    $constraints = Get-BootstrapGoConstraints $RepositoryRoot
    $minVer = $constraints.min_version
    $catalog = $constraints.catalog
    $pinnedVer = if ($catalog) { $catalog.version } else { '' }
    $parentDir = if ($StagingParent) { $StagingParent } else { Join-Path $CacheRoot 'toolchains/go' }
    Assert-AsterhandDevToolNoReparse $parentDir
    [IO.Directory]::CreateDirectory($parentDir) | Out-Null

    $sharedToolchainDir = if ($pinnedVer) { Join-Path $CacheRoot ('toolchains/go/' + $pinnedVer) } else { '' }
    # Legacy go.zip import runs only when the versioned target directory does not exist;
    # existing damaged toolchains recover via official verified prepare-local-go.ps1.
    if ($AllowLegacyImport -and $IsWindows -and $catalog -and $sharedToolchainDir -and -not (Test-Path -LiteralPath $sharedToolchainDir)) {
        $legacyRoots = Resolve-BootstrapLegacyRepoRoots $RepositoryRoot
        $imported = Import-BootstrapLegacyGoArchive $parentDir $catalog $minVer $legacyRoots
        if ($null -ne $imported) { return $imported }
    }

    $prepareScript = Join-Path $RepositoryRoot 'scripts/prepare-local-go.ps1'
    if (-not $IsWindows -or -not $pinnedVer -or -not (Test-Path -LiteralPath $prepareScript -PathType Leaf)) {
        throw 'No compatible Go compiler was found to build asterhand-dev. Install Go or pass -Go.'
    }
    $staging = Join-Path $parentDir ('.bootstrap-' + $pinnedVer + '-' + [guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($staging) | Out-Null
    try {
        if (Get-Command Invoke-BuildProcess -ErrorAction SilentlyContinue) {
            Invoke-BuildProcess 'Prepare pinned Go compiler' (Join-Path $PSHOME 'pwsh.exe') @('-NoProfile', '-File', $prepareScript, '-Workspace', $staging)
        } else {
            $prepOut = & (Join-Path $PSHOME 'pwsh.exe') -NoProfile -File $prepareScript -Workspace $staging 2>&1
            if ($LASTEXITCODE -ne 0) {
                $detail = (($prepOut | ForEach-Object { [string]$_ }) -join "`n").Trim()
                throw "prepare-local-go.ps1 exited with code ${LASTEXITCODE}: $detail"
            }
        }
        $stagedExe = Join-Path $staging 'toolchain/go/bin/go.exe'
        if (-not (Test-Path -LiteralPath $stagedExe -PathType Leaf) -or -not (Test-BootstrapGoVersion $stagedExe $minVer $pinnedVer)) {
            throw 'Cold-start Go toolchain failed version verification.'
        }
        Write-BootstrapGoReceipt $staging $catalog
        return @{ executable = $stagedExe; staged_dir = $staging; catalog = $catalog; source_kind = 'downloaded' }
    } catch {
        if (Test-Path -LiteralPath $staging) { try { Remove-Item -LiteralPath $staging -Recurse -Force } catch { } }
        throw
    }
}

function Publish-BootstrapGoToolchain([string]$CacheRoot, [string]$StagedDir, $Catalog) {
    if (-not $StagedDir -or -not $Catalog -or -not $Catalog.version -or -not (Test-Path -LiteralPath $StagedDir -PathType Container)) { return }
    $toolchainParent = Join-Path $CacheRoot 'toolchains/go'
    $targetDir = Join-Path $toolchainParent $Catalog.version
    Assert-AsterhandDevToolNoReparse $toolchainParent
    [IO.Directory]::CreateDirectory($toolchainParent) | Out-Null
    try {
        if (Test-Path -LiteralPath $targetDir) {
            $verified = Test-BootstrapCachedGoToolchain $CacheRoot $Catalog $null
            if ($verified) { return }
            Assert-AsterhandDevToolNoReparse $targetDir
            Remove-Item -LiteralPath $targetDir -Recurse -Force
        }
        [IO.Directory]::Move($StagedDir, $targetDir)
    } catch { }
}
