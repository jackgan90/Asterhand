#requires -Version 7.0
[CmdletBinding()]
param(
    [string]$Go = 'go',
    [Parameter(Mandatory)][string]$OutputDirectory,
    [ValidatePattern('^(development|[0-9a-f]{64})$')][string]$SourceDigest = 'development'
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'build-progress.ps1')
. (Join-Path $PSScriptRoot 'dependency-tools.ps1')
$OutputDirectory = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)
[IO.Directory]::CreateDirectory($OutputDirectory) | Out-Null
$binary = Join-Path $OutputDirectory 'AsterhandManagementHost.exe'
$version = Get-ApplicationVersion $repo
$savedOS = $env:GOOS; $savedArch = $env:GOARCH; $savedCGO = $env:CGO_ENABLED; $savedAMD64 = $env:GOAMD64
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'; $env:GOAMD64 = 'v1'
    $flags = "-s -w -H=windowsgui -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=$SourceDigest"
    Invoke-BuildProcess 'Build AsterhandManagementHost.exe' $Go @(
        '-C',$repo,'build','-trimpath','-ldflags',$flags,'-o',$binary,'./cmd/asterhand-management-host')
    & (Join-Path $PSScriptRoot 'set-executable-icon.ps1') -Executable $binary -Icon (Join-Path $repo 'internal/desktop/assets/application.ico')
    # The icon changes the PE bytes. Hash only the final executable.
    @{
        schema = 1
        version = $version
        source_sha256 = $SourceDigest
        sha256 = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash.ToLowerInvariant()
    } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutputDirectory 'management-host.json') -Encoding utf8NoBOM
} finally {
    $env:GOOS = $savedOS; $env:GOARCH = $savedArch; $env:CGO_ENABLED = $savedCGO; $env:GOAMD64 = $savedAMD64
}
