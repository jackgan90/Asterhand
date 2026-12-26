#requires -Version 7.0
[CmdletBinding()]
param([string]$Go='go', [Parameter(Mandatory)][string]$OutputDirectory, [string]$SourceDigest='development', [switch]$SkipMediaDecoder)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'build-progress.ps1')
. (Join-Path $PSScriptRoot 'dependency-tools.ps1')
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
$OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory)
$version = Get-ApplicationVersion $repo
& node (Join-Path $PSScriptRoot 'verify-frontend-assets.mjs')
if ($LASTEXITCODE -ne 0) { throw 'Frontend vendor assets failed integrity checks.' }
& node (Join-Path $PSScriptRoot 'sync-i18n.mjs') --check
if ($LASTEXITCODE -ne 0) { throw 'Frontend i18n guardrails failed.' }
& $Go -C $repo test -count=1 ./internal/i18n
if ($LASTEXITCODE -ne 0) { throw 'Go i18n guardrails failed.' }
if ($SourceDigest -ne 'development' -and $SourceDigest -notmatch '^[0-9a-f]{64}$') { throw 'Invalid source digest.' }
Invoke-BuildProcess 'Build AsterhandRecorder.exe' (Join-Path $PSHOME 'pwsh.exe') @(
    '-NoProfile','-File',(Join-Path $PSScriptRoot 'build-recorder.ps1'),'-OutputDirectory',$OutputDirectory,'-SourceDigest',$SourceDigest)
$savedOS=$env:GOOS; $savedArch=$env:GOARCH; $savedCGO=$env:CGO_ENABLED
try {
    $env:GOOS='windows'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
    $hostPath = Join-Path $OutputDirectory 'AsterhandInputHost.exe'
    & $Go -C $repo build -trimpath -ldflags "-H=windowsgui -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=$SourceDigest" -o $hostPath ./cmd/asterhand-input-host
    if ($LASTEXITCODE -ne 0) { throw 'Input host build failed.' }
    & (Join-Path $PSScriptRoot 'set-executable-icon.ps1') -Executable $hostPath -Icon (Join-Path $repo 'internal/desktop/assets/application.ico')
    @{schema=1;version=$version;source_sha256=$SourceDigest;sha256=(Get-FileHash -LiteralPath $hostPath).Hash.ToLowerInvariant()} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutputDirectory 'input-host.json') -Encoding utf8NoBOM
    if (-not $SkipMediaDecoder) {
        & (Join-Path $PSScriptRoot 'build-media-decoder.ps1') -Go $Go -OutputDirectory $OutputDirectory -SourceDigest $SourceDigest
    }
} finally {
    $env:GOOS=$savedOS; $env:GOARCH=$savedArch; $env:CGO_ENABLED=$savedCGO
}
