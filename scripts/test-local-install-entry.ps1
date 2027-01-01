#requires -Version 7.0
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutputDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'test-helpers.ps1')
. (Join-Path $PSScriptRoot 'local-dev-tool.ps1')
$OutputDirectory = Initialize-TestOutputDirectory -Path $OutputDirectory -ExistsMessage 'Choose a new local entry test directory.'
$fixture = Join-Path $OutputDirectory 'source fixture'
New-Item -ItemType Directory -Path (Join-Path $fixture 'scripts'),(Join-Path $fixture 'packaging') -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $repo 'scripts\install-local.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-dev-tool.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-dev-tool-go.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-cache-fs.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-go-toolchain-cache.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-build-cache.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-detached-launch.ps1') -Destination (Join-Path $fixture 'scripts')
Copy-Item -LiteralPath (Join-Path $repo 'scripts\local-firewall.ps1') -Destination (Join-Path $fixture 'scripts')
$checks = [Collections.Generic.List[string]]::new()
function Write-Fixture([string]$Path, [string]$Content) { Set-Content -LiteralPath (Join-Path $fixture $Path) -Value $Content -Encoding utf8 }
Write-Fixture 'packaging\dependencies.json' '{"go":{"version":"1.27.3"}}'
Write-Fixture 'packaging\runtime-lock.json' '{}'
Write-Fixture 'current-source.txt' 'first source'
Write-Fixture 'compiler.ps1' 'param($Command); if ($Command -ne ''version'') { throw ''Unexpected compiler invocation'' }; ''go version go1.27.3 windows/amd64''; $global:LASTEXITCODE=0'
Write-Fixture 'scripts\release-prepare.ps1' '# No toolchain download is needed with an explicit compiler.'
Write-Fixture 'scripts\build-progress.ps1' @'
function Invoke-BuildProcess($Label,$Executable,$Arguments) {
    $index = [Array]::IndexOf($Arguments, '-File')
    $parameters = @{}
    for ($i=$index+2; $i -lt $Arguments.Count; $i+=2) { $parameters[$Arguments[$i].TrimStart('-')]=$Arguments[$i+1] }
    & $Arguments[$index+1] @parameters
}
'@
Write-Fixture 'scripts\local-runtime-cache.ps1' @'
function Get-LocalPreparedDependencies($Repository,$Workspace,$BuilderGo,$PreparedPath,[switch]$Fresh) {
    $key = (Get-FileHash (Join-Path $Repository 'packaging/runtime-lock.json')).Hash
    $record = Join-Path $Workspace 'prepared.json'
    if (-not $Fresh -and (Test-Path $record)) {
        $cached = Get-Content $record -Raw | ConvertFrom-Json
        if ($cached.key -eq $key) { return $cached }
    }
    $directory = Join-Path $Workspace ([guid]::NewGuid().ToString('N'))
    & (Join-Path $Repository 'scripts/prepare-dependencies.ps1') -OutputDirectory $directory
    $prepared = @{key=$key;node_distribution=$directory;runtime_root=$directory}
    Write-LocalRecord $prepared $record
    return $prepared
}
function Get-LocalInstalledRuntime($Repository,$Workspace,$Program,$BuilderGo,$PreparedPath,[switch]$Repair) {
    $prepared = Get-LocalPreparedDependencies $Repository $Workspace $BuilderGo $PreparedPath -Fresh:$Repair
    return @{directory=$prepared.runtime_root;key=$prepared.key;reused=$true}
}
'@
Write-Fixture 'scripts\dependency-tools.ps1' @'
function Read-DependencyCatalog($Path) { Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json }
function Get-SourceFingerprint($Repository) {
    return ((Get-FileHash (Join-Path $Repository 'current-source.txt')).Hash + (Get-FileHash (Join-Path $Repository 'packaging\runtime-lock.json')).Hash)
}
function Assert-PreparedDependencies($Repository,$NodeDistribution,$RuntimeRoot,$Go) {
    if (-not (Test-Path -LiteralPath $NodeDistribution) -or -not (Test-Path -LiteralPath $RuntimeRoot)) { throw 'Missing prepared dependencies.' }
}
'@
Write-Fixture 'scripts\prepare-dependencies.ps1' @'
param($OutputDirectory)
New-Item -ItemType Directory -Path $OutputDirectory | Out-Null
@{node_distribution=$OutputDirectory;runtime_root=$OutputDirectory} | ConvertTo-Json | Set-Content (Join-Path $OutputDirectory 'prepared.json')
Add-Content (Join-Path (Split-Path -Parent $PSScriptRoot) 'prepare-calls.txt') 'prepared'
'@
Write-Fixture 'scripts\build.ps1' @'
param($Go,$NodeDistribution,$RuntimeRoot,$OutputDir)
$root = Split-Path -Parent $PSScriptRoot
if (Test-Path (Join-Path $root 'fail-build')) { throw 'Synthetic build failure.' }
New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null
$package = Join-Path $OutputDir 'asterhand-1.0.0-windows-amd64.zip'
Copy-Item -LiteralPath (Join-Path $root 'current-source.txt') -Destination $package
$source = Get-SourceFingerprint $root
$manifestPath = Join-Path $OutputDir 'release-manifest.json'
@{schema=1;repository='example/local-build';source_sha256=$source;packages=@(@{os='windows';arch='amd64';file=(Split-Path -Leaf $package);sha256=(Get-FileHash $package).Hash;size=(Get-Item $package).Length})} | ConvertTo-Json -Depth 5 | Set-Content $manifestPath
[IO.Directory]::CreateDirectory((Join-Path $root 'out')) | Out-Null
@{schema=1;source_sha256=$source;manifest=$manifestPath} | ConvertTo-Json | Set-Content (Join-Path $root 'out\latest-build.json')
Add-Content (Join-Path $root 'build-calls.txt') 'built'
'@
Write-Fixture 'install.ps1' @'
param($Repository,$PackagePath,$InstallDir,$DataDir,$DesktopShortcut,[switch]$StopRunning,[switch]$StartAfterInstall,[switch]$SkipTailscale,[switch]$InstallTailscale,
    [switch]$InitializeLocalCache,$LocalBuildPath,$LocalRuntimePath,[scriptblock]$BeforeLocalActivation,$ExpectedSourceDigest,[scriptblock]$VerifyLocalInstall)
