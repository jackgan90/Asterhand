#requires -Version 7.0
# Build-only. Pair the native WebView2 test executable with a synthetic source.
$ErrorActionPreference = 'Stop'
$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
$pattern = Join-Path $repo 'out/recording-engine/engine-synthetic.exe'
if (!(Test-Path -LiteralPath $pattern -PathType Leaf)) { throw 'Run engine-build.ps1 first.' }
$dir = Join-Path $repo 'out/recording-ui-native'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$helper = Join-Path $dir 'AsterhandRecorder.exe'
Copy-Item -LiteralPath $pattern -Destination $helper
$digest = (Get-FileHash -LiteralPath $helper -Algorithm SHA256).Hash.ToLowerInvariant()
$buildinfo = Get-Content (Join-Path $repo 'internal/buildinfo/buildinfo.go') -Raw
if ($buildinfo -notmatch 'const Version = "([^"]+)"') {throw 'Missing version.'}
@{schema=1;version=$Matches[1];source_sha256='development';sha256=$digest} |
    ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dir 'recorder.json') -Encoding utf8NoBOM
& go -C $repo test -c -o (Join-Path $dir 'record.test.exe') ./internal/capture
if ($LASTEXITCODE) {throw 'Native UI build failed.'}
