#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$OutputDirectory,
    [ValidatePattern('^(development|[0-9a-f]{64})$')][string]$SourceDigest='development'
)
$ErrorActionPreference = 'Stop'
if (-not $IsWindows) { throw 'Recording builds require a Windows x64 builder.' }
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'release-prepare.ps1')
$version = Get-ReleaseVersion $repo
$output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)

# Invoked by the application builders in a child pwsh. Never leak the VS environment into Go or npm.
$vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio/Installer/vswhere.exe'
if (-not (Test-Path -LiteralPath $vswhere -PathType Leaf)) {
    throw 'Install Visual Studio Build Tools with Desktop development with C++ (MSVC x64 and Windows SDK 10.0.26100 or newer).'
}
$vs = & $vswhere -latest -products * -version '[17.1,)' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
if ($LASTEXITCODE -ne 0 -or -not $vs) { throw 'Visual Studio 2022 or newer with the MSVC x64 toolkit is required.' }
& (Join-Path $vs 'Common7/Tools/Launch-VsDevShell.ps1') -Arch amd64 -HostArch amd64 -SkipAutomaticLocation | Out-Null
if ($env:VSCMD_ARG_TGT_ARCH -ne 'x64' -or -not $env:WindowsSDKVersion -or
    [version]$env:WindowsSDKVersion.TrimEnd('\') -lt [version]'10.0.26100.0') {
    throw 'Recording requires MSVC x64 and Windows SDK 10.0.26100 or newer with C++/WinRT.'
}
$compiler = Join-Path $env:VCToolsInstallDir 'bin/Hostx64/x64/cl.exe'
Write-Host "Recording engine: MSVC $((Get-Item -LiteralPath $compiler).VersionInfo.FileVersion), SDK $($env:WindowsSDKVersion.TrimEnd('\'))."
$env:CL = $env:_CL_ = $env:LINK = $env:_LINK_ = $null
$stage = Join-Path $output ('.recording-' + [guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($stage)
$binary = 'AsterhandRecorder.exe'
$manifest = 'recorder.json'
$exe = Join-Path $stage $binary
$record = Join-Path $stage $manifest
$object = Join-Path $stage 'main.obj'
try {
    $libs = 'WindowsApp.lib','User32.lib','Gdi32.lib','Ole32.lib','Dwmapi.lib','D3D11.lib','DXGI.lib',
        'D3DCompiler.lib','Mfplat.lib','Mfreadwrite.lib','Mfuuid.lib','Mf.lib','Winmm.lib','Psapi.lib'
    & $compiler /nologo /std:c++20 /utf-8 /EHsc /W4 /permissive- /O2 /MT "/Fo$object" "/Fe$exe" `
        (Join-Path $repo 'native/recording/main.cpp') /link /INCREMENTAL:NO /SUBSYSTEM:CONSOLE @libs
    if ($LASTEXITCODE -ne 0) { throw 'Recording engine build failed.' }
    & (Join-Path $PSScriptRoot 'set-executable-icon.ps1') -Executable $exe -Icon (Join-Path $repo 'internal/desktop/assets/application.ico')
    @{schema=1; version=$version; source_sha256=$SourceDigest; sha256=(Get-FileHash -LiteralPath $exe).Hash.ToLowerInvariant()} |
        ConvertTo-Json | Set-Content -LiteralPath $record -Encoding utf8NoBOM
    [IO.File]::Move($exe, (Join-Path $output $binary), $true)
    [IO.File]::Move($record, (Join-Path $output $manifest), $true)
} finally {
    foreach ($path in @($object, $exe, $record)) { [IO.File]::Delete($path) }
    [IO.Directory]::Delete($stage)
}
