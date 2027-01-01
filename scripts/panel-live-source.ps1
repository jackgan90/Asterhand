#requires -Version 7.0
[CmdletBinding()]
param(
    [ValidateSet('Set','Disable','Status')][string]$Action = 'Set',
    [string]$WebDir,
    [string]$Worktree,
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\Asterhand')
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if ($PSBoundParameters.ContainsKey('WebDir') -and $PSBoundParameters.ContainsKey('Worktree')) {
    throw 'WebDir and Worktree cannot be combined.'
}

function Assert-PanelWebDirectory([string]$Path) {
    if (-not [IO.Path]::IsPathFullyQualified($Path) -or -not (Test-Path -LiteralPath $Path -PathType Container)) {
        throw "Expected an absolute, existing web directory: $Path"
    }
    if ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw "The web directory cannot be a reparse point: $Path"
    }
}

function Assert-PanelEntryFiles([string]$Path) {
    foreach ($file in 'desktop-panel.html','desktop-panel-mcp-entry.mjs','desktop-panel-codex-entry.mjs') {
        if (-not (Test-Path -LiteralPath (Join-Path $Path panel $file) -PathType Leaf)) {
            throw "Missing $file in $Path/panel"
        }
    }
}

function Get-PanelSourceStatus([string]$Path, [string]$InstallType, [string]$Data) {
    $status = [ordered]@{
        installation = $InstallType
        data = $Data
        config = $Path
        validity = 'missing'
        web_dir = ''
        mode = 'embedded'
    }
    if ($Path -and (Test-Path -LiteralPath $Path)) {
        try {
            if ((Get-Item -LiteralPath $Path -Force).Length -gt 4096) { throw 'Source exceeds 4 KiB.' }
            $text = [Text.UTF8Encoding]::new($false, $true).GetString([IO.File]::ReadAllBytes($Path))
            if ($text.StartsWith([string][char]0xfeff, [StringComparison]::Ordinal)) { $text = $text.Substring(1) }
            $json = [Text.Json.JsonDocument]::Parse($text)
            try {
                if ($json.RootElement.GetProperty('schema').GetInt32() -ne 1) { throw 'Invalid schema.' }
                $status.web_dir = $json.RootElement.GetProperty('web_dir').GetString()
            } finally { $json.Dispose() }
            Assert-PanelWebDirectory $status.web_dir
            # A selected directory with a missing entry yields a live diagnostic page.
            if ($InstallType -eq 'local-fast') { $status.mode = 'live' }
            Assert-PanelEntryFiles $status.web_dir
            $status.validity = 'valid'
        } catch { $status.validity = 'invalid' }
    }
    [pscustomobject]$status
}

$recordPath = Join-Path $InstallDir 'installation.json'
if (-not (Test-Path -LiteralPath $recordPath -PathType Leaf)) {
    if ($Action -eq 'Status') { Get-PanelSourceStatus '' 'missing' ''; return }
    throw "Missing installation record: $recordPath"
}
$record = Get-Content -LiteralPath $recordPath -Raw -Encoding utf8 | ConvertFrom-Json
if ($record.schema -ne 1 -or -not [IO.Path]::IsPathFullyQualified([string]$record.data)) {
    throw "Invalid installation record: $recordPath"
}
$fields = $record.PSObject.Properties
$localFast = $fields['local_build_sha256'] -and $record.local_build_sha256 -is [string] -and
    $record.local_build_sha256.Length -gt 0 -and -not ($fields['package_sha256'] -and $record.package_sha256)
$installType = if ($localFast) { 'local-fast' } else { 'package' }
$sourcePath = Join-Path $record.data 'dev-panel-source.json'

if ($Action -eq 'Status') {
    Get-PanelSourceStatus $sourcePath $installType $record.data
    return
}
if ($Action -eq 'Disable') {
    if (Test-Path -LiteralPath $sourcePath) { [IO.File]::Delete($sourcePath) }
    Write-Host 'Desktop panel uses embedded HTML.'
    return
}
if (-not $localFast) { throw 'Set requires a local Fast installation.' }
if (-not (Test-Path -LiteralPath (Join-Path $record.data 'config.json') -PathType Leaf)) {
    throw 'Start the node once to initialize config.json before enabling live panel HTML.'
}
if (-not $PSBoundParameters.ContainsKey('WebDir')) {
    if (-not $PSBoundParameters.ContainsKey('Worktree')) { $Worktree = Split-Path -Parent $PSScriptRoot }
    $WebDir = Join-Path $Worktree 'web'
}
$provider = $null
$drive = $null
$boundDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($WebDir, [ref]$provider, [ref]$drive)
if ($provider.Name -ne 'FileSystem') { throw 'WebDir must use the FileSystem provider.' }
Assert-PanelWebDirectory $boundDir
Assert-PanelEntryFiles $boundDir
$content = @{schema=1;web_dir=$boundDir} | ConvertTo-Json -Compress
$utf8 = [Text.UTF8Encoding]::new($false)
if ($utf8.GetByteCount($content) -gt 4096) { throw 'Source exceeds 4 KiB.' }
$temp = "$sourcePath.$([guid]::NewGuid().ToString('N')).tmp"
try {
    [IO.File]::WriteAllText($temp, $content, $utf8)
    [IO.File]::Move($temp, $sourcePath, $true)
} finally {
    [IO.File]::Delete($temp)
}
Write-Host "Desktop panel live web_dir: $boundDir"
Write-Host "Reopen the panel tab to reload. Disable with scripts/panel-live-source.ps1 -Action Disable -InstallDir '$InstallDir'."
