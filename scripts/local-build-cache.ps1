#requires -Version 7.0
. (Join-Path $PSScriptRoot 'local-cache-fs.ps1')
. (Join-Path $PSScriptRoot 'local-go-toolchain-cache.ps1')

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
