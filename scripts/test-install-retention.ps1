#requires -Version 5.1
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutputDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'test-helpers.ps1')
$repo = Split-Path -Parent $PSScriptRoot
$ast = Read-ScriptAst (Join-Path $repo 'install.ps1')
. (Get-ScriptFunctionsBlock $ast @('Initialize-InstallNative','Assert-ChildPath','Assert-SeparateDirectories',
    'Resolve-InstallCanonicalPath','Assert-LocalInstallFile','Get-LocalInstallId','Get-ReferencedInstallVersions',
    'Assert-InstalledVersionDirectory','Remove-RetiredInstallVersion','Invoke-InstallVersionRetention'))
$OutputDirectory = Initialize-TestOutputDirectory -Path $OutputDirectory
$program = Join-Path $OutputDirectory 'program files'
$versions = Join-Path $program 'versions'
$data = Join-Path $OutputDirectory 'user data'
$shared = Join-Path $program ('local-runtimes\' + 'a'*64 + '-' + 'b'*32)
$marker = Join-Path $program '.asterhand-install'
$record = Join-Path $program 'installation.json'

function Write-FixtureFile([string]$Path, [string]$Text = 'fixture') {
    [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($Path))
    [IO.File]::WriteAllText($Path, $Text)
}

function New-Version([int]$Number, [switch]$Full) {
    $name = if ($Full) {
        '0.1.0-alpha.2-' + $Number.ToString('x12')
    } else {
        $temp = Join-Path $OutputDirectory 'app-receipt.json'
        Write-FixtureFile $temp "app $Number"
        $appHash = (Get-FileHash -LiteralPath $temp).Hash.ToLowerInvariant()
        $runtimeHash = (Get-FileHash -LiteralPath (Join-Path $shared 'runtime-receipt.json')).Hash.ToLowerInvariant()
        'local-' + (Get-LocalInstallId $appHash (Split-Path -Leaf $shared) $runtimeHash)
    }
    $path = Join-Path $versions $name
    foreach ($file in @('asterhand.exe','packaging\dependencies.json','packaging\runtime-lock.json','packaging\start.ps1','licenses\readonly.txt')) {
        Write-FixtureFile (Join-Path $path $file)
    }
    (Get-Item -LiteralPath (Join-Path $path 'licenses\readonly.txt')).IsReadOnly = $true
    if ($Full) {
        Write-FixtureFile (Join-Path $path 'runtime\node\node.exe')
    } else {
        Write-FixtureFile (Join-Path $path 'local-build.json') "app $Number"
        $null = New-Item -ItemType Junction -Path (Join-Path $path 'runtime') -Target $shared
    }
    [IO.Directory]::SetCreationTimeUtc($path, [datetime]::UtcNow.Date.AddDays(-30 + $Number))
    return $path
}

function Set-Active([string]$Path) {
    @{schema=1; executable=(Join-Path $Path 'asterhand.exe'); data=$data} | ConvertTo-Json |
        Set-Content -LiteralPath $record -Encoding UTF8
}

function Assert-Intact([string]$Path) {
    Assert (Test-Path -LiteralPath (Join-Path $Path 'asterhand.exe') -PathType Leaf) "Lost the executable in $Path"
    Assert (Test-Path -LiteralPath (Join-Path $Path 'runtime\node\node.exe') -PathType Leaf) "Lost the runtime in $Path"
    Assert ((Get-Item -LiteralPath (Join-Path $Path 'licenses\readonly.txt')).IsReadOnly) "Modified a retained file in $Path"
}

function Test-Guards {
    $guard = [IO.File]::Open((Join-Path $program '.activation.lock'), 'CreateNew', 'ReadWrite', 'None')
    try { Invoke-InstallVersionRetention $program $active }
    finally { $guard.Dispose() }
    Assert-Intact $old
    [IO.File]::Delete((Join-Path $program '.activation.lock'))
    Write-FixtureFile $marker 'wrong owner'
    Invoke-InstallVersionRetention $program $active
    Assert-Intact $old
    Write-FixtureFile $marker 'Asterhand installer schema 1'
    Set-Active $old
    Invoke-InstallVersionRetention $program $active
    Assert-Intact $old
    Set-Active $active
    $saved = $data
    $data = $old
    Set-Active $active
    Invoke-InstallVersionRetention $program $active
    Assert-Intact $old
    $data = $saved
    Set-Active $active
    & {
        function Get-CimInstance { throw 'Simulated process inventory failure' }
        Invoke-InstallVersionRetention $program $active
    }
    Assert-Intact $old
    & {
        $snapshot = @{count=0; unresolved=$false}
        function Get-CimInstance {
            $snapshot.count++
            if ($snapshot.count -eq 1 -or $snapshot.unresolved) {
                return [pscustomobject]@{Name='asterhand.exe'; ExecutablePath=$null; CommandLine=$null}
            }
            [pscustomobject]@{Name='node.exe'; ExecutablePath='C:\other\versions\' + (Split-Path $old -Leaf) + '\node.exe'
                CommandLine='node "' + $oldFull + '\script.js"'}
        }
        $seen = Get-ReferencedInstallVersions $versions
        Assert ($snapshot.count -eq 2) 'Missing process paths must trigger one fresh inventory'
        Assert ($seen.ContainsKey((Split-Path $oldFull -Leaf))) 'A script from the installed version was missed'
        Assert (-not $seen.ContainsKey((Split-Path $old -Leaf))) 'Another installation protected an unrelated version'
        $snapshot.unresolved = $true
        Invoke-InstallVersionRetention $program $active
        Assert-Intact $old
    }
}

Write-FixtureFile (Join-Path $shared 'node\node.exe') 'untouched shared runtime'
Write-FixtureFile (Join-Path $shared 'runtime-receipt.json') 'fixture receipt'
Write-FixtureFile (Join-Path $data 'note.txt') 'untouched data'
Write-FixtureFile $marker 'Asterhand installer schema 1'
$active = New-Version 1
$running = New-Version 2
$old = New-Version 3
$oldFull = New-Version 4 -Full
$deep = Join-Path $oldFull ('runtime\node_modules\' + ('dependency\' * 20) + 'readme.md')
Assert ($deep.Length -gt 260) 'Expected a real extended-length path'
$longPath = if ($deep.StartsWith('\\')) { '\\?\UNC\' + $deep.Substring(2) } else { '\\?\' + $deep }
[void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($longPath))
[IO.File]::WriteAllText($longPath, 'long dependency')
$recent = @((New-Version 5), (New-Version 6 -Full), (New-Version 7))
Set-Active $active
[IO.Directory]::SetLastWriteTimeUtc($old, [datetime]::UtcNow.AddDays(1))
$unknown = Join-Path $versions 'manual-copy'
Write-FixtureFile (Join-Path $unknown 'note.txt')
$unexpected = Join-Path $versions ('local-' + 'd'*64)
Write-FixtureFile (Join-Path $unexpected 'asterhand.exe')
$foreign = Join-Path $versions ('local-' + 'e'*64)
$null = New-Item -ItemType Junction -Path $foreign -Target $data
$nested = New-Version 0
$null = New-Item -ItemType Junction -Path (Join-Path $nested 'plugins') -Target $data
$badLink = New-Version 8
$mismatch = New-Version 9
Write-FixtureFile (Join-Path $mismatch 'local-build.json') 'changed receipt'
[IO.Directory]::Delete((Join-Path $badLink 'runtime'), $false)
$null = New-Item -ItemType Junction -Path (Join-Path $badLink 'runtime') -Target $data
Test-Guards
$locked = New-Version 10
[IO.Directory]::SetCreationTimeUtc($locked, [datetime]::UtcNow.Date.AddDays(-40))
$hardLinked = New-Version 11
$outside = Join-Path $data 'shared.txt'
Write-FixtureFile $outside 'untouched hard link'
$null = New-Item -ItemType HardLink -Path (Join-Path $hardLinked 'shared.txt') -Target $outside
(Get-Item -LiteralPath $outside).IsReadOnly = $true
[IO.Directory]::SetCreationTimeUtc($hardLinked, [datetime]::UtcNow.Date.AddDays(-41))
$held = [IO.File]::Open((Join-Path $locked 'packaging\start.ps1'), 'Open', 'Read', 'None')

# Run a real image from an old version, independently of the current record.
$exe = Join-Path $running 'asterhand.exe'
Copy-Item -LiteralPath (Join-Path $env:SystemRoot 'System32\cmd.exe') -Destination $exe -Force
$child = [Diagnostics.Process]::new()
$child.StartInfo.FileName = $exe
$child.StartInfo.Arguments = '/d /q'
$child.StartInfo.UseShellExecute = $false
$child.StartInfo.RedirectStandardInput = $true
$child.StartInfo.RedirectStandardOutput = $true
$child.StartInfo.CreateNoWindow = $true
try {
    Assert ($child.Start()) 'Could not launch test process'
    $refs = Get-ReferencedInstallVersions $versions
    Assert ($refs.ContainsKey((Split-Path $running -Leaf))) 'The real helper was missing from the process inventory'
    Invoke-InstallVersionRetention $program $active
    Assert (-not $child.HasExited) 'Cleanup interrupted a running process'
    foreach ($path in $recent + @($active,$running,$nested,$locked,$mismatch)) { Assert-Intact $path }
    foreach ($path in @($old, $oldFull)) { Assert (-not (Test-Path -LiteralPath $path)) "Did not remove $path" }
} finally {
    $held.Dispose()
    if ($child.Id -and -not $child.HasExited) {
        $child.StandardInput.Close()
        if (-not $child.WaitForExit(5000)) { $child.Kill(); $child.WaitForExit() }
    }
    $child.Dispose()
}
Invoke-InstallVersionRetention $program $active
Assert (-not (Test-Path -LiteralPath $running)) 'A stopped helper kept its old version'
Assert (-not (Test-Path -LiteralPath $locked)) 'A released file lock kept its old version'
Assert-Intact $mismatch
Assert-Intact $hardLinked
Assert ((Get-Item -LiteralPath $outside).IsReadOnly) 'Changed an external hard link'
foreach ($path in $recent + @($active,$nested)) { Assert-Intact $path }
Assert (Test-Path -LiteralPath (Join-Path $unknown 'note.txt')) 'Unknown directory removed'
Assert (Test-Path -LiteralPath (Join-Path $unexpected 'asterhand.exe')) 'Incomplete version removed'
Assert (Test-Path -LiteralPath (Join-Path $badLink 'runtime\note.txt')) 'Unexpected junction removed'
Assert (Test-Path -LiteralPath (Join-Path $foreign 'note.txt')) 'Root junction removed'
Assert ([IO.File]::ReadAllText((Join-Path $data 'note.txt')) -eq 'untouched data') 'Data changed'
Assert ([IO.File]::ReadAllText((Join-Path $shared 'node\node.exe')) -eq 'untouched shared runtime') 'Shared target changed'
Assert (-not @(Get-ChildItem -LiteralPath $versions -Filter '.retired-*').Count) 'Leaked a retired directory'
Write-Host "Installed version retention passed on $($PSVersionTable.PSVersion)."
