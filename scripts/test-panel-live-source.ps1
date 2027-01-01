#requires -Version 7.0
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutputDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'test-helpers.ps1')
$root = Initialize-TestOutputDirectory -Path $OutputDirectory
$helper = Join-Path $PSScriptRoot 'panel-live-source.ps1'
$install = Join-Path $root 'install'
$data = Join-Path $root 'node data'
$record = Join-Path $install 'installation.json'
$config = Join-Path $data 'config.json'
$source = Join-Path $data 'dev-panel-source.json'
$tree = Join-Path $root '工作树 B'
$web = Join-Path $tree 'web'
$other = Join-Path $root 'other'
foreach ($dir in $install,$data,$web,$other) {
    [IO.Directory]::CreateDirectory($dir) | Out-Null
}
foreach ($dir in $web,$other) {
    [IO.Directory]::CreateDirectory((Join-Path $dir panel)) | Out-Null
    foreach ($file in 'desktop-panel.html','desktop-panel-mcp-entry.mjs','desktop-panel-codex-entry.mjs') {
        Set-Content -LiteralPath (Join-Path $dir panel $file) -Value 'fixture'
    }
}

function Get-FixturePanelStatus {
    & $helper -InstallDir $install -Action Status
}

function Assert-PanelBinding([string]$Expected) {
    $bytes = [IO.File]::ReadAllBytes($source)
    Assert ($bytes[0] -eq 123) 'Source must start with an opening brace, without a BOM.'
    $binding = Get-Content -LiteralPath $source -Raw -Encoding utf8 | ConvertFrom-Json
    Assert ($binding.schema -eq 1 -and $binding.web_dir -eq $Expected) "Unexpected binding for $Expected"
    $status = Get-FixturePanelStatus
    Assert ($status.installation -eq 'local-fast' -and $status.data -eq $data -and $status.config -eq $source) 'Wrong node.'
    Assert ($status.mode -eq 'live' -and $status.validity -eq 'valid' -and $status.web_dir -eq $Expected) 'Binding not active.'
    Assert (@(Get-ChildItem -LiteralPath $data -Filter '*.tmp').Count -eq 0) 'Temporary file left behind.'
}

Assert ((Get-FixturePanelStatus).installation -eq 'missing') 'Missing installation should be reported.'
Expect-Failure { & $helper -InstallDir $install } 'Missing installation'
$fast = @{schema=1; data=$data; local_build_sha256=('a'*64)}
$fast | ConvertTo-Json | Set-Content -LiteralPath $record
Expect-Failure { & $helper -InstallDir $install } 'config.json'
& $helper -InstallDir $install -Action Disable
Assert (@(Get-ChildItem -LiteralPath $data -Force).Count -eq 0) 'Polluted uninitialized data directory.'
Set-Content -LiteralPath $config -Value '{"node_id":"fixture"}'
& $helper -InstallDir $install
Assert-PanelBinding (Join-Path (Split-Path -Parent $PSScriptRoot) 'web')
& $helper -InstallDir $install -Action Set -Worktree $tree
Assert-PanelBinding $web
& $helper -InstallDir $install -WebDir $other
Assert-PanelBinding $other
Expect-Failure { & $helper -InstallDir $install -Worktree $tree -WebDir $web } 'cannot be combined'
Expect-Failure { & $helper -InstallDir $install -WebDir 'Env:\TEMP' } 'FileSystem provider'
Expect-Failure { & $helper -InstallDir $install -WebDir $data } 'Missing desktop-panel.html'
Expect-Failure { & $helper -InstallDir $install -WebDir (Join-Path $root 'absent') } 'existing web directory'
if ($IsWindows) {
    $junction = Join-Path $root 'junction'
    New-Item -ItemType Junction -Path $junction -Target $web | Out-Null
    Expect-Failure { & $helper -InstallDir $install -WebDir $junction } 'reparse point'
}
Assert-PanelBinding $other

foreach ($metadata in @(
    @{schema=1;data=$data},
    @{schema=1;data=$data;package_sha256=('b'*64)},
    @{schema=1;data=$data;package_sha256=('b'*64);local_build_sha256=('a'*64)}
)) {
    $metadata | ConvertTo-Json | Set-Content -LiteralPath $record
    Expect-Failure { & $helper -InstallDir $install } 'local Fast'
    $status = Get-FixturePanelStatus
    Assert ($status.installation -eq 'package' -and $status.mode -eq 'embedded' -and $status.validity -eq 'valid') 'Package followed a stale binding.'
}

$fast | ConvertTo-Json | Set-Content -LiteralPath $record
foreach ($bad in @(
    '{', '{}', '{"schema":1,"web_dir":"."}', '{"schema":1,"web_dir":""}',
    (@{schema=2;web_dir=$web} | ConvertTo-Json),
    (@{Schema=1;web_dir=$web} | ConvertTo-Json),
    (@{schema=1;WEB_DIR=$web} | ConvertTo-Json),
    (@{schema=$null;web_dir=$web} | ConvertTo-Json),
    (@{schema='1';web_dir=$web} | ConvertTo-Json),
    '{"schema":1,"web_dir":null}', '{"schema":1,"web_dir":42}',
    ((@{schema=1;web_dir=$web} | ConvertTo-Json) + ' {}'),
    ((@{schema=1;web_dir=$web} | ConvertTo-Json) + (' ' * 4096))
)) {
    Set-Content -LiteralPath $source -Value $bad -NoNewline
    $status = Get-FixturePanelStatus
    Assert ($status.validity -eq 'invalid' -and $status.mode -eq 'embedded') 'Expected an invalid binding.'
    Assert ([IO.File]::ReadAllText($source) -ceq $bad) 'Status changed the source file.'
}
& $helper -InstallDir $install -Worktree $tree
$saved = [IO.File]::ReadAllText($source)
[IO.File]::WriteAllText($source, $saved, [Text.Encoding]::Unicode)
Assert ((Get-FixturePanelStatus).validity -eq 'invalid') 'Status accepted UTF-16.'
[IO.File]::WriteAllText($source, $saved, [Text.UTF8Encoding]::new($true))
Assert ((Get-FixturePanelStatus).validity -eq 'valid') 'Status rejected the UTF-8 BOM.'
$codexEntry = Join-Path $web panel 'desktop-panel-codex-entry.mjs'
Remove-Item -LiteralPath $codexEntry
Expect-Failure { & $helper -InstallDir $install -Worktree $tree } 'Missing desktop-panel-codex-entry'
Set-Content -LiteralPath $codexEntry -Value 'fixture'
Remove-Item -LiteralPath (Join-Path $web panel 'desktop-panel-mcp-entry.mjs')
Expect-Failure { & $helper -InstallDir $install -Worktree $tree } 'Missing desktop-panel-mcp-entry'
$status = Get-FixturePanelStatus
Assert ($status.validity -eq 'invalid' -and $status.mode -eq 'live') 'Missing entry should yield a live error page.'
Rename-Item -LiteralPath $tree -NewName 'retired'
$status = Get-FixturePanelStatus
Assert ($status.validity -eq 'invalid' -and $status.mode -eq 'embedded') 'Missing worktree should use embedded HTML.'
Remove-Item -LiteralPath $config
& $helper -InstallDir $install -Action Disable
& $helper -InstallDir $install -Action Disable
$status = Get-FixturePanelStatus
Assert ($status.validity -eq 'missing' -and $status.mode -eq 'embedded' -and -not (Test-Path -LiteralPath $source)) 'Disable failed.'
Write-Host 'Panel live source regression passed.'