if ($InitializeLocalCache) {
    if (Test-Path (Join-Path $PSScriptRoot 'missing-init-dir')) { return (Join-Path $InstallDir 'nonexistent-child') }
    [IO.Directory]::CreateDirectory($InstallDir) | Out-Null
    return $InstallDir
}
# Assert that install-local holds .local-install.lock across activation, startup, and post-start verification.
$txLock = Join-Path $InstallDir '.local-install.lock'
$lockBusy = $false
try {
    $probe = [IO.File]::Open($txLock, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    $probe.Dispose()
} catch { $lockBusy = $true }
if (-not $lockBusy) { throw 'Expected .local-install.lock to be held during install/start/verification.' }
if ($LocalBuildPath) {
    if (Test-Path (Join-Path $PSScriptRoot 'change-before-activation')) { Set-Content (Join-Path $PSScriptRoot 'current-source.txt') 'changed inside installer' }
    & $BeforeLocalActivation
    $content=(Get-Content -LiteralPath (Join-Path $LocalBuildPath 'source.txt') -Raw).Trim()
} else { $content=(Get-Content -LiteralPath $PackagePath -Raw).Trim() }
@{repository=$Repository;package=$PackagePath;application=$LocalBuildPath;content=$content;install=$InstallDir;data=$DataDir;data_explicit=$PSBoundParameters.ContainsKey('DataDir');desktop=$DesktopShortcut;stop=[bool]$StopRunning;start=[bool]$StartAfterInstall;skip=[bool]$SkipTailscale;install_tailscale=[bool]$InstallTailscale;tx_lock_held=$lockBusy} | ConvertTo-Json | Set-Content (Join-Path $PSScriptRoot 'invocation.json')
Add-Content (Join-Path $PSScriptRoot 'install-calls.txt') 'installed'
if (-not $VerifyLocalInstall) { throw 'Missing pre-cleanup verification' }
& $VerifyLocalInstall
Add-Content (Join-Path $PSScriptRoot 'retention-calls.txt') 'verified'
'@
Write-Fixture 'scripts\build-application.ps1' @'
param($Go,$Node,$OutputDirectory,$SourceDigest)
$root=Split-Path -Parent $PSScriptRoot
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
Copy-Item (Join-Path $root 'current-source.txt') (Join-Path $OutputDirectory 'source.txt')
@{version='1.0.0';source_sha256=$SourceDigest} | ConvertTo-Json | Set-Content (Join-Path $OutputDirectory 'input-host.json')
$hostBinary = Join-Path $OutputDirectory 'AsterhandManagementHost.exe'
Set-Content -LiteralPath $hostBinary -Value 'Management fixture'
@{schema=1;version='1.0.0';source_sha256=$SourceDigest;sha256=(Get-FileHash -LiteralPath $hostBinary).Hash.ToLowerInvariant()} |
    ConvertTo-Json | Set-Content (Join-Path $OutputDirectory 'management-host.json')
Add-Content (Join-Path $root 'application-calls.txt') 'built'
'@
$entry = Join-Path $fixture 'scripts\install-local.ps1'
$sharedCache = Join-Path $OutputDirectory 'shared local cache'
$savedAppData = $env:APPDATA
$savedCacheEnv = $env:ASTERHAND_LOCAL_CACHE_DIR
$savedDevToolEnv = $env:ASTERHAND_DEV_TOOL
function Invoke-FixtureEntry { & $entry -Mode Full -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip @args }
$compiler = Join-Path $fixture 'compiler.ps1'
$target = Join-Path $OutputDirectory 'program space'
$report = [ordered]@{status='running';powershell=$PSVersionTable.PSVersion.ToString();checks=$checks;boundaries='fixture-builder-installer-and-network'}
try {
    $env:APPDATA = Join-Path $OutputDirectory 'roaming'
    [IO.Directory]::CreateDirectory($env:APPDATA) | Out-Null
    # Pre-build asterhand-dev.exe once into OutputDirectory so isolated fake-compiler fixtures run the real Go devtool without rebuilding Go.
    $devToolBootstrapCache = Join-Path $OutputDirectory 'devtool-prebuild-cache'
    $env:ASTERHAND_DEV_TOOL = $null
    $builtDevTool = Resolve-AsterhandDevTool -RepositoryRoot $repo -CacheDir $devToolBootstrapCache
    # Exercise the real launch helper across install.ps1's script scope with
    # the normal cached binary. The fixture deliberately has no launch record:
    # only the real Go command can reach this exact validation error.
    . (Join-Path $PSScriptRoot 'test-local-dev-tool-matrix.ps1')
    $launchRepo = Join-Path $OutputDirectory 'cached launch source'
    $launchTarget = Join-Path $OutputDirectory 'cached launch program'
    Copy-Item -LiteralPath $fixture -Destination $launchRepo -Recurse
    Copy-DevToolTestSources $repo $launchRepo
    Assert ((Get-AsterhandDevToolCachedPath $launchRepo $devToolBootstrapCache) -eq $builtDevTool) 'Expected the existing tool cache entry.'
    Expect-Failure {
        & (Join-Path $launchRepo 'scripts\install-local.ps1') -Go (Join-Path $launchRepo 'compiler.ps1') -CacheDir $devToolBootstrapCache -InstallDir $launchTarget -LaunchMode Direct -NoBrowser -Firewall Skip
    } ('Installation record is missing: ' + [regex]::Escape((Join-Path $launchTarget 'installation.json')))
    Assert (-not (Test-Path -LiteralPath (Join-Path $launchRepo 'retention-calls.txt'))) 'Failed launch reached version cleanup.'
    $checks.Add('real-cached-launch-without-dev-tool-environment-override')
    $prebuiltDevTool = Join-Path $OutputDirectory 'asterhand-dev.exe'
    Copy-Item -LiteralPath $builtDevTool -Destination $prebuiltDevTool -Force
    $env:ASTERHAND_DEV_TOOL = $prebuiltDevTool

    # Keep the original record-less fixtures separate. These two worktrees model
    # the real installer's publication of installation.json and first node start.
    $panelA = Join-Path $OutputDirectory 'panel A'
    $panelB = Join-Path $OutputDirectory 'panel B'
    $panelInstall = Join-Path $OutputDirectory 'panel program'
    $panelCache = Join-Path $OutputDirectory 'panel cache'
    $defaultHome = Join-Path $env:APPDATA 'Asterhand'
    $customHome = Join-Path $OutputDirectory 'panel custom home'
    Copy-Item -LiteralPath $fixture -Destination $panelA -Recurse
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'panel-live-source.ps1') -Destination (Join-Path $panelA 'scripts')
    [IO.Directory]::CreateDirectory((Join-Path $panelA 'web/panel')) | Out-Null
    foreach ($file in 'desktop-panel.html','desktop-panel-mcp-entry.mjs','desktop-panel-codex-entry.mjs') {
        Set-Content -LiteralPath (Join-Path $panelA "web/panel/$file") -Value 'fixture'
    }
    Set-Content -LiteralPath (Join-Path $panelA 'install.ps1') -Value @'
param($Repository,$PackagePath,$InstallDir,$DataDir,$DesktopShortcut,[switch]$StopRunning,[switch]$StartAfterInstall,
    [switch]$SkipTailscale,[switch]$InitializeLocalCache,$LocalBuildPath,$LocalRuntimePath,
    [scriptblock]$BeforeLocalActivation,$ExpectedSourceDigest,[scriptblock]$VerifyLocalInstall)
if ($InitializeLocalCache) {
    [IO.Directory]::CreateDirectory($InstallDir) | Out-Null
    return $InstallDir
}
$recordPath = Join-Path $InstallDir 'installation.json'
if (-not $DataDir) {
    $DataDir = if (Test-Path -LiteralPath $recordPath) {
        try {
            $existing = Get-Content -LiteralPath $recordPath -Raw | ConvertFrom-Json
            if ([string]::IsNullOrWhiteSpace($existing.data)) { throw 'Missing data' }
            $existing.data
        } catch { throw 'Fixture installer rejected the installation record.' }
    } else { Join-Path $env:APPDATA 'Asterhand' }
}
[IO.Directory]::CreateDirectory($DataDir) | Out-Null
$record = @{schema=1;data=$DataDir;executable=(Join-Path $InstallDir 'versions/v1/asterhand.exe')}
if ($LocalBuildPath) {
    if (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'change-before-activation')) {
        Set-Content -LiteralPath (Join-Path $PSScriptRoot 'current-source.txt') -Value 'changed before activation'
    }
    & $BeforeLocalActivation
    $record.local_build_sha256 = (Get-FileHash -LiteralPath (Join-Path $LocalBuildPath 'source.txt')).Hash
} else {
    $record.package_sha256 = 'b' * 64
}
$record | ConvertTo-Json | Set-Content -LiteralPath $recordPath
if (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'change-after-activation')) {
    Set-Content -LiteralPath (Join-Path $PSScriptRoot 'current-source.txt') -Value 'changed after activation'
}
if ($StartAfterInstall) { Start-LocalInstalledNode -InstallDir $InstallDir -LaunchMode 'installer' }
& $VerifyLocalInstall
'@
    Add-Content -LiteralPath (Join-Path $panelA 'scripts/local-detached-launch.ps1') -Value @'
