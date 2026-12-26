# Standalone x64 test tool. No application build, installation or capture.
$ErrorActionPreference = 'Stop'
$vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\Installer\vswhere.exe'
$vs = & $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
if (!$vs) { throw 'Visual Studio C++ x64 tools required' }
$root = Join-Path $PSScriptRoot '../../out/recording-engine'
New-Item -ItemType Directory -Force -Path $root | Out-Null
& (Join-Path $vs 'Common7\Tools\Launch-VsDevShell.ps1') -Arch amd64 -HostArch amd64 -SkipAutomaticLocation | Out-Null
Push-Location $root
try {
    $libs = 'WindowsApp.lib','User32.lib','Gdi32.lib','Ole32.lib','Dwmapi.lib','D3D11.lib','DXGI.lib','D3DCompiler.lib','Mfplat.lib','Mfreadwrite.lib','Mfuuid.lib','Mf.lib','Winmm.lib','Psapi.lib'
    foreach ($source in ("../../native/recording/main.cpp","engine-synthetic.cpp","engine-live.cpp","probe.cpp")) {
        $name = [IO.Path]::GetFileNameWithoutExtension($source)
        if ($name -eq "main") { $name = "AsterhandRecorder" }
        & cl.exe /nologo /std:c++20 /utf-8 /EHsc /W4 /permissive- /O2 /MT "/Fe:$name.exe" (Join-Path $PSScriptRoot $source) /link /INCREMENTAL:NO @libs
        if ($LASTEXITCODE) { throw "Building $source failed" }
    }
} finally { Pop-Location }
