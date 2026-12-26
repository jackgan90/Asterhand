#requires -Version 7.0
. (Join-Path $PSScriptRoot 'local-dev-tool.ps1')
. (Join-Path $PSScriptRoot 'local-cache-fs.ps1')
. (Join-Path $PSScriptRoot 'local-go-toolchain-cache.ps1')

function New-LocalApplicationReceipt([string]$Directory, [string]$Source, [string]$DependencyKey) {
    $null = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'app-receipt',
        '--dir', $Directory,
        '--source', $Source,
        '--dep-key', $DependencyKey
    )
}

function Publish-LocalApplicationDirectory([string]$Source, [string]$Destination) {
    Move-LocalDirectoryWithRetry $Source $Destination 'application cache'
}

function Test-LocalApplicationKey([string]$Key) {
    return ($Key -match '^[a-fA-F0-9]{64}(?:[a-fA-F0-9]{64})?-[a-fA-F0-9]{64}$')
}

function Get-ManagedLocalApplicationDir([string]$Workspace, [string]$Key) {
    if (-not (Test-LocalApplicationKey $Key)) { throw "Invalid local application cache key: $Key" }
    return (Assert-LocalCacheSubpath $Workspace ('applications/' + $Key) 'Directory')
}

function Read-LocalApplicationIndex([string]$Workspace) {
    $res = Invoke-AsterhandDevTool -Arguments @('cache', 'app-index', '--workspace', $Workspace) -AsHashtable
    $entries = if ($res -and $res.ContainsKey('entries') -and $null -ne $res['entries']) { $res['entries'] } else { @{} }
    $seq = if ($res -and $res.ContainsKey('seq')) { [long]$res['seq'] } else { [long]0 }
    return @{ entries = $entries; seq = $seq }
}

function Write-LocalApplicationIndex([string]$Workspace, [hashtable]$Entries, [long]$Seq) {
    $indexPath = Assert-LocalCacheSubpath $Workspace 'applications-index.json' 'File'
    Write-LocalRecord @{ schema = 2; seq = $Seq; entries = $Entries } $indexPath
}

function Find-LocalApplication([string]$Workspace, [string]$Source, [string]$DependencyKey) {
    $res = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'app-find',
        '--workspace', $Workspace,
        '--source', $Source,
        '--dep-key', $DependencyKey
    )
    if ($res.PSObject.Properties['rejected_reason'] -and $res.rejected_reason) {
        Write-Host "Application cache rejected; rebuilding: $($res.rejected_reason)"
    }
    if ($res.found) { return [string]$res.directory }
    return $null
}

function Save-LocalApplication([string]$Workspace, [string]$Directory, [int]$MaxEntries = 5) {
    $res = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'app-save',
        '--workspace', $Workspace,
        '--dir', $Directory,
        '--max-entries', ([string]$MaxEntries)
    )
    foreach ($warning in @($res.warnings)) {
        if ($warning) { Write-Host $warning }
    }
}