function Test-LocalDesktopShellAvailable { return $true }
function Start-LocalInstalledNode {
    param($InstallDir,$ExpectedSourceDigest,$LaunchMode,[switch]$AutoSelected,[switch]$NoBrowser,$DevToolPath)
    $record = Get-Content -LiteralPath (Join-Path $InstallDir 'installation.json') -Raw | ConvertFrom-Json
    $configPath = Join-Path $record.data 'config.json'
    $sourcePath = Join-Path $record.data 'dev-panel-source.json'
    if (-not (Test-Path -LiteralPath $configPath)) {
        if (@(Get-ChildItem -LiteralPath $record.data -Force).Count) { throw 'data_dir_not_empty' }
        Set-Content -LiteralPath $configPath -Value '{"node_id":"fixture"}'
    }
    $seen = if (Test-Path -LiteralPath $sourcePath) { (Get-Content -LiteralPath $sourcePath -Raw | ConvertFrom-Json).web_dir } else { '' }
    @{mode=$LaunchMode;seen=$seen;data=$record.data} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $InstallDir 'startup.json')
    if (Test-Path -LiteralPath (Join-Path $InstallDir 'fail-start')) { throw 'Synthetic node verification failure.' }
}
'@
    Copy-Item -LiteralPath $panelA -Destination $panelB -Recurse
    Set-Content -LiteralPath (Join-Path $panelB 'current-source.txt') -Value 'second source'
    function Invoke-PanelInstallFixture {
        param([string]$Tree,[string]$Startup,[string]$Seen,[string]$ExpectedHome,
            [switch]$Explicit,[switch]$Full,[switch]$Disable,[switch]$Reuse,[switch]$FailStart)
        $runs = Join-Path $panelCache 'runs'
        $before = @(Get-ChildItem -LiteralPath $runs -Directory -ErrorAction SilentlyContinue | ForEach-Object { $_.Name })
        $options = @{
            Go=(Join-Path $Tree 'compiler.ps1'); InstallDir=$panelInstall; CacheDir=$panelCache; Firewall='Skip'
            LaunchMode='Direct'; NoLivePanel=[bool]$Disable
        }
        if ($Startup -eq 'detached') { $options.LaunchMode = 'Detached' }
        if ($Explicit) { $options.DataDir = $ExpectedHome }
        if ($Full) { $options.Mode = 'Full' }
        $panelEntry = Join-Path $Tree 'scripts/install-local.ps1'
        if ($FailStart) {
            $flag = Join-Path $panelInstall 'fail-start'
            Set-Content -LiteralPath $flag -Value 'fail'
            try { Expect-Failure { & $panelEntry @options } 'Synthetic node verification failure' }
            finally { Remove-Item -LiteralPath $flag }
        } else { & $panelEntry @options }
        $startupInfo = Get-Content -LiteralPath (Join-Path $panelInstall 'startup.json') -Raw | ConvertFrom-Json
        Assert ($startupInfo.mode -eq $Startup -and $startupInfo.data -eq $ExpectedHome) "Unexpected startup: $startupInfo"
        Assert ($startupInfo.seen -eq $Seen) "Start saw '$($startupInfo.seen)', expected '$Seen'"
        $binding = Join-Path $ExpectedHome 'dev-panel-source.json'
        $mode = if ($Full -or $Disable) { 'embedded' } else { 'live' }
        if ($mode -eq 'live') {
            $selection = Get-Content -LiteralPath $binding -Raw | ConvertFrom-Json
            Assert ($selection.schema -eq 1 -and $selection.web_dir -eq (Join-Path $Tree 'web')) "Wrong worktree: $selection"
        } else { Assert (-not (Test-Path -LiteralPath $binding)) 'Embedded mode retained a worktree.' }
        $created = @(Get-ChildItem -LiteralPath $runs -Directory | Where-Object { $before -notcontains $_.Name })
        Assert ($created.Count -eq 1) 'Expected one new timings report.'
        $timings = Get-Content -LiteralPath (Join-Path $created[0].FullName 'timings.json') -Raw | ConvertFrom-Json
        $expectedStatus = if ($FailStart) { 'failed' } else { 'passed' }
        Assert ($timings.status -eq $expectedStatus -and $timings.live_panel -eq $mode) 'Incorrect live_panel or install status.'
        if ($Reuse) { Assert $timings.application_reused 'Panel switch lost application cache hit.' }
    }
    $webA = Join-Path $panelA 'web'
    $webB = Join-Path $panelB 'web'
    Invoke-PanelInstallFixture $panelA installer '' $defaultHome
    Invoke-PanelInstallFixture $panelA direct $webA $defaultHome -Reuse
    $binding = Join-Path $defaultHome 'dev-panel-source.json'
    $panelRecord = Join-Path $panelInstall 'installation.json'
    $recordA = [IO.File]::ReadAllText($panelRecord)
    $sourceB = Join-Path $panelB 'current-source.txt'
    $contentB = [IO.File]::ReadAllText($sourceB)
    $digestB = (Get-FileHash -LiteralPath $sourceB).Hash
    $startup = Join-Path $panelInstall 'startup.json'
    Remove-Item -LiteralPath $startup
    foreach ($phase in 'before','after') {
        $flag = Join-Path $panelB "change-$phase-activation"
        Set-Content -LiteralPath $flag -Value 'change'
        $expected = if ($phase -eq 'before') { 'Source changed before activation' } else { 'Source changed during installation' }
        try {
            Expect-Failure { Invoke-PanelInstallFixture $panelB direct $webB $defaultHome } $expected
        } finally {
            [IO.File]::WriteAllText($sourceB, $contentB)
            Remove-Item -LiteralPath $flag
        }
        Assert (-not (Test-Path -LiteralPath $startup)) "Node started despite a source change $phase activation."
        if ($phase -eq 'before') {
            Assert ([IO.File]::ReadAllText($panelRecord) -ceq $recordA) 'Pre-activation failure changed the installation.'
            Assert ((Get-Content -LiteralPath $binding -Raw | ConvertFrom-Json).web_dir -eq $webA) 'Pre-activation failure lost A.'
        } else {
            Assert ((Get-Content -LiteralPath $panelRecord -Raw | ConvertFrom-Json).local_build_sha256 -eq $digestB) 'B was not activated.'
            Assert (-not (Test-Path -LiteralPath $binding)) 'Post-activation failure retained A.'
        }
    }
    Invoke-PanelInstallFixture $panelA installer '' $defaultHome -Reuse
    $entryB = Join-Path $webB panel 'desktop-panel-mcp-entry.mjs'
    Remove-Item -LiteralPath $entryB
    try {
        Expect-Failure { Invoke-PanelInstallFixture $panelB direct $webB $defaultHome } 'Missing desktop-panel-mcp-entry'
        Assert (-not (Test-Path -LiteralPath $binding)) 'Failed Set retained A.'
    } finally { Set-Content -LiteralPath $entryB -Value 'fixture' }
    Invoke-PanelInstallFixture $panelA installer '' $defaultHome -Reuse
    try {
        foreach ($badRecord in '{','{"schema":1}','{"schema":1,"data":""}') {
            Set-Content -LiteralPath $panelRecord -Value $badRecord
            Expect-Failure { Invoke-PanelInstallFixture $panelB direct $webB $defaultHome } 'Fixture installer rejected'
        }
    } finally { [IO.File]::WriteAllText($panelRecord, $recordA) }
    Assert ((Get-Content -LiteralPath $binding -Raw | ConvertFrom-Json).web_dir -eq $webA) 'Invalid record changed A.'
    $checks.Add('panel-activation-failure-cleanup-and-invalid-record-handling')
    Invoke-PanelInstallFixture $panelB direct $webB $defaultHome
    Invoke-PanelInstallFixture $panelA direct $webA $defaultHome -Reuse
    Invoke-PanelInstallFixture $panelA installer $webA $defaultHome -Full
    Invoke-PanelInstallFixture $panelB detached '' $defaultHome -Reuse
    Invoke-PanelInstallFixture $panelB direct '' $defaultHome -Disable
    Invoke-PanelInstallFixture $panelA installer '' $defaultHome -Reuse
    Invoke-PanelInstallFixture $panelB installer '' $customHome -Explicit
    Invoke-PanelInstallFixture $panelA direct $webA $customHome -FailStart
    Invoke-PanelInstallFixture $panelB direct $webB $customHome -Reuse
    Invoke-PanelInstallFixture $panelB direct '' $defaultHome -Explicit -Disable
    Assert ((Get-Content -LiteralPath (Join-Path $customHome 'dev-panel-source.json') -Raw | ConvertFrom-Json).web_dir -eq $webB) 'Explicit DataDir changed the previous node.'
    $checks.Add('panel-first-start-reuse-switch-full-disable-custom-home-and-post-activation-failure')

    Invoke-FixtureEntry -Go $compiler -InstallDir $target -SkipTailscale
    $first = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($first.content -eq 'first source' -and $first.stop -and $first.start -and $first.skip -and $first.repository -eq 'example/local-build') 'First local installation lost build content, repository or installer options.'
    Assert (-not $first.data_explicit -and $first.desktop -eq 'Auto' -and $first.install -eq $target) 'Default local entry must preserve installer directory and desktop policy.'
    Assert (@(Get-Content (Join-Path $fixture 'prepare-calls.txt')).Count -eq 1) 'First entry did not prepare dependencies exactly once.'
    $checks.Add('first-entry-builds-and-delegates-default-directory-and-desktop-policy')

    Write-Fixture 'current-source.txt' 'changed source'
    Invoke-FixtureEntry -Go $compiler -InstallDir $target -DataDir (Join-Path $OutputDirectory 'custom data') -DesktopShortcut Keep
    $second = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($second.content -eq 'changed source' -and $second.package -ne $first.package) 'Repeated entry reused a stale package.'
    Assert ($second.data_explicit -and $second.desktop -eq 'Keep') 'Explicit options were lost.'
    Assert (@(Get-Content (Join-Path $fixture 'prepare-calls.txt')).Count -eq 1) 'Repeated entry did not reuse prepared dependencies.'
    $checks.Add('repeat-rebuilds-current-source-reuses-dependencies-and-forwards-options')

    Invoke-FixtureEntry -Go $compiler -InstallDir $target
    $reused = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($reused.package -eq $second.package -and @(Get-Content (Join-Path $fixture 'build-calls.txt')).Count -eq 2) 'Unchanged source did not reuse the verified package.'
    $checks.Add('unchanged-source-reuses-existing-standard-build')
    Set-Content -LiteralPath $reused.package -Value 'damaged package'
    Invoke-FixtureEntry -Go $compiler -InstallDir $target
    Assert (@(Get-Content (Join-Path $fixture 'build-calls.txt')).Count -eq 3) 'Corrupted package did not trigger a rebuild.'
    $checks.Add('corrupted-package-is-rebuilt')

    Write-Fixture 'packaging\runtime-lock.json' '{"changed":true}'
    Invoke-FixtureEntry -Go $compiler -InstallDir $target
    Assert (@(Get-Content (Join-Path $fixture 'prepare-calls.txt')).Count -eq 2) 'Changed dependency lock did not trigger preparation.'
    $checks.Add('changed-lock-invalidates-dependency-cache')
    Write-Fixture 'fail-build' 'fail'
    Write-Fixture 'current-source.txt' 'source requiring a failed rebuild'
    Expect-Failure { Invoke-FixtureEntry -Go $compiler -InstallDir $target } 'Synthetic build failure'
    Assert (@(Get-Content (Join-Path $fixture 'install-calls.txt')).Count -eq 5) 'Failed build invoked installation.'
    $checks.Add('build-failure-does-not-install-or-stop-node')

    & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip -SkipTailscale
    $fast = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($fast.application -and $fast.content -eq 'source requiring a failed rebuild') 'Default Fast entry did not activate the current directory candidate.'
    & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip -SkipTailscale
    Assert (@(Get-Content (Join-Path $fixture 'application-calls.txt')).Count -eq 1) 'Fast repeat did not reuse the application.'
    $receiptPath = Join-Path $fast.application 'local-build.json'
    $indexPath = Join-Path $sharedCache 'applications-index.json'
    $binaryPath = Join-Path $fast.application 'AsterhandManagementHost.exe'
    $identityPath = Join-Path $fast.application 'management-host.json'
    foreach ($fault in 'legacy','wrong-hash') {
        # Model a valid cache inventory and index, including an application built before the new host existed.
        $receipt = Get-Content -LiteralPath $receiptPath -Raw | ConvertFrom-Json
        if ($fault -eq 'legacy') {
            Remove-Item -LiteralPath $binaryPath,$identityPath
            $receipt.files = @($receipt.files | Where-Object path -NotIn @('AsterhandManagementHost.exe','management-host.json'))
        } else {
            $identity = Get-Content -LiteralPath $identityPath -Raw | ConvertFrom-Json
            $identity.sha256 = '0' * 64
            $identity | ConvertTo-Json | Set-Content -LiteralPath $identityPath
            $file = $receipt.files | Where-Object path -eq 'management-host.json'
            $file.size = (Get-Item -LiteralPath $identityPath).Length
            $file.sha256 = (Get-FileHash -LiteralPath $identityPath).Hash
        }
        $receipt | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $receiptPath
        $index = Get-Content -LiteralPath $indexPath -Raw | ConvertFrom-Json -AsHashtable
        $index.entries[(Split-Path $fast.application -Leaf)].sha256 = (Get-FileHash -LiteralPath $receiptPath).Hash
        $index | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $indexPath
        $buildCount = @(Get-Content (Join-Path $fixture 'application-calls.txt')).Count
        & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip -SkipTailscale
        Assert (@(Get-Content (Join-Path $fixture 'application-calls.txt')).Count -eq ($buildCount+1)) "Did not rebuild $fault host."
        $fixed = Get-Content -LiteralPath $identityPath -Raw | ConvertFrom-Json
        Assert ($fixed.sha256 -eq (Get-FileHash -LiteralPath $binaryPath).Hash) "Management host still invalid after $fault."
    }
    $checks.Add('fast-rebuilds-legacy-and-wrong-management-hash-with-consistent-inventory')
    $beforeCalls = @(Get-Content (Join-Path $fixture 'install-calls.txt')).Count
    Write-Fixture 'change-before-activation' 'change'
    Expect-Failure { & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip } 'Source changed before activation'
    Assert (@(Get-Content (Join-Path $fixture 'install-calls.txt')).Count -eq $beforeCalls) 'Source change inside the installer reached activation.'
    Remove-Item -LiteralPath (Join-Path $fixture 'change-before-activation') -Force
    $checks.Add('default-fast-build-reuse-and-closed-source-guard-before-activation')

    # Cross-worktree shared cache via environment variable, multi-entry switching, and global .run.lock
    $worktree = Join-Path $OutputDirectory 'second worktree'
    Copy-Item -LiteralPath $fixture -Destination $worktree -Recurse
    if (Test-Path -LiteralPath (Join-Path $worktree 'out')) { Remove-Item -LiteralPath (Join-Path $worktree 'out') -Recurse -Force }
    foreach ($log in @('prepare-calls.txt','build-calls.txt','install-calls.txt','application-calls.txt','invocation.json')) {
        $p = Join-Path $worktree $log
        if (Test-Path -LiteralPath $p) { Remove-Item -LiteralPath $p -Force }
    }
    Set-Content -LiteralPath (Join-Path $worktree 'current-source.txt') -Value 'worktree branch source' -Encoding utf8
    $env:ASTERHAND_LOCAL_CACHE_DIR = $sharedCache
    & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -LaunchMode Direct -Firewall Skip
    $wtInv = Get-Content (Join-Path $worktree 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($wtInv.content -eq 'worktree branch source') 'Second worktree did not build and install its own source.'
    Assert (-not (Test-Path -LiteralPath (Join-Path $worktree 'prepare-calls.txt'))) 'Second worktree did not reuse shared prepared dependencies.'
    Assert (-not (Test-Path -LiteralPath (Join-Path $worktree 'out'))) 'Fast install unexpectedly created a worktree-local out directory.'
    # Switching back to the first fixture reuses its cached application without rebuilding.
    $beforeAppCalls = @(Get-Content (Join-Path $fixture 'application-calls.txt')).Count
    & $entry -Go $compiler -InstallDir $target -LaunchMode Direct -Firewall Skip
    $backInv = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($backInv.content -eq 'changed inside installer') 'Switching back to first worktree did not install its current source.'
    $afterFirstBack = @(Get-Content (Join-Path $fixture 'application-calls.txt')).Count
    & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -LaunchMode Direct -Firewall Skip
    Assert (@(Get-Content (Join-Path $worktree 'application-calls.txt')).Count -eq 1) 'Switching back to second worktree did not hit shared multi-entry application cache.'
    & $entry -Go $compiler -InstallDir $target -LaunchMode Direct -Firewall Skip
    Assert (@(Get-Content (Join-Path $fixture 'application-calls.txt')).Count -eq $afterFirstBack) 'Switching back to first worktree did not hit shared multi-entry application cache.'
    # Explicit -CacheDir overrides ASTERHAND_LOCAL_CACHE_DIR.
    $overrideCache = Join-Path $OutputDirectory 'explicit override cache'
    & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -CacheDir $overrideCache -LaunchMode Direct -Firewall Skip
    Assert (Test-Path -LiteralPath (Join-Path $overrideCache 'applications-index.json')) 'Explicit -CacheDir did not override ASTERHAND_LOCAL_CACHE_DIR.'
    # Shared .run.lock rejects concurrent local install from another worktree immediately.
    $lockHandle = [IO.File]::Open((Join-Path $sharedCache '.run.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    try {
        Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -LaunchMode Direct -Firewall Skip } 'Another local build/install is running'
    } finally { $lockHandle.Dispose() }
    # Different -CacheDir roots targeting the same -InstallDir are serialized by .local-install.lock during activation/start/verification.
    [IO.Directory]::CreateDirectory($target) | Out-Null
    $txLockHandle = [IO.File]::Open((Join-Path $target '.local-install.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    try {
        Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -CacheDir $overrideCache -LaunchMode Direct -Firewall Skip } 'Another local installation is activating or verifying'
    } finally { $txLockHandle.Dispose() }
    # Missing initialized directory must fail instead of skipping .local-install.lock.
    Set-Content -LiteralPath (Join-Path $worktree 'missing-init-dir') -Value '1' -Encoding utf8
    try {
        Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -CacheDir $overrideCache -LaunchMode Direct -Firewall Skip } 'did not produce a valid target directory'
    } finally { Remove-Item -LiteralPath (Join-Path $worktree 'missing-init-dir') -Force }
    # Explicit empty -CacheDir must fail instead of falling back to default cache path.
    Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -CacheDir '' -LaunchMode Direct -Firewall Skip } 'must not be empty'
    # Overlapping -CacheDir inside InstallDir or non-excluded source tree is rejected before writing .run.lock.
    $freshInstall = Join-Path $OutputDirectory 'fresh-install-overlap'
    Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $freshInstall -CacheDir (Join-Path $freshInstall 'subcache') -LaunchMode Direct -Firewall Skip } 'must be separate'
    Assert (-not (Test-Path -LiteralPath $freshInstall)) 'Overlapping -CacheDir wrote into target InstallDir before failing.'
    Expect-Failure { & (Join-Path $worktree 'scripts\install-local.ps1') -Go (Join-Path $worktree 'compiler.ps1') -InstallDir $target -CacheDir (Join-Path $worktree 'internal\bad-cache') -LaunchMode Direct -Firewall Skip } 'excluded output directory'
    $checks.Add('cross-worktree-shared-cache-env-override-multi-entry-reuse-and-locks')

    # End-to-end legacy Go cache import triggers only on default cache path and is skipped for both -CacheDir and ASTERHAND_LOCAL_CACHE_DIR.
    $e2eLegacyRepo = Join-Path $OutputDirectory 'e2e-legacy-repo'
    Copy-Item -LiteralPath $worktree -Destination $e2eLegacyRepo -Recurse
    [IO.Directory]::CreateDirectory((Join-Path $e2eLegacyRepo 'out\local-install')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $e2eLegacyRepo 'out\cache\go-modules\pkg')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $e2eLegacyRepo 'out\cache\go-build\00')) | Out-Null
    Set-Content -LiteralPath (Join-Path $e2eLegacyRepo 'out\cache\go-modules\pkg\seed.txt') -Value 'mod-seed' -Encoding utf8
    Set-Content -LiteralPath (Join-Path $e2eLegacyRepo 'out\cache\go-build\00\seed.txt') -Value 'build-seed' -Encoding utf8
    $savedLocalAppData = $env:LOCALAPPDATA
    $savedGoCache = $env:GOCACHE
    $savedGoModCache = $env:GOMODCACHE
    try {
        $fakeLocalAppData = Join-Path $OutputDirectory 'fake-localappdata'
        [IO.Directory]::CreateDirectory($fakeLocalAppData) | Out-Null
        $env:LOCALAPPDATA = $fakeLocalAppData
        $env:GOCACHE = $null
        $env:GOMODCACHE = $null
        $env:ASTERHAND_LOCAL_CACHE_DIR = $null
        # 1. Explicit -CacheDir skips legacy import.
        $skipByParam = Join-Path $OutputDirectory 'skip-legacy-param'
        & (Join-Path $e2eLegacyRepo 'scripts\install-local.ps1') -Go (Join-Path $e2eLegacyRepo 'compiler.ps1') -InstallDir $target -CacheDir $skipByParam -LaunchMode Direct -Firewall Skip
        Assert (-not (Test-Path -LiteralPath (Join-Path $skipByParam 'go-modules\pkg\seed.txt'))) 'Explicit -CacheDir unexpectedly triggered legacy import.'
        # 2. ASTERHAND_LOCAL_CACHE_DIR skips legacy import.
        $skipByEnv = Join-Path $OutputDirectory 'skip-legacy-env'
        $env:ASTERHAND_LOCAL_CACHE_DIR = $skipByEnv
        & (Join-Path $e2eLegacyRepo 'scripts\install-local.ps1') -Go (Join-Path $e2eLegacyRepo 'compiler.ps1') -InstallDir $target -LaunchMode Direct -Firewall Skip
        Assert (-not (Test-Path -LiteralPath (Join-Path $skipByEnv 'go-modules\pkg\seed.txt'))) 'ASTERHAND_LOCAL_CACHE_DIR unexpectedly triggered legacy import.'
        # 3. Default cache path performs legacy import and preserves old out/cache.
        $env:ASTERHAND_LOCAL_CACHE_DIR = $null
        & (Join-Path $e2eLegacyRepo 'scripts\install-local.ps1') -Go (Join-Path $e2eLegacyRepo 'compiler.ps1') -InstallDir $target -LaunchMode Direct -Firewall Skip
        $defaultShared = Join-Path $fakeLocalAppData 'Asterhand\Cache\local-build'
        Assert (Test-Path -LiteralPath (Join-Path $defaultShared 'go-modules\pkg\seed.txt')) 'Default cache path did not import legacy go-modules.'
        Assert (Test-Path -LiteralPath (Join-Path $defaultShared 'go-build\00\seed.txt')) 'Default cache path did not import legacy go-build.'
        Assert (Test-Path -LiteralPath (Join-Path $e2eLegacyRepo 'out\cache\go-modules\pkg\seed.txt')) 'Default cache path deleted legacy out/cache.'
    } finally {
        $env:LOCALAPPDATA = $savedLocalAppData
        $env:GOCACHE = $savedGoCache
        $env:GOMODCACHE = $savedGoModCache
        $env:ASTERHAND_LOCAL_CACHE_DIR = $sharedCache
    }
    $checks.Add('e2e-legacy-import-only-on-default-cache-path')

    & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip
    $defaultFast = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert (-not $defaultFast.install_tailscale -and -not $defaultFast.skip) 'Default local install must omit InstallTailscale.'
    & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip -InstallTailscale
    $withTailscale = Get-Content (Join-Path $fixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert ($withTailscale.install_tailscale) 'Explicit -InstallTailscale was not forwarded.'
    Expect-Failure { & $entry -Go $compiler -InstallDir $target -CacheDir $sharedCache -LaunchMode Direct -Firewall Skip -InstallTailscale -SkipTailscale } 'InstallTailscale and SkipTailscale cannot be combined'
    $checks.Add('tailscale-optional-default-and-mutual-exclusion')

    # Detached launch unit & fixture boundary checks (never spawns a real process via Explorer COM in tests).
    . (Join-Path $repo 'scripts\local-detached-launch.ps1')
    $jobProbe = Get-LocalProcessJobInfo
    Assert ($null -ne $jobProbe) 'Get-LocalProcessJobInfo returned null.'
    $jobProbeZero = Get-LocalProcessJobInfo -Pid 0
    Assert ($jobProbeZero.PidInCurrentJob -eq 'not_in_job') 'PID 0 must return not_in_job.'
    Assert (-not (Test-LocalProcessInCurrentJob 0)) 'PID 0 must never match current job.'
    $null = Test-LocalDesktopShellAvailable
    $pAutoDetached = Resolve-LocalLaunchMode 'Auto' $true $true
    Assert ($pAutoDetached.mode -eq 'detached' -and $pAutoDetached.reason -eq 'managed_job_detected') 'Auto inside managed job with desktop shell must select detached.'
    $pAutoFallback = Resolve-LocalLaunchMode 'Auto' $true $false
    Assert ($pAutoFallback.mode -eq 'direct' -and $pAutoFallback.reason -eq 'desktop_shell_unavailable_fallback' -and $pAutoFallback.warning) 'Auto inside managed job without desktop shell must warn and fall back to direct.'
    $pAutoNormal = Resolve-LocalLaunchMode 'Auto' $false $true
    Assert ($pAutoNormal.mode -eq 'direct' -and $pAutoNormal.reason -eq 'not_in_managed_job' -and -not $pAutoNormal.warning) 'Auto outside job must stay direct without warning.'
    $pExplicitDirect = Resolve-LocalLaunchMode 'Direct' $true $true
    Assert ($pExplicitDirect.mode -eq 'direct' -and $pExplicitDirect.reason -eq 'explicit_direct') 'Explicit Direct must override job detection.'
    Expect-Failure { Resolve-LocalLaunchMode 'Detached' $false $false } 'desktop shell is unavailable'
    # Test Test-LocalProcessInKillOnCloseJob semantics: any InJob process (including single-layer 0x2800,
    # nested innermost 0x0, and innermost SILENT_BREAKAWAY_OK 0x3000 which only escapes one layer)
    # requires detached launch under Auto, while InJob=$false stays direct.
    $savedJobProbeFn = ${function:Get-LocalProcessJobInfo}
    try {
        function Get-LocalProcessJobInfo { [pscustomobject]@{ InJob=$true; QueryOk=$true; LimitFlags=0x2800; KillOnClose=$true; BreakawayOk=$true; SilentBreakawayOk=$false } }
        Assert (Test-LocalProcessInKillOnCloseJob) 'KILL_ON_JOB_CLOSE | BREAKAWAY_OK must trigger detached launch.'
        function Get-LocalProcessJobInfo { [pscustomobject]@{ InJob=$true; QueryOk=$true; LimitFlags=0x0; KillOnClose=$false; BreakawayOk=$false; SilentBreakawayOk=$false } }
        Assert (Test-LocalProcessInKillOnCloseJob) 'Nested Job with 0x0 innermost flags must still trigger detached launch when outer job may enforce kill-on-close.'
        function Get-LocalProcessJobInfo { [pscustomobject]@{ InJob=$true; QueryOk=$true; LimitFlags=0x3000; KillOnClose=$true; BreakawayOk=$false; SilentBreakawayOk=$true } }
        Assert (Test-LocalProcessInKillOnCloseJob) 'Innermost SILENT_BREAKAWAY_OK only breaks one Job layer and must still trigger detached launch against outer KILL_ON_JOB_CLOSE Jobs.'
        function Get-LocalProcessJobInfo { [pscustomobject]@{ InJob=$false; QueryOk=$false; LimitFlags=0x0; KillOnClose=$false; BreakawayOk=$false; SilentBreakawayOk=$false } }
        Assert (-not (Test-LocalProcessInKillOnCloseJob)) 'Process outside any Job must stay direct.'
    } finally {
        Set-Item -Path Function:\Get-LocalProcessJobInfo -Value $savedJobProbeFn
    }

    $guardInstall = Join-Path $OutputDirectory 'guard-install'
    New-Item -ItemType Directory -Path $guardInstall -Force | Out-Null
    $validLauncher = Join-Path $guardInstall 'AsterhandLauncher.exe'
    $otherExe = Join-Path $guardInstall 'evil.exe'
    $outsideLauncher = Join-Path $OutputDirectory 'AsterhandLauncher.exe'
    Set-Content -LiteralPath $validLauncher -Value 'stub' -Encoding ascii
    Set-Content -LiteralPath $otherExe -Value 'stub' -Encoding ascii
    Set-Content -LiteralPath $outsideLauncher -Value 'stub' -Encoding ascii
    $okQuiet = Assert-LocalDetachedLauncherTarget $guardInstall $validLauncher '--quiet'
    Assert ($okQuiet.arguments -eq '--quiet') 'Expected --quiet accepted.'
    $okNoBrowser = Assert-LocalDetachedLauncherTarget $guardInstall $validLauncher '--quiet --no-browser'
    Assert ($okNoBrowser.arguments -eq '--quiet --no-browser') 'Expected --quiet --no-browser accepted.'
    Expect-Failure { Assert-LocalDetachedLauncherTarget $guardInstall $otherExe '--quiet' } 'only permits'
    Expect-Failure { Assert-LocalDetachedLauncherTarget $guardInstall $outsideLauncher '--quiet' } 'only permits'
    Expect-Failure { Assert-LocalDetachedLauncherTarget $guardInstall $validLauncher '--quiet --arbitrary' } 'Unsupported detached launcher arguments'
    $junctionInstall = Join-Path $OutputDirectory 'junction-install'
    $null = New-Item -ItemType Junction -Path $junctionInstall -Target $guardInstall
    Expect-Failure { Assert-LocalDetachedLauncherTarget $junctionInstall (Join-Path $junctionInstall 'AsterhandLauncher.exe') '--quiet' } 'reparse-point installation directory'

    # End-to-end install-local detached launch contract with stubbed local-detached-launch.ps1 helper.
    $detachedFixture = Join-Path $OutputDirectory 'detached-fixture'
    Copy-Item -LiteralPath $fixture -Destination $detachedFixture -Recurse
    $detachedTarget = Join-Path $OutputDirectory 'detached-program'
    $detachedCache = Join-Path $OutputDirectory 'detached-cache'
    Set-Content -LiteralPath (Join-Path $detachedFixture 'scripts\local-detached-launch.ps1') -Encoding utf8 -Value @'
function Get-LocalProcessJobInfo { return [pscustomobject]@{ InJob=$true; QueryOk=$true; LimitFlags=0x2800; KillOnClose=$true; BreakawayOk=$true; SilentBreakawayOk=$false } }
function Test-LocalProcessInKillOnCloseJob { return $true }
function Test-LocalDesktopShellAvailable { return $true }
function Resolve-LocalLaunchMode([string]$RequestedMode, [bool]$InKillOnCloseJob, [bool]$DesktopShellAvailable, [bool]$InAnyJob = $false) {
    if ($RequestedMode -eq 'Direct') { return [pscustomobject]@{ mode='direct'; reason='explicit_direct'; warning='' } }
    if ($RequestedMode -eq 'Detached') { return [pscustomobject]@{ mode='detached'; reason='explicit_detached'; warning='' } }
    return [pscustomobject]@{ mode='detached'; reason='managed_job_detected'; warning='' }
}
function Start-LocalInstalledNode {
    param([Parameter(Mandatory)][string]$InstallDir, [Parameter(Mandatory)][string]$ExpectedSourceDigest, [ValidateSet('direct','detached')][string]$LaunchMode='detached', [switch]$AutoSelected, [switch]$NoBrowser, [Parameter(Mandatory)][string]$DevToolPath)
    if ($DevToolPath -ne $env:ASTERHAND_DEV_TOOL) { throw 'Detached launch lost its selected devtool.' }
    $txLock = Join-Path $InstallDir '.local-install.lock'
    $lockBusy = $false
    try { $p = [IO.File]::Open($txLock, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None); $p.Dispose() } catch { $lockBusy = $true }
    if (-not $lockBusy) { throw 'Expected .local-install.lock to remain held during Start-LocalInstalledNode.' }
    @{ install=$InstallDir; digest=$ExpectedSourceDigest; launch_mode=$LaunchMode; auto_selected=[bool]$AutoSelected; no_browser=[bool]$NoBrowser; tx_lock_held=$lockBusy } | ConvertTo-Json | Set-Content (Join-Path (Split-Path -Parent $PSScriptRoot) 'detached-start.json')
}
'@
    & (Join-Path $detachedFixture 'scripts\install-local.ps1') -Go (Join-Path $detachedFixture 'compiler.ps1') -InstallDir $detachedTarget -CacheDir $detachedCache -Firewall Skip -NoBrowser
    $detInv = Get-Content (Join-Path $detachedFixture 'invocation.json') -Raw | ConvertFrom-Json
    $detStart = Get-Content (Join-Path $detachedFixture 'detached-start.json') -Raw | ConvertFrom-Json
    Assert (-not $detInv.start) 'install.ps1 must receive StartAfterInstall=$false when detached launch handles startup.'
    Assert ($detStart.launch_mode -eq 'detached' -and $detStart.no_browser -and $detStart.tx_lock_held) 'Detached start did not preserve launch_mode, NoBrowser, or .local-install.lock.'
    $detRuns = @(Get-ChildItem -LiteralPath (Join-Path $detachedCache 'runs') -Directory)
    Assert ($detRuns.Count -eq 1) 'Expected single detached run record.'
    $detTimings = Get-Content -LiteralPath (Join-Path $detRuns[0].FullName 'timings.json') -Raw | ConvertFrom-Json
    Assert ($detTimings.launch_mode -eq 'detached' -and $detTimings.launch_reason -eq 'managed_job_detected') 'timings.json did not record detached launch metadata.'
    Assert ($detStart.auto_selected) 'Auto must pass automatic selection to detached verification.'
    & (Join-Path $detachedFixture 'scripts\install-local.ps1') -Go (Join-Path $detachedFixture 'compiler.ps1') -InstallDir $detachedTarget -CacheDir $detachedCache -Firewall Skip -LaunchMode Detached
    $explicitStart = Get-Content (Join-Path $detachedFixture 'detached-start.json') -Raw | ConvertFrom-Json
    Assert ($explicitStart.launch_mode -eq 'detached' -and -not $explicitStart.auto_selected) 'Explicit Detached must keep strict Job verification.'
    $checks.Add('detached-launch-mode-matrix-target-guard-and-lock-contract')

    # Local Tailscale firewall plan matrix and pre-start sync ordering contract.
    . (Join-Path $repo 'scripts\local-firewall.ps1')
    $fwSkip = Resolve-LocalFirewallPlan -RequestedMode 'Skip' -TailscaleInstalled $true
    Assert ($fwSkip.action -eq 'skip' -and $fwSkip.reason -eq 'explicit_skip') 'Explicit Skip must skip firewall sync.'
    $fwAutoNoTs = Resolve-LocalFirewallPlan -RequestedMode 'Auto' -TailscaleInstalled $false
    Assert ($fwAutoNoTs.action -eq 'skip' -and $fwAutoNoTs.reason -eq 'tailscale_not_installed') 'Auto without Tailscale must skip firewall sync.'
    $fwAutoSkipTs = Resolve-LocalFirewallPlan -RequestedMode 'Auto' -SkipTailscale $true -TailscaleInstalled $true
    Assert ($fwAutoSkipTs.action -eq 'skip' -and $fwAutoSkipTs.reason -eq 'skip_tailscale') 'Auto with -SkipTailscale must skip firewall sync.'
    $fwAutoTs = Resolve-LocalFirewallPlan -RequestedMode 'Auto' -TailscaleInstalled $true
    Assert ($fwAutoTs.action -eq 'apply' -and $fwAutoTs.reason -eq 'tailscale_installed' -and -not $fwAutoTs.strict) 'Auto with Tailscale installed must plan non-strict apply.'
    $fwAutoInstallTs = Resolve-LocalFirewallPlan -RequestedMode 'Auto' -TailscaleInstalled $false -InstallTailscale $true
    Assert ($fwAutoInstallTs.action -eq 'apply' -and $fwAutoInstallTs.reason -eq 'install_tailscale_requested' -and -not $fwAutoInstallTs.strict) 'Auto with -InstallTailscale must plan non-strict apply.'
    $fwApply = Resolve-LocalFirewallPlan -RequestedMode 'Apply' -SkipTailscale $true -TailscaleInstalled $false
    Assert ($fwApply.action -eq 'apply' -and $fwApply.reason -eq 'explicit_apply' -and $fwApply.strict) 'Explicit Apply must plan strict apply.'

    # Invoke-LocalTailscaleFirewallSync exit-code handling (0=already_active, 2=conflict without UAC, 1->2=applied_with_conflicts, 1->0=applied).
    $fwSyncDir = Join-Path $OutputDirectory 'firewall-sync-unit'
    New-Item -ItemType Directory -Path $fwSyncDir -Force | Out-Null
    Set-Content -LiteralPath (Join-Path $fwSyncDir 'installation.json') -Value '{"schema":1}' -Encoding utf8
    $fwStubScript = Join-Path $fwSyncDir 'configure-firewall.ps1'
    $fwStubCalls = Join-Path $fwSyncDir 'stub-calls.txt'
    Set-Content -LiteralPath $fwStubScript -Encoding utf8 -Value @'
param([switch]$Check, [switch]$NoPrompt)
$dir = $PSScriptRoot
$mode = (Get-Content -LiteralPath (Join-Path $dir 'stub-mode.txt') -Raw).Trim()
if ($Check) {
    Add-Content -LiteralPath (Join-Path $dir 'stub-calls.txt') 'check'
    switch ($mode) {
        'clean' { exit 0 }
        'check-conflict' { exit 2 }
        default { exit 1 }
    }
}
if ($NoPrompt) {
    Add-Content -LiteralPath (Join-Path $dir 'stub-calls.txt') 'noprompt'
    if ($mode -eq 'apply-conflict') { exit 2 }
    exit 0
}
'@
    Set-Content -LiteralPath (Join-Path $fwSyncDir 'stub-mode.txt') -Value 'clean' -Encoding utf8
    $resClean = Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwAutoTs
    Assert ($resClean.status -eq 'already_active' -and (@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check') 'Clean check=0 must return already_active without calling -NoPrompt.'

    Remove-Item -LiteralPath $fwStubCalls -Force
    Set-Content -LiteralPath (Join-Path $fwSyncDir 'stub-mode.txt') -Value 'check-conflict' -Encoding utf8
    $resCheckConflictAuto = Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwAutoTs -WarningAction SilentlyContinue
    Assert ($resCheckConflictAuto.status -eq 'conflict' -and (@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check') 'Auto mode with check=2 must skip -NoPrompt/UAC and return conflict.'
    Remove-Item -LiteralPath $fwStubCalls -Force
    Expect-Failure { Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwApply } 'conflicting non-installer inbound Block'
    Assert ((@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check') 'Strict Apply with check=2 must fail without calling -NoPrompt/UAC.'

    Remove-Item -LiteralPath $fwStubCalls -Force
    Set-Content -LiteralPath (Join-Path $fwSyncDir 'stub-mode.txt') -Value 'apply-conflict' -Encoding utf8
    $resApplyConflictAuto = Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwAutoTs -WarningAction SilentlyContinue
    Assert ($resApplyConflictAuto.status -eq 'applied_with_conflicts' -and (@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check,noprompt') 'Auto mode with check=1 and apply=2 must update allow rule and return applied_with_conflicts.'
    Remove-Item -LiteralPath $fwStubCalls -Force
    Expect-Failure { Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwApply } 'conflicting non-installer inbound Block'
    Assert ((@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check,noprompt') 'Strict Apply with check=1 and apply=2 must update allow rule then fail on remaining external conflict.'

    Remove-Item -LiteralPath $fwStubCalls -Force
    Set-Content -LiteralPath (Join-Path $fwSyncDir 'stub-mode.txt') -Value 'apply-clean' -Encoding utf8
    $resApplyClean = Invoke-LocalTailscaleFirewallSync -InstallDir $fwSyncDir -Plan $fwApply
    Assert ($resApplyClean.status -eq 'applied' -and (@(Get-Content -LiteralPath $fwStubCalls) -join ',') -eq 'check,noprompt') 'Clean check=1 -> apply=0 must return applied.'

    $fwFixture = Join-Path $OutputDirectory 'firewall-fixture'
    Copy-Item -LiteralPath $detachedFixture -Destination $fwFixture -Recurse
    $fwTarget = Join-Path $OutputDirectory 'firewall-program'
    $fwCache = Join-Path $OutputDirectory 'firewall-cache'
    $fwEvents = Join-Path $fwFixture 'events.log'
    # Direct launch mode + simulated Tailscale installed: firewall sync runs after install.ps1 activation and before Start-LocalInstalledNode.
    Set-Content -LiteralPath (Join-Path $fwFixture 'scripts\local-detached-launch.ps1') -Encoding utf8 -Value @'
function Get-LocalProcessJobInfo { return [pscustomobject]@{ InJob=$false; QueryOk=$true; LimitFlags=0; KillOnClose=$false; BreakawayOk=$false; SilentBreakawayOk=$false } }
function Test-LocalProcessInKillOnCloseJob { return $false }
function Test-LocalDesktopShellAvailable { return $true }
function Resolve-LocalLaunchMode([string]$RequestedMode, [bool]$InKillOnCloseJob, [bool]$DesktopShellAvailable, [bool]$InAnyJob = $false) {
    return [pscustomobject]@{ mode='direct'; reason='not_in_managed_job'; warning='' }
}
function Start-LocalInstalledNode {
    param([Parameter(Mandatory)][string]$InstallDir, [Parameter(Mandatory)][string]$ExpectedSourceDigest, [ValidateSet('direct','detached')][string]$LaunchMode='direct', [switch]$AutoSelected, [switch]$NoBrowser, [Parameter(Mandatory)][string]$DevToolPath)
    if ($AutoSelected) { throw 'Direct launch must not opt into desktop Job verification.' }
    if ($DevToolPath -ne $env:ASTERHAND_DEV_TOOL) { throw 'Direct launch lost its selected devtool.' }
    Add-Content -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'events.log') "start:$LaunchMode"
}
'@
    Set-Content -LiteralPath (Join-Path $fwFixture 'scripts\local-firewall.ps1') -Encoding utf8 -Value @'
function Test-LocalTailscaleInstalled { return $true }
function Resolve-LocalFirewallPlan {
    param([string]$RequestedMode='Auto', [bool]$SkipTailscale=$false, [bool]$TailscaleInstalled=$false, [bool]$InstallTailscale=$false)
    if ($RequestedMode -eq 'Skip' -or ($RequestedMode -eq 'Auto' -and $SkipTailscale)) { return [pscustomobject]@{ action='skip'; reason='skipped'; strict=$false } }
    return [pscustomobject]@{ action='apply'; reason='tailscale_installed'; strict=($RequestedMode -eq 'Apply') }
}
function Invoke-LocalTailscaleFirewallSync {
    param([Parameter(Mandatory)][string]$InstallDir, [Parameter(Mandatory)]$Plan)
    $root = Split-Path -Parent $PSScriptRoot
    Add-Content -LiteralPath (Join-Path $root 'events.log') "firewall:$($Plan.strict)"
    if (Test-Path -LiteralPath (Join-Path $root 'fail-firewall')) {
        if ($Plan.strict) { throw 'Synthetic UAC cancelled.' }
        Write-Warning 'Synthetic Auto UAC warning.'
        return [pscustomobject]@{ status='failed'; reason=$Plan.reason; error='Synthetic UAC cancelled.' }
    }
    return [pscustomobject]@{ status='applied'; reason=$Plan.reason; error='' }
}
'@
    & (Join-Path $fwFixture 'scripts\install-local.ps1') -Go (Join-Path $fwFixture 'compiler.ps1') -InstallDir $fwTarget -CacheDir $fwCache -LaunchMode Direct
    $fwInv = Get-Content (Join-Path $fwFixture 'invocation.json') -Raw | ConvertFrom-Json
    Assert (-not $fwInv.start) 'install.ps1 must receive StartAfterInstall=$false when pre-start firewall sync is planned.'
    $events = @(Get-Content -LiteralPath $fwEvents)
    Assert ($events.Count -eq 2 -and $events[0] -eq 'firewall:False' -and $events[1] -eq 'start:direct') "Expected firewall before start, got: $($events -join ', ')"
    $fwRun = @(Get-ChildItem -LiteralPath (Join-Path $fwCache 'runs') -Directory | Sort-Object Name | Select-Object -Last 1)[0]
    $fwTimings = Get-Content -LiteralPath (Join-Path $fwRun.FullName 'timings.json') -Raw | ConvertFrom-Json
    Assert ($fwTimings.firewall_mode -eq 'auto' -and $fwTimings.firewall_status -eq 'applied') 'timings.json did not record applied firewall sync.'

    # Auto mode warns and still starts node on firewall failure; Apply mode fails hard before starting node.
    $beforeAutoFailRuns = @(Get-ChildItem -LiteralPath (Join-Path $fwCache 'runs') -Directory | ForEach-Object { $_.Name })
    Set-Content -LiteralPath (Join-Path $fwFixture 'fail-firewall') -Value '1' -Encoding utf8
    Remove-Item -LiteralPath $fwEvents -Force
    & (Join-Path $fwFixture 'scripts\install-local.ps1') -Go (Join-Path $fwFixture 'compiler.ps1') -InstallDir $fwTarget -CacheDir $fwCache -LaunchMode Direct -Firewall Auto -WarningAction SilentlyContinue
    $eventsAutoFail = @(Get-Content -LiteralPath $fwEvents)
    Assert ($eventsAutoFail.Count -eq 2 -and $eventsAutoFail[0] -eq 'firewall:False' -and $eventsAutoFail[1] -eq 'start:direct') 'Auto mode firewall failure must still start installed node.'
    $fwRunAutoFail = @(Get-ChildItem -LiteralPath (Join-Path $fwCache 'runs') -Directory | Where-Object { $beforeAutoFailRuns -notcontains $_.Name })
    Assert ($fwRunAutoFail.Count -eq 1) 'Expected one new run record for Auto firewall failure.'
    $fwTimingsAutoFail = Get-Content -LiteralPath (Join-Path $fwRunAutoFail[0].FullName 'timings.json') -Raw | ConvertFrom-Json
    Assert ($fwTimingsAutoFail.firewall_status -eq 'failed' -and $fwTimingsAutoFail.firewall_error -match 'Synthetic UAC cancelled') 'Auto failure must record firewall_status=failed and error.'

    Remove-Item -LiteralPath $fwEvents -Force
    $retentionLog = Join-Path $fwFixture 'retention-calls.txt'
    $completed = @(Get-Content -LiteralPath $retentionLog).Count
    Expect-Failure { & (Join-Path $fwFixture 'scripts\install-local.ps1') -Go (Join-Path $fwFixture 'compiler.ps1') -InstallDir $fwTarget -CacheDir $fwCache -LaunchMode Direct -Firewall Apply } 'Synthetic UAC cancelled'
    $eventsStrictFail = @(Get-Content -LiteralPath $fwEvents)
    Assert ($eventsStrictFail.Count -eq 1 -and $eventsStrictFail[0] -eq 'firewall:True') 'Strict Apply failure must abort before starting node.'
    Assert (@(Get-Content -LiteralPath $retentionLog).Count -eq $completed) 'Failed verification must not reach retention.'
    $checks.Add('local-firewall-plan-prestart-order-auto-fallback-and-apply-strictness')

    # Thin Go bootstrapper regression matrix (R1 P1-02..P1-05 & R2 P1-01..03, P2-01).
    Invoke-DevToolBootstrapperMatrix -RepoRoot $repo -FixtureRoot $fixture -OutputDirectory $OutputDirectory -SharedCache $sharedCache
    $checks.Add('thin-go-bootstrapper-r1-r2-full-matrix')

    & (Join-Path $PSScriptRoot 'test-configure-firewall.ps1') -OutputDirectory (Join-Path $OutputDirectory 'configure-firewall')
    $checks.Add('configure-firewall-script-compliance-and-conflict-reporting')

    & (Join-Path $PSScriptRoot 'test-installer-bootstrap.ps1') -OutputDirectory (Join-Path $OutputDirectory 'bootstrap')
    $checks.Add('readme-and-guide-one-line-bootstrap-and-parameters')
    $report.status = 'passed'
} catch { $report.status='failed'; $report.error=$_.Exception.Message; throw }
finally {
    $env:APPDATA = $savedAppData
    $env:ASTERHAND_LOCAL_CACHE_DIR = $savedCacheEnv
    $env:ASTERHAND_DEV_TOOL = $savedDevToolEnv
    Write-TestReport -Report $report -Path (Join-Path $OutputDirectory 'local-entry.json') -Depth 6
}
Write-Host "Local entry regression passed: $($checks.Count) checks."
