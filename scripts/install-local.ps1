#requires -Version 7.0
[CmdletBinding()]
param(
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\Asterhand'),
    [string]$DataDir,
    [string]$CacheDir,
    [string]$PreparedPath,
    [string]$Go,
    [ValidateSet('Fast','Full')][string]$Mode = 'Fast',
    [switch]$RepairDependencies,
    [ValidateSet('Auto','Create','Skip','Keep')][string]$DesktopShortcut = 'Auto',
    [ValidateSet('Auto','Apply','Skip')][string]$Firewall = 'Auto',
    [ValidateSet('Auto','Direct','Detached')][string]$LaunchMode = 'Auto',
    [Alias('NoWindow')][switch]$NoBrowser,
    [switch]$NoLivePanel,
    [switch]$SkipTailscale,
    [switch]$InstallTailscale
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (-not $IsWindows) { throw 'Local installation requires a Windows build host.' }
if ($InstallTailscale -and $SkipTailscale) { throw 'InstallTailscale and SkipTailscale cannot be combined.' }
if ($RepairDependencies -and $PreparedPath) { throw 'RepairDependencies cannot be combined with PreparedPath.' }
$repo = Split-Path -Parent $PSScriptRoot
foreach ($helper in @('dependency-tools.ps1','release-prepare.ps1','build-progress.ps1','local-dev-tool.ps1','local-build-cache.ps1','local-runtime-cache.ps1','local-detached-launch.ps1','local-firewall.ps1')) { . (Join-Path $PSScriptRoot $helper) }
$resolveFs = {
    param([string]$InputPath, [string]$Label)
    $prov = $null; $drv = $null
    $res = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($InputPath, [ref]$prov, [ref]$drv)
    if ($prov.Name -ne 'FileSystem') { throw "$Label must use the FileSystem provider." }
    return $res
}
$resolvedInstall = & $resolveFs $InstallDir 'InstallDir'
$resolvedData = if ($PSBoundParameters.ContainsKey('DataDir') -and $DataDir) { & $resolveFs $DataDir 'DataDir' } else { '' }
$explicitCacheSpecified = $PSBoundParameters.ContainsKey('CacheDir')
$preCache = Resolve-BootstrapCacheTarget -ExplicitCacheDir $CacheDir -ExplicitSpecified:$explicitCacheSpecified
$workspace = $preCache.path
$allowLegacyImport = [bool]$preCache.is_default
$tempBootstrapDir = ''
$tempBootstrapTool = ''
$needsPostLockDevToolBuild = $false
$cachedToolTarget = ''

# Never write into the target/default cache before validating separation and acquiring .run.lock.
try {
    if (-not [string]::IsNullOrWhiteSpace($env:ASTERHAND_DEV_TOOL) -and (Test-ValidNativeDevToolBinary $env:ASTERHAND_DEV_TOOL)) {
        $script:AsterhandDevToolSessionPath = [IO.Path]::GetFullPath($env:ASTERHAND_DEV_TOOL)
    } else {
        $cachedToolTarget = Get-AsterhandDevToolCachedPath $repo $workspace
        Assert-AsterhandDevToolNoReparse $cachedToolTarget
        if (Test-ValidNativeDevToolBinary $cachedToolTarget) {
            $script:AsterhandDevToolSessionPath = $cachedToolTarget
        } else {
            Assert-BootstrapCacheSeparatePrecheck $workspace $repo $resolvedInstall $resolvedData
            $localGo = Find-BootstrapLocalGo -RepositoryRoot $repo -CacheRoot $workspace -ExplicitGo $Go
            if ($null -ne $localGo) {
                $tempBootstrapDir = Join-Path ([IO.Path]::GetTempPath()) ('asterhand-dev-bootstrap-' + [guid]::NewGuid().ToString('N'))
                $tempBootstrapTool = Resolve-AsterhandDevTool -RepositoryRoot $repo -CacheDir $CacheDir -CacheDirSpecified:$explicitCacheSpecified -Go $Go -NoPublish -TempOutputDir $tempBootstrapDir
                $script:AsterhandDevToolSessionPath = $tempBootstrapTool
            } else {
                # True cold-start (no local Go yet): defer Go download/legacy import + devtool compile until inside .run.lock + Start-Transcript.
                $needsPostLockDevToolBuild = $true
            }
        }
    }
    if (-not $needsPostLockDevToolBuild) {
        $cacheInfo = Resolve-LocalBuildCacheDir $CacheDir -ExplicitSpecified:$explicitCacheSpecified
        $workspace = $cacheInfo.path
        $allowLegacyImport = [bool]$cacheInfo.is_default
        Assert-LocalBuildCacheSeparate $workspace $repo $resolvedInstall $resolvedData
    }
} catch {
    if ($tempBootstrapDir) { Remove-BootstrapTempDirectory $tempBootstrapDir }
    throw
}
[IO.Directory]::CreateDirectory($workspace) | Out-Null
$guard = $null
$installTxGuard = $null
$transcribing = $false
$savedCache = $env:GOCACHE
$savedModCache = $env:GOMODCACHE
$savedOutputEncoding = [Console]::OutputEncoding
$savedPipeEncoding = $OutputEncoding
$stages = [Collections.Generic.List[object]]::new()
$report = [ordered]@{status='running';mode=$Mode;cache_dir=$workspace;stages=$stages;runtime_reused=$false;application_reused=$false;launch_mode=$LaunchMode.ToLowerInvariant();launch_reason='';firewall_mode=$Firewall.ToLowerInvariant();firewall_status='pending';firewall_reason='';firewall_error=''}

function Measure-LocalStage([string]$Name, [scriptblock]$Action) {
    Write-Host "[stage] $Name"
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $status = 'failed'
    try { & $Action; $status = 'passed' }
    finally {
        $stages.Add(@{name=$Name;status=$status;seconds=[math]::Round($watch.Elapsed.TotalSeconds,3)})
        Write-Host ("[{0}] {1}: {2:n1}s" -f $status, $Name, $watch.Elapsed.TotalSeconds)
    }
}

function Get-LocalGo($Catalog) {
    if ($Go) {
        $available = Get-Command $Go -ErrorAction Stop
        if (Test-LocalGoVersion $available.Source $Catalog.go.version) { return $available.Source }
        throw 'Explicit Go compiler version mismatch.'
    }
    $sharedExe = Test-LocalGoToolchain $workspace $Catalog
    if ($sharedExe) { return $sharedExe }
    $available = Get-Command go -ErrorAction SilentlyContinue
    if ($available -and (Test-LocalGoVersion $available.Source $Catalog.go.version)) { return $available.Source }
    if ($allowLegacyImport) {
        $imported = Import-LegacyLocalGo $Catalog $workspace $legacyRoots
        if ($imported) { return $imported }
    }
    $toolchainParent = Assert-LocalCacheSubpath $workspace 'toolchains/go' 'Directory'
    $sharedDir = Assert-LocalCacheSubpath $workspace ('toolchains/go/' + $Catalog.go.version) 'Directory'
    [IO.Directory]::CreateDirectory($toolchainParent) | Out-Null
    $staging = Join-Path $toolchainParent ('.preparing-' + $Catalog.go.version + '-' + [guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($staging) | Out-Null
    try {
        Invoke-BuildProcess 'Prepare pinned Go compiler' (Join-Path $PSHOME 'pwsh.exe') @('-NoProfile','-File',(Join-Path $PSScriptRoot 'prepare-local-go.ps1'),'-Workspace',$staging)
        $stagedExe = Join-Path $staging 'toolchain/go/bin/go.exe'
        if (-not (Test-LocalGoVersion $stagedExe $Catalog.go.version)) { throw 'Prepared Go compiler failed version check.' }
        Write-LocalGoToolchainReceipt $staging $Catalog
        if (Test-Path -LiteralPath $sharedDir) { Remove-LocalCacheTree $sharedDir $toolchainParent }
        [IO.Directory]::Move($staging, $sharedDir)
        $staging = $null
        return (Join-Path $sharedDir 'toolchain/go/bin/go.exe')
    } finally {
        if ($staging -and (Test-Path -LiteralPath $staging)) {
            try { Remove-LocalCacheTree $staging $toolchainParent } catch { }
        }
    }
}

function Find-LocalPackage([string]$Source) {
    $recordPath = Join-Path $repo 'out/latest-build.json'
    if (-not (Test-Path -LiteralPath $recordPath)) { return $null }
    try {
        $record = Get-Content -LiteralPath $recordPath -Raw | ConvertFrom-Json
        if ($record.schema -ne 1 -or $record.source_sha256 -ne $Source) { return $null }
        $manifest = Get-Content -LiteralPath $record.manifest -Raw | ConvertFrom-Json
        if ($manifest.schema -ne 1 -or $manifest.source_sha256 -ne $Source) { return $null }
        $packages = @($manifest.packages | Where-Object { $_.os -eq 'windows' -and $_.arch -eq 'amd64' })
        if ($packages.Count -ne 1 -or $packages[0].file -notmatch '^asterhand-[A-Za-z0-9.-]+-windows-amd64\.zip$') { return $null }
        $path = Join-Path (Split-Path -Parent $record.manifest) $packages[0].file
        if ((Get-Item -LiteralPath $path).Length -ne $packages[0].size -or (Get-FileHash -LiteralPath $path).Hash -ne $packages[0].sha256) { return $null }
        return Split-Path -Parent $record.manifest
    } catch { Write-Host 'Recorded full package is unavailable; rebuilding.'; return $null }
}

try {
    $utf8 = [Text.UTF8Encoding]::new($false)
    [Console]::OutputEncoding = $utf8
    $OutputEncoding = $utf8
    $runLockPath = if ($needsPostLockDevToolBuild) {
        $p = Join-Path $workspace '.run.lock'
        Assert-AsterhandDevToolNoReparse $p
        $p
    } else {
        Assert-LocalCacheSubpath $workspace '.run.lock' 'File'
    }
    try { $guard = [IO.File]::Open($runLockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None) }
    catch { throw 'Another local build/install is running. Wait for it to finish.' }
    $runsRoot = if ($needsPostLockDevToolBuild) {
        $p = Join-Path $workspace 'runs'
        Assert-AsterhandDevToolNoReparse $p
        $p
    } else {
        Assert-LocalCacheSubpath $workspace 'runs' 'Directory'
    }
    $run = Join-Path $runsRoot ((Get-Date -Format 'yyyyMMdd-HHmmss')+'-'+[guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($run) | Out-Null
    Start-Transcript -LiteralPath (Join-Path $run 'install.log') | Out-Null
    $transcribing = $true
    $total = [Diagnostics.Stopwatch]::StartNew()
    Write-Host "Using shared local build cache: $workspace"
    if ($needsPostLockDevToolBuild) {
        $builtTool = Measure-LocalStage 'Bootstrap developer tool' {
            Resolve-AsterhandDevTool -RepositoryRoot $repo -CacheDir $CacheDir -CacheDirSpecified:$explicitCacheSpecified -Go $Go
        }
        $script:AsterhandDevToolSessionPath = $builtTool
        $cacheInfo = Resolve-LocalBuildCacheDir $CacheDir -ExplicitSpecified:$explicitCacheSpecified
        $workspace = $cacheInfo.path
        $allowLegacyImport = [bool]$cacheInfo.is_default
        Assert-LocalBuildCacheSeparate $workspace $repo $resolvedInstall $resolvedData
    } elseif ($tempBootstrapTool -and $cachedToolTarget) {
        $publishedTool = Publish-AsterhandDevToolBinary $tempBootstrapTool $cachedToolTarget
        $script:AsterhandDevToolSessionPath = $publishedTool
    }
    $legacyRoots = if ($allowLegacyImport) { Resolve-LegacyRepositoryRoots $repo } else { @() }
    if (-not $env:GOCACHE) {
        $sharedGoBuild = Assert-LocalCacheSubpath $workspace 'go-build' 'Directory'
        if ($allowLegacyImport) { $null = Import-LegacyGoCache $workspace 'go-build' 'out/cache/go-build' $legacyRoots 'Go build cache' }
        $env:GOCACHE = $sharedGoBuild
    }
    if (-not $env:GOMODCACHE) {
        $sharedGoModules = Assert-LocalCacheSubpath $workspace 'go-modules' 'Directory'
        if ($allowLegacyImport) { $null = Import-LegacyGoCache $workspace 'go-modules' 'out/cache/go-modules' $legacyRoots 'Go module cache' }
        $env:GOMODCACHE = $sharedGoModules
    }
    $source = Measure-LocalStage 'Check current source' { Get-SourceFingerprint $repo }
    $report.source_sha256 = $source
    $jobInfo = Get-LocalProcessJobInfo
    $inKillOnCloseJob = Test-LocalProcessInKillOnCloseJob
    $desktopShellAvailable = if ($LaunchMode -eq 'Detached' -or ($LaunchMode -eq 'Auto' -and $inKillOnCloseJob)) { Test-LocalDesktopShellAvailable } else { $false }
    try {
        $launchPlan = Resolve-LocalLaunchMode $LaunchMode $inKillOnCloseJob $desktopShellAvailable ([bool]$jobInfo.InJob)
    } catch {
        $report.launch_reason = 'desktop_shell_unavailable_error'
        throw
    }
    $report.launch_mode = $launchPlan.mode
    $report.launch_reason = $launchPlan.reason
    $autoDetached = $LaunchMode -eq 'Auto' -and $launchPlan.mode -eq 'detached'
    if ($launchPlan.warning) { Write-Warning $launchPlan.warning }
    $firewallPlan = Resolve-LocalFirewallPlan -RequestedMode $Firewall -SkipTailscale:([bool]$SkipTailscale) -TailscaleInstalled:(Test-LocalTailscaleInstalled) -InstallTailscale:([bool]$InstallTailscale)
    $report.firewall_reason = $firewallPlan.reason
    $useExternalStart = ($launchPlan.mode -eq 'detached') -or [bool]$NoBrowser -or ($firewallPlan.action -eq 'apply')
    $parameters = @{InstallDir=$InstallDir;DesktopShortcut=$DesktopShortcut;StopRunning=$true;StartAfterInstall=(-not $useExternalStart);SkipTailscale=[bool]$SkipTailscale;ExpectedSourceDigest=$source}
    if ($InstallTailscale) { $parameters.InstallTailscale = $true }
    if ($PSBoundParameters.ContainsKey('DataDir')) { $parameters.DataDir = $DataDir }
    $initialize = @{InstallDir=$InstallDir;InitializeLocalCache=$true}
    if ($PSBoundParameters.ContainsKey('DataDir')) { $initialize.DataDir = $DataDir }
    $program = $null
    if ($Mode -eq 'Fast') {
        $catalog = Read-DependencyCatalog (Join-Path $repo 'packaging/dependencies.json')
        $builderGo = Measure-LocalStage 'Resolve pinned compiler' { Get-LocalGo $catalog }
        $program = & (Join-Path $repo 'install.ps1') @initialize
        $runtime = Measure-LocalStage 'Resolve installed runtime' {
            Get-LocalInstalledRuntime $repo $workspace $program $builderGo $PreparedPath -Repair:$RepairDependencies
        }
        $report.runtime_reused = $runtime.reused
        $application = Find-LocalApplication $workspace $source $runtime.key
        if ($application) { $report.application_reused=$true; Write-Host 'Application cache hit: skipping compilation.' }
        else {
            $appsRoot = Assert-LocalCacheSubpath $workspace 'applications' 'Directory'
            [IO.Directory]::CreateDirectory($appsRoot) | Out-Null
            $stagingApp = Join-Path $appsRoot ('.staging-' + [guid]::NewGuid().ToString('N'))
            $targetApp = Get-ManagedLocalApplicationDir $workspace ($source + '-' + $runtime.key)
            Measure-LocalStage 'Build current application' {
                try {
                    Invoke-BuildProcess 'Application assembly' (Join-Path $PSHOME 'pwsh.exe') @('-NoProfile','-File',(Join-Path $PSScriptRoot 'build-application.ps1'),'-Go',$builderGo,'-Node',(Join-Path $runtime.directory 'node/node.exe'),'-OutputDirectory',$stagingApp,'-SourceDigest',$source)
                    New-LocalApplicationReceipt $stagingApp $source $runtime.key
                    if (Test-Path -LiteralPath $targetApp) { Remove-LocalCacheTree $targetApp $appsRoot }
                    Publish-LocalApplicationDirectory $stagingApp $targetApp
                    $stagingApp = $null
                    Save-LocalApplication $workspace $targetApp
                } finally {
                    if ($stagingApp -and (Test-Path -LiteralPath $stagingApp)) {
                        try { Remove-LocalCacheTree $stagingApp $appsRoot } catch { }
                    }
                }
            }
            $application = $targetApp
        }
        # app-find and app-receipt verify the management host against this build before activation.
        $managementHost = Get-Content -LiteralPath (Join-Path $application 'management-host.json') -Raw | ConvertFrom-Json
        $report.management_host_sha256 = $managementHost.sha256
        $parameters.LocalBuildPath = $application
        $parameters.LocalRuntimePath = $runtime.directory
        $sourceFingerprint = ${function:Get-SourceFingerprint}
        $parameters.BeforeLocalActivation = {
            if ((& $sourceFingerprint $repo) -ne $source) { throw 'Source changed before activation; retry with current source.' }
        }.GetNewClosure()
    } else {
        $packageDirectory = if (-not $RepairDependencies -and -not $PreparedPath) { Find-LocalPackage $source } else { $null }
        if ($packageDirectory) { $report.application_reused=$true; Write-Host 'Full package cache hit: skipping build.' }
        else {
            $catalog = Read-DependencyCatalog (Join-Path $repo 'packaging/dependencies.json')
            $builderGo = Measure-LocalStage 'Resolve pinned compiler' { Get-LocalGo $catalog }
            $prepared = Measure-LocalStage 'Prepare full package dependencies' { Get-LocalPreparedDependencies $repo $workspace $builderGo $PreparedPath -Fresh:$RepairDependencies }
            $packageDirectory = Join-Path $run 'package'
            Measure-LocalStage 'Build full release package' {
                Invoke-BuildProcess 'Complete package build' (Join-Path $PSHOME 'pwsh.exe') @('-NoProfile','-File',(Join-Path $PSScriptRoot 'build.ps1'),'-Go',$builderGo,'-NodeDistribution',$prepared.node_distribution,'-RuntimeRoot',$prepared.runtime_root,'-OutputDir',$packageDirectory)
            }
        }
        $manifest = Get-Content -LiteralPath (Join-Path $packageDirectory 'release-manifest.json') -Raw | ConvertFrom-Json
        if ($manifest.source_sha256 -ne $source) { throw 'Full package source mismatch.' }
        $package = @($manifest.packages | Where-Object { $_.os -eq 'windows' -and $_.arch -eq 'amd64' })
        if ($package.Count -ne 1) { throw 'Expected exactly one Windows x64 package.' }
        $parameters.Repository = [string]$manifest.repository
        $parameters.PackagePath = Join-Path $packageDirectory $package[0].file
        $program = & (Join-Path $repo 'install.ps1') @initialize
    }
    if ((Get-SourceFingerprint $repo) -ne $source) { throw 'Source changed before installation; retry with current source.' }
    # Unconditionally require an initialized installation directory and hold .local-install.lock across activation, startup, and verification.
    if (-not $program -or -not (Test-Path -LiteralPath $program -PathType Container)) {
        throw 'Installation directory initialization did not produce a valid target directory.'
    }
    $txLockPath = Assert-LocalCacheSubpath $program '.local-install.lock' 'File'
    try { $installTxGuard = New-Object IO.FileStream($txLockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose) }
    catch { throw 'Another local installation is activating or verifying this directory. Wait for it to finish, then retry.' }
    $panelRecord = Join-Path $program 'installation.json'
    $panelHelper = Join-Path $PSScriptRoot 'panel-live-source.ps1'
    $effectiveDataDir = $resolvedData
    if (-not $effectiveDataDir -and (Test-Path -LiteralPath $panelRecord -PathType Leaf)) {
        try {
            $existingRecord = Get-Content -LiteralPath $panelRecord -Raw | ConvertFrom-Json
            if ($null -ne $existingRecord -and $existingRecord.PSObject.Properties['data'] -and
                $existingRecord.data -is [string] -and -not [string]::IsNullOrWhiteSpace($existingRecord.data)) {
                $effectiveDataDir = $existingRecord.data
            }
        } catch {
            # This is only a startup hint. install.ps1 validates the installation record.
        }
    }
    if (-not $effectiveDataDir) { $effectiveDataDir = Join-Path $env:APPDATA 'Asterhand' }
    $needsPreStartPanelSync = ($Mode -eq 'Fast') -and
        (Test-Path -LiteralPath (Join-Path $effectiveDataDir 'config.json')) -and
        (Test-Path -LiteralPath (Join-Path $effectiveDataDir 'dev-panel-source.json'))
    $useExternalStart = $useExternalStart -or $needsPreStartPanelSync
    $parameters.StartAfterInstall = -not $useExternalStart
    $panelAction = if ($Mode -eq 'Fast' -and -not $NoLivePanel) { 'Set' } else { 'Disable' }
    $report.live_panel = 'embedded'
    $syncPanel = {
        if ((Test-Path -LiteralPath $panelRecord -PathType Leaf) -and (Test-Path -LiteralPath $panelHelper -PathType Leaf)) {
            & $panelHelper -InstallDir $program -Action $panelAction
            if ($panelAction -eq 'Set') { $report.live_panel = 'live' }
        }
    }

    # Finish detached startup and source verification before the installer
    # considers any old version eligible for removal.
    # The callback runs in install.ps1's script scope. Pass the local session's
    # resolved tool explicitly, including when ASTERHAND_DEV_TOOL is unset.
    $launchDevToolPath = $script:AsterhandDevToolSessionPath
    $verifyInstalledSource = {
        if ((Get-SourceFingerprint $repo) -ne $source) { throw 'Source changed during installation; run again before acceptance.' }
    }
    $parameters.VerifyLocalInstall = {
        if ($needsPreStartPanelSync) {
            try {
                & $verifyInstalledSource
                & $syncPanel
            } catch {
                # Activation already published the new record. Do not leave the old worktree bound.
                try { & $panelHelper -InstallDir $program -Action Disable }
                catch { Write-Warning "Could not clear the old panel binding: $($_.Exception.Message)" -WarningAction Continue }
                throw
            }
        } else {
            & $verifyInstalledSource
        }
        $report.firewall_status = 'skipped'
        if ($useExternalStart) {
            if ($firewallPlan.action -eq 'apply') {
                $fwResult = Measure-LocalStage 'Configure Tailscale firewall' {
                    Invoke-LocalTailscaleFirewallSync -InstallDir $program -Plan $firewallPlan
                }
                $report.firewall_status = $fwResult.status
                $report.firewall_reason = $fwResult.reason
                $report.firewall_error = $fwResult.error
            }
            Measure-LocalStage 'Start and verify installed node' {
                Start-LocalInstalledNode -InstallDir $program -ExpectedSourceDigest $source -LaunchMode $launchPlan.mode `
                    -AutoSelected:$autoDetached -NoBrowser:$NoBrowser -DevToolPath $launchDevToolPath
            }
            & $verifyInstalledSource
        }
        if (-not $needsPreStartPanelSync) { & $syncPanel }
    }
    Measure-LocalStage 'Verify, activate and start' { & (Join-Path $repo 'install.ps1') @parameters }
    if ($report.live_panel -eq 'live') {
        Write-Host "Live desktop panel web_dir: $(Join-Path $repo 'web'). Disable with -NoLivePanel or scripts/panel-live-source.ps1 -Action Disable -InstallDir '$program'."
    } else {
        Write-Host 'Desktop panel uses embedded HTML.'
    }
    $report.status = 'passed'
    Write-Host ("Local installation complete, current source verified. Total: {0:n1}s. Log: {1}" -f $total.Elapsed.TotalSeconds,(Join-Path $run 'install.log'))
} catch { $report.status='failed'; $report.error=$_.Exception.Message; throw }
finally {
    try {
        if ($null -ne $installTxGuard) { $installTxGuard.Dispose() }
        if ($transcribing) {
            $report.total_seconds = [math]::Round($total.Elapsed.TotalSeconds,3)
            try {
                $timingsPath = Join-Path $run 'timings.json'
                if ($script:AsterhandDevToolSessionPath -and (Test-ValidNativeDevToolBinary $script:AsterhandDevToolSessionPath)) {
                    Write-LocalRecord $report $timingsPath
                } else {
                    Write-BootstrapAtomicJson $report $timingsPath
                }
            } catch {
                Write-Warning "Could not write timings.json: $($_.Exception.Message)"
            } finally { Stop-Transcript | Out-Null }
        }
    } finally {
        if ($null -ne $guard) { $guard.Dispose() }
        if ($tempBootstrapDir) { Remove-BootstrapTempDirectory $tempBootstrapDir }
        $env:GOCACHE = $savedCache
        $env:GOMODCACHE = $savedModCache
        if ($null -ne $savedOutputEncoding) { [Console]::OutputEncoding = $savedOutputEncoding }
        if ($null -ne $savedPipeEncoding) { $OutputEncoding = $savedPipeEncoding }
    }
}
