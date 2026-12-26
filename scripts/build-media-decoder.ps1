#requires -Version 7.0
[CmdletBinding()]
param([string]$Go = 'go', [Parameter(Mandatory)][string]$OutputDirectory, [string]$SourceDigest = 'development')
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'dependency-tools.ps1')
if ($SourceDigest -ne 'development' -and $SourceDigest -notmatch '^[0-9a-f]{64}$') { throw 'Invalid source digest.' }
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
$OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory)
$version = Get-ApplicationVersion $repo
$savedOS = $env:GOOS; $savedArch = $env:GOARCH; $savedCGO = $env:CGO_ENABLED; $savedAMD64 = $env:GOAMD64
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'; $env:GOAMD64 = 'v1'
    $decoderPath = Join-Path $OutputDirectory 'AsterhandMediaDecoder.exe'
    & $Go -C $repo build -trimpath -ldflags "-s -w -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=$SourceDigest" -o $decoderPath ./cmd/asterhand-media-decoder
    if ($LASTEXITCODE -ne 0) { throw 'Media decoder build failed.' }
    $iconPath = Join-Path $repo 'internal/desktop/assets/application.ico'
    if (Test-Path -LiteralPath $iconPath -PathType Leaf) {
        & (Join-Path $PSScriptRoot 'set-executable-icon.ps1') -Executable $decoderPath -Icon $iconPath
    }
    @{schema=1; version=$version; source_sha256=$SourceDigest; sha256=(Get-FileHash -LiteralPath $decoderPath).Hash.ToLowerInvariant()} |
        ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutputDirectory 'media-decoder.json') -Encoding utf8NoBOM
} finally {
    $env:GOOS = $savedOS; $env:GOARCH = $savedArch; $env:CGO_ENABLED = $savedCGO; $env:GOAMD64 = $savedAMD64
}
