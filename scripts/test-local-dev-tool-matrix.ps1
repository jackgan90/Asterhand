#requires -Version 7.0
# Thin Go bootstrapper regression matrix invoked by scripts/test-local-install-entry.ps1.
# Covers R1 P1-02..P1-05, R2 P1-01/P1-02/P1-03/P2-01, and R3 P1-01/P2-01.

function Copy-DevToolTestSources([string]$RepoRoot, [string]$DestRoot) {
    foreach ($rel in @('cmd\asterhand-dev','internal\devtool','internal\buildinfo','internal\platform\winfs',
            'internal\platform\wincom','internal\platform\bundleverify','internal\i18n')) {
        $dst = Join-Path $DestRoot $rel
        [IO.Directory]::CreateDirectory((Split-Path -Parent $dst)) | Out-Null
        Copy-Item -LiteralPath (Join-Path $RepoRoot $rel) -Destination $dst -Recurse -Force
    }
    foreach ($f in @('go.mod','go.sum')) { Copy-Item -LiteralPath (Join-Path $RepoRoot $f) -Destination $DestRoot -Force }
}

function New-BootstrapGoShimFixture([string]$OutputDirectory, [string]$RealGoExe) {
    $shimSrc = Join-Path $OutputDirectory 'go-shim-src'
    [IO.Directory]::CreateDirectory($shimSrc) | Out-Null
    Set-Content -LiteralPath (Join-Path $shimSrc 'main.go') -Encoding utf8 -Value @'
package main
import ("fmt"; "os"; "os/exec")
func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("go version go1.27.3 windows/amd64")
		return
	}
	if logPath := os.Getenv("ASTERHAND_TEST_GO_ENV_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, []byte(fmt.Sprintf("GOCACHE=%s\nGOMODCACHE=%s\n", os.Getenv("GOCACHE"), os.Getenv("GOMODCACHE"))), 0644)
	}
	cmd := exec.Command(os.Getenv("ASTERHAND_TEST_REAL_GO"), os.Args[1:]...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := cmd.Run(); err != nil { os.Exit(1) }
}
'@
    $shimDir = Join-Path $OutputDirectory 'go-shim-tree\go'
    [IO.Directory]::CreateDirectory((Join-Path $shimDir 'bin')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $shimDir 'pkg\tool\windows_amd64')) | Out-Null
    & $RealGoExe build -o (Join-Path $shimDir 'bin\go.exe') (Join-Path $shimSrc 'main.go')
    Assert ($LASTEXITCODE -eq 0) 'Failed to build Go shim for bootstrap tests.'
    foreach ($relStub in @('VERSION','bin\gofmt.exe','pkg\tool\windows_amd64\compile.exe','pkg\tool\windows_amd64\link.exe','pkg\tool\windows_amd64\asm.exe')) {
        Set-Content -LiteralPath (Join-Path $shimDir $relStub) -Value 'go1.27.3' -Encoding ascii
    }
    $shimZip = Join-Path $OutputDirectory 'go-shim.zip'
    Compress-Archive -Path $shimDir -DestinationPath $shimZip
    $shimZipHash = (Get-FileHash -LiteralPath $shimZip -Algorithm SHA256).Hash.ToLowerInvariant()
    return @{ dir = $shimDir; zip = $shimZip; sha256 = $shimZipHash }
}

function Get-TreeSnapshot([string]$Root) {
    $map = @{}
    if (-not (Test-Path -LiteralPath $Root -PathType Container)) { return $map }
    foreach ($f in (Get-ChildItem -LiteralPath $Root -Recurse -File -Force)) {
        $rel = [IO.Path]::GetRelativePath($Root, $f.FullName).Replace('\', '/')
        $map[$rel] = "$($f.Length)|$($f.LastWriteTimeUtc.Ticks)|$((Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash)"
    }
    return $map
}

function Test-BootstrapperEnvPinningAndPE([string]$RepoRoot, [string]$OutputDirectory) {
    $bootstrapCache = Join-Path $OutputDirectory 'bootstrap-devtool-cache'
    $env:ASTERHAND_DEV_TOOL = $null
    $env:GOOS = 'linux'
    $builtFirst = Resolve-AsterhandDevTool -RepositoryRoot $RepoRoot -CacheDir $bootstrapCache -CacheDirSpecified
    Assert ($env:GOOS -eq 'linux') 'Resolve-AsterhandDevTool did not restore external GOOS.'
    Assert ((Split-Path -Leaf $builtFirst) -match '^asterhand-dev-v2-[a-f0-9]{16}\.exe$') "Unexpected cached binary name: $builtFirst"
    Assert ((Split-Path -Parent $builtFirst) -eq (Join-Path $bootstrapCache 'tools')) 'Cached binary was not stored under <cacheRoot>/tools.'
    Assert (Test-ValidNativeDevToolBinary $builtFirst) 'Built binary failed Windows PE MZ header check.'
    $env:ASTERHAND_DEV_TOOL = $builtFirst
    Assert ([bool](Invoke-AsterhandDevTool -Arguments @('version')).version) 'Compiled asterhand-dev version command failed under external GOOS=linux.'
    $env:ASTERHAND_DEV_TOOL = $null
    $env:GOOS = $null
    $firstMtime = (Get-Item -LiteralPath $builtFirst).LastWriteTimeUtc
    Start-Sleep -Milliseconds 50
    $builtSecond = Resolve-AsterhandDevTool -RepositoryRoot $RepoRoot -CacheDir $bootstrapCache -CacheDirSpecified
    Assert ($builtSecond -eq $builtFirst -and (Get-Item -LiteralPath $builtSecond).LastWriteTimeUtc -eq $firstMtime) 'Second bootstrapper call did not reuse cached executable.'
    $elfStub = New-Object byte[] 128; $elfStub[0] = 0x7F; $elfStub[1] = 0x45; $elfStub[2] = 0x4C; $elfStub[3] = 0x46
    [IO.File]::WriteAllBytes($builtFirst, $elfStub)
    Assert (-not (Test-ValidNativeDevToolBinary $builtFirst)) 'ELF stub unexpectedly passed PE MZ check.'
    Assert (Test-ValidNativeDevToolBinary (Resolve-AsterhandDevTool -RepositoryRoot $RepoRoot -CacheDir $bootstrapCache -CacheDirSpecified)) 'Corrupted ELF cache entry was not rebuilt as valid PE.'
}

function Test-BootstrapperCacheIsolationAndLinks([string]$RepoRoot, [string]$FixtureRoot, [string]$P102Fixture, [string]$OutputDirectory, [string]$EmptyPathDir, [string]$SavedPath) {
    Assert ((Resolve-BootstrapPhysicalPath 'C:\Users\All Users\AsterhandTestData') -eq 'C:\ProgramData\AsterhandTestData') 'Resolve-BootstrapPhysicalPath did not resolve C:\Users\All Users -> C:\ProgramData.'
    Copy-Item -LiteralPath $FixtureRoot -Destination $P102Fixture -Recurse
    Copy-DevToolTestSources $RepoRoot $P102Fixture
    $p102DefaultLocalApp = Join-Path $OutputDirectory 'p102-default-localappdata'
    [IO.Directory]::CreateDirectory($p102DefaultLocalApp) | Out-Null
    $p102EnvCache = Join-Path $OutputDirectory 'p102-env-cache'
    $env:LOCALAPPDATA = $p102DefaultLocalApp
    $env:ASTERHAND_LOCAL_CACHE_DIR = $p102EnvCache
    $env:ASTERHAND_DEV_TOOL = $null
    & (Join-Path $P102Fixture 'scripts\install-local.ps1') -Go (Join-Path $P102Fixture 'compiler.ps1') -InstallDir (Join-Path $OutputDirectory 'p102-install') -LaunchMode Direct -Firewall Skip
    Assert (@(Get-ChildItem -LiteralPath (Join-Path $p102EnvCache 'tools') -Filter 'asterhand-dev-v2-*.exe' -File).Count -eq 1) 'Tool binary was not published inside ASTERHAND_LOCAL_CACHE_DIR.'
    Assert (-not (Test-Path -LiteralPath (Join-Path $p102DefaultLocalApp 'Asterhand'))) 'install-local unexpectedly wrote into default cache when ASTERHAND_LOCAL_CACHE_DIR was set.'
    $p102OverlapInstall = Join-Path $OutputDirectory 'p102-overlap-install'
    $env:ASTERHAND_LOCAL_CACHE_DIR = Join-Path $p102OverlapInstall 'subcache'
    Expect-Failure { & (Join-Path $P102Fixture 'scripts\install-local.ps1') -Go (Join-Path $P102Fixture 'compiler.ps1') -InstallDir $p102OverlapInstall -LaunchMode Direct -Firewall Skip } 'must be separate'
    Assert (-not (Test-Path -LiteralPath $p102OverlapInstall)) 'Overlapping ASTERHAND_LOCAL_CACHE_DIR wrote into InstallDir before rejection.'
    $p102BomInstall = Join-Path $OutputDirectory 'p102-bom-install'
    $p102BomData = Join-Path $OutputDirectory 'p102-bom-data'
    [IO.Directory]::CreateDirectory($p102BomInstall) | Out-Null
    $bomBytes = [Text.UTF8Encoding]::new($true).GetPreamble() + [Text.UTF8Encoding]::new($false).GetBytes((@{ schema = 1; data = $p102BomData } | ConvertTo-Json -Compress))
    [IO.File]::WriteAllBytes((Join-Path $p102BomInstall 'installation.json'), $bomBytes)
    $env:ASTERHAND_LOCAL_CACHE_DIR = Join-Path $p102BomData 'nested-cache'
    Expect-Failure { & (Join-Path $P102Fixture 'scripts\install-local.ps1') -Go (Join-Path $P102Fixture 'compiler.ps1') -InstallDir $p102BomInstall -LaunchMode Direct -Firewall Skip } 'must be separate'
    Assert (-not (Test-Path -LiteralPath (Join-Path $p102BomData 'nested-cache'))) 'BOM installation.json overlap wrote into recorded data dir before rejection.'

    $juncDataTarget = Join-Path $OutputDirectory 'r2-p102-real-data'
    [IO.Directory]::CreateDirectory($juncDataTarget) | Out-Null
    $juncDataAlias = Join-Path $OutputDirectory 'r2-p102-data-junction'
    New-Item -ItemType Junction -Path $juncDataAlias -Target $juncDataTarget | Out-Null
    try {
        $juncOverlapCache = Join-Path $juncDataTarget 'build-cache'
        $env:PATH = $EmptyPathDir
        $env:ASTERHAND_LOCAL_CACHE_DIR = $null
        $env:ASTERHAND_DEV_TOOL = $null
        Expect-Failure { & (Join-Path $P102Fixture 'scripts\install-local.ps1') -Go (Join-Path $P102Fixture 'compiler.ps1') -InstallDir (Join-Path $OutputDirectory 'r2-p102-inst') -DataDir $juncDataAlias -CacheDir $juncOverlapCache -LaunchMode Direct -Firewall Skip } 'must be separate'
        Assert (-not (Test-Path -LiteralPath $juncOverlapCache)) 'Cold-start physical junction overlap wrote files into overlapping cache before rejection.'
    } finally {
        $env:PATH = $SavedPath
        if (Test-Path -LiteralPath $juncDataAlias) { [IO.Directory]::Delete($juncDataAlias) }
    }
}

function Test-BootstrapperDamagedToolchainRepair([string]$RepoRoot, [string]$OutputDirectory, $Shim, [string]$EmptyPathDir) {
    $p103Repo = Join-Path $OutputDirectory 'p103-repo'
    [IO.Directory]::CreateDirectory((Join-Path $p103Repo 'scripts')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $p103Repo 'packaging')) | Out-Null
    Copy-DevToolTestSources $RepoRoot $p103Repo
    Set-Content -LiteralPath (Join-Path $p103Repo 'packaging\dependencies.json') -Encoding utf8 -Value (@{ schema = 2; go = @{ version = '1.27.3'; windows_amd64_sha256 = $Shim.sha256 } } | ConvertTo-Json -Depth 4)
    $p103RepairMarker = Join-Path $OutputDirectory 'p103-repaired.txt'
    Set-Content -LiteralPath (Join-Path $p103Repo 'scripts\prepare-local-go.ps1') -Encoding utf8 -Value @"
param([Parameter(Mandatory)][string]`$Workspace)
[IO.Directory]::CreateDirectory((Join-Path `$Workspace 'toolchain')) | Out-Null
Copy-Item -LiteralPath '$($Shim.dir.Replace("'","''"))' -Destination (Join-Path `$Workspace 'toolchain\go') -Recurse -Force
Add-Content -LiteralPath '$($p103RepairMarker.Replace("'","''"))' -Value 'repaired'
"@
    $p103LegacyGoDir = Join-Path $p103Repo 'out\local-install\go-legacy'
    [IO.Directory]::CreateDirectory($p103LegacyGoDir) | Out-Null
    Copy-Item -LiteralPath $Shim.zip -Destination (Join-Path $p103LegacyGoDir 'go.zip') -Force
    $p103LocalApp = Join-Path $OutputDirectory 'p103-default-localappdata'
    $p103Cache = Join-Path $p103LocalApp 'Asterhand\Cache\local-build'
    $p103CachedTc = Join-Path $p103Cache 'toolchains\go\1.27.3'
    [IO.Directory]::CreateDirectory((Join-Path $p103CachedTc 'toolchain')) | Out-Null
    Copy-Item -LiteralPath $Shim.dir -Destination (Join-Path $p103CachedTc 'toolchain\go') -Recurse -Force
    Write-BootstrapGoReceipt $p103CachedTc @{ version = '1.27.3'; sha256 = $Shim.sha256 }
    Remove-Item -LiteralPath (Join-Path $p103CachedTc 'toolchain\go\pkg\tool\windows_amd64\compile.exe') -Force
    $env:LOCALAPPDATA = $p103LocalApp
    $env:PATH = $EmptyPathDir
    $env:ASTERHAND_LOCAL_CACHE_DIR = $null
    $env:ASTERHAND_DEV_TOOL = $null
    $p103Tool = Resolve-AsterhandDevTool -RepositoryRoot $p103Repo
    Assert (Test-Path -LiteralPath $p103RepairMarker -PathType Leaf) 'Damaged cached Go toolchain must skip legacy go.zip and repair via prepare-local-go.ps1.'
    Assert (Test-ValidNativeDevToolBinary $p103Tool) 'Repaired bootstrap did not produce valid asterhand-dev PE binary.'
    Assert ([bool](Test-BootstrapCachedGoToolchain $p103Cache @{ version = '1.27.3'; sha256 = $Shim.sha256 } $null)) 'Repaired Go toolchain receipt failed verification.'
}

function Test-BootstrapperOfflineLegacyAndGuards([string]$RepoRoot, [string]$OutputDirectory, $Shim, [string]$RealGoModCache, [string]$EmptyPathDir, [string]$SavedPath, [string]$SavedGoProxy) {
    $p104Repo = Join-Path $OutputDirectory 'p104-repo'
    [IO.Directory]::CreateDirectory((Join-Path $p104Repo 'scripts')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $p104Repo 'packaging')) | Out-Null
    Copy-DevToolTestSources $RepoRoot $p104Repo
    Set-Content -LiteralPath (Join-Path $p104Repo 'packaging\dependencies.json') -Encoding utf8 -Value (@{ schema = 2; go = @{ version = '1.27.3'; windows_amd64_sha256 = $Shim.sha256 } } | ConvertTo-Json -Depth 4)
    Set-Content -LiteralPath (Join-Path $p104Repo 'scripts\prepare-local-go.ps1') -Encoding utf8 -Value "param([Parameter(Mandatory)][string]`$Workspace); throw 'Network download forbidden in offline legacy test.'"
    $legacyGoDir = Join-Path $p104Repo 'out\local-install\go-legacy'
    [IO.Directory]::CreateDirectory($legacyGoDir) | Out-Null
    Copy-Item -LiteralPath $Shim.zip -Destination (Join-Path $legacyGoDir 'go.zip') -Force
    $legacySysMod = Join-Path $p104Repo 'out\cache\go-modules\golang.org\x'
    $legacySysDl = Join-Path $p104Repo 'out\cache\go-modules\cache\download\golang.org\x'
    $legacyBuildSeed = Join-Path $p104Repo 'out\cache\go-build\00'
    [IO.Directory]::CreateDirectory($legacySysMod) | Out-Null
    [IO.Directory]::CreateDirectory($legacySysDl) | Out-Null
    [IO.Directory]::CreateDirectory($legacyBuildSeed) | Out-Null
    Get-ChildItem -LiteralPath (Join-Path $RealGoModCache 'golang.org\x') -Directory -Filter 'sys@*' | Copy-Item -Destination $legacySysMod -Recurse -Force
    Copy-Item -LiteralPath (Join-Path $RealGoModCache 'cache\download\golang.org\x\sys') -Destination $legacySysDl -Recurse -Force
    Set-Content -LiteralPath (Join-Path $legacyBuildSeed 'seed.txt') -Value 'legacy-build-seed' -Encoding ascii
    $legacySnapBefore = Get-TreeSnapshot (Join-Path $p104Repo 'out\cache')

    $p104LocalApp = Join-Path $OutputDirectory 'p104-default-localappdata'
    [IO.Directory]::CreateDirectory($p104LocalApp) | Out-Null
    $env:LOCALAPPDATA = $p104LocalApp
    $env:ASTERHAND_LOCAL_CACHE_DIR = $null; $env:ASTERHAND_DEV_TOOL = $null
    $env:GOCACHE = $null; $env:GOMODCACHE = $null; $env:GOPROXY = 'off'; $env:PATH = $EmptyPathDir
    $noPubExe = Resolve-AsterhandDevTool -RepositoryRoot $p104Repo -NoPublish -TempOutputDir (Join-Path $OutputDirectory 'r2-p101-nopub-tmp')
    Assert (Test-ValidNativeDevToolBinary $noPubExe) '-NoPublish offline bootstrap failed to produce valid PE binary.'
    Assert (-not (Test-Path -LiteralPath (Join-Path $p104LocalApp 'Asterhand'))) '-NoPublish wrote into default shared cache before .run.lock.'
    $legacySnapAfter = Get-TreeSnapshot (Join-Path $p104Repo 'out\cache')
    Assert ($legacySnapBefore.Count -eq $legacySnapAfter.Count) 'Legacy out/cache file count changed during -NoPublish bootstrap.'
    foreach ($k in $legacySnapBefore.Keys) { Assert ($legacySnapAfter[$k] -eq $legacySnapBefore[$k]) "Legacy out/cache file mutated: $k" }

    $lockedLegacyLock = [IO.File]::Open((Join-Path $p104Repo 'out\.run.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    try {
        Assert (-not (Seed-BootstrapTempModCache '' $p104Repo $true (Join-Path $OutputDirectory 'r2-p101-locked-seed'))) 'Bootstrap did not skip legacy cache when out/.run.lock was exclusively held.'
    } finally {
        $lockedLegacyLock.Dispose()
        Remove-Item -LiteralPath (Join-Path $p104Repo 'out\.run.lock') -Force -ErrorAction SilentlyContinue
    }

    $p104Tool = Resolve-AsterhandDevTool -RepositoryRoot $p104Repo
    Assert (Test-ValidNativeDevToolBinary $p104Tool) 'Offline cold-start bootstrap failed to build valid asterhand-dev binary.'
    Assert ([bool](Test-BootstrapCachedGoToolchain (Join-Path $p104LocalApp 'Asterhand\Cache\local-build') @{ version = '1.27.3'; sha256 = $Shim.sha256 } $null)) 'Offline bootstrap did not publish receipted Go toolchain.'
    Assert ($legacySnapBefore.Count -eq (Get-TreeSnapshot (Join-Path $p104Repo 'out\cache')).Count) 'Offline bootstrap modified legacy out/cache.'
    Expect-Failure { Resolve-AsterhandDevTool -RepositoryRoot $p104Repo -CacheDir (Join-Path $OutputDirectory 'p104-explicit-no-legacy') -CacheDirSpecified } 'Network download forbidden'

    $env:PATH = $SavedPath; $env:GOPROXY = $SavedGoProxy
    foreach ($badSub in @('go-build', 'go-modules')) {
        $juncWs = Join-Path $OutputDirectory ("r2-p101-junc-$badSub")
        $juncTarget = Join-Path $OutputDirectory ("r2-p101-junc-target-$badSub")
        [IO.Directory]::CreateDirectory($juncWs) | Out-Null
        [IO.Directory]::CreateDirectory($juncTarget) | Out-Null
        $badLink = Join-Path $juncWs $badSub
        New-Item -ItemType Junction -Path $badLink -Target $juncTarget | Out-Null
        try {
            Expect-Failure { Resolve-AsterhandDevTool -RepositoryRoot $RepoRoot -CacheDir $juncWs -CacheDirSpecified } 'reparse point'
            Assert (@(Get-ChildItem -LiteralPath $juncTarget -Force).Count -eq 0) "Junctioned $badSub target received writes before rejection."
        } finally { if (Test-Path -LiteralPath $badLink) { [IO.Directory]::Delete($badLink) } }
    }
}

function Test-BootstrapperColdStartFailureUnmasked([string]$P102Fixture, [string]$OutputDirectory, [string]$EmptyPathDir) {
    $p103FailFixture = Join-Path $OutputDirectory 'r2-p103-fail-fixture'
    Copy-Item -LiteralPath $P102Fixture -Destination $p103FailFixture -Recurse
    $attemptLog = Join-Path $OutputDirectory 'r2-p103-attempts.txt'
    Set-Content -LiteralPath (Join-Path $p103FailFixture 'scripts\prepare-local-go.ps1') -Encoding utf8 -Value @"
param([Parameter(Mandatory)][string]`$Workspace)
Add-Content -LiteralPath '$($attemptLog.Replace("'","''"))' -Value 'attempt'
throw 'SYNTHETIC_COLDSTART_ROOT_CAUSE'
"@
    $r2DefaultLocal = Join-Path $OutputDirectory 'r2-p103-default-localappdata'
    [IO.Directory]::CreateDirectory($r2DefaultLocal) | Out-Null
    $r2ExplicitCache = Join-Path $OutputDirectory 'r2-p103-explicit-cache'
    $env:LOCALAPPDATA = $r2DefaultLocal
    $env:ASTERHAND_LOCAL_CACHE_DIR = $null
    $env:ASTERHAND_DEV_TOOL = $null
    $env:PATH = $EmptyPathDir
    Expect-Failure { & (Join-Path $p103FailFixture 'scripts\install-local.ps1') -Go (Join-Path $p103FailFixture 'compiler.ps1') -InstallDir (Join-Path $OutputDirectory 'r2-p103-inst') -CacheDir $r2ExplicitCache -LaunchMode Direct -Firewall Skip } 'SYNTHETIC_COLDSTART_ROOT_CAUSE'
    Assert (@(Get-Content -LiteralPath $attemptLog).Count -eq 1) 'Cold-start bootstrap was attempted more than once (finally likely re-bootstrapped).'
    Assert (-not (Test-Path -LiteralPath (Join-Path $r2DefaultLocal 'Asterhand'))) 'Failed explicit -CacheDir bootstrap touched default cache.'
    $r2Runs = @(Get-ChildItem -LiteralPath (Join-Path $r2ExplicitCache 'runs') -Directory)
    Assert ($r2Runs.Count -eq 1) 'Expected single run directory for failed cold-start.'
    $r2Timings = Get-Content -LiteralPath (Join-Path $r2Runs[0].FullName 'timings.json') -Raw | ConvertFrom-Json
    Assert ($r2Timings.status -eq 'failed' -and $r2Timings.error -match 'SYNTHETIC_COLDSTART_ROOT_CAUSE') "timings.json lost original cold-start failure: $($r2Timings.error)"
}

function Assert-TreeSnapshotUnchanged($Before, [string]$Root, [string]$Label) {
    $after = Get-TreeSnapshot $Root
    Assert ($Before.Count -eq $after.Count) "$Label file count changed ($($Before.Count) -> $($after.Count))."
    foreach ($k in $Before.Keys) {
        Assert ($after.ContainsKey($k) -and $after[$k] -eq $Before[$k]) "$Label file mutated: $k"
    }
}

function Test-BootstrapperNoPublishExternalGoEnvIsolation([string]$RepoRoot, [string]$OutputDirectory, $Shim, [string]$RealGoModCache, [string]$EmptyPathDir) {
    $r3Repo = Join-Path $OutputDirectory 'r3-p101-repo'
    [IO.Directory]::CreateDirectory((Join-Path $r3Repo 'scripts')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $r3Repo 'packaging')) | Out-Null
    Copy-DevToolTestSources $RepoRoot $r3Repo
    Set-Content -LiteralPath (Join-Path $r3Repo 'packaging\dependencies.json') -Encoding utf8 -Value (@{ schema = 2; go = @{ version = '1.27.3'; windows_amd64_sha256 = $Shim.sha256 } } | ConvertTo-Json -Depth 4)
    $shimGo = Join-Path $Shim.dir 'bin\go.exe'

    # Case (a): external GOCACHE & GOMODCACHE point to shared cache dir.
    $sharedExt = Join-Path $OutputDirectory 'r3-p101-shared-ext'
    $sharedGoBuild = Join-Path $sharedExt 'go-build'
    $sharedGoMod = Join-Path $sharedExt 'go-modules'
    [IO.Directory]::CreateDirectory((Join-Path $sharedGoBuild '00')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $sharedGoMod 'golang.org\x')) | Out-Null
    [IO.Directory]::CreateDirectory((Join-Path $sharedGoMod 'cache\download\golang.org\x')) | Out-Null
    Set-Content -LiteralPath (Join-Path $sharedGoBuild '00\keep.txt') -Value 'shared-build' -Encoding ascii
    Get-ChildItem -LiteralPath (Join-Path $RealGoModCache 'golang.org\x') -Directory -Filter 'sys@*' | Copy-Item -Destination (Join-Path $sharedGoMod 'golang.org\x') -Recurse -Force
    Copy-Item -LiteralPath (Join-Path $RealGoModCache 'cache\download\golang.org\x\sys') -Destination (Join-Path $sharedGoMod 'cache\download\golang.org\x') -Recurse -Force
    $sharedSnapBefore = Get-TreeSnapshot $sharedExt

    $envLogA = Join-Path $OutputDirectory 'r3-p101-env-a.txt'
    $tmpOutA = Join-Path $OutputDirectory 'r3-p101-tmp-a'
    $env:ASTERHAND_DEV_TOOL = $null; $env:ASTERHAND_LOCAL_CACHE_DIR = $null; $env:PATH = $EmptyPathDir; $env:GOPROXY = 'off'
    $env:GOCACHE = $sharedGoBuild; $env:GOMODCACHE = $sharedGoMod; $env:ASTERHAND_TEST_GO_ENV_LOG = $envLogA
    $exeA = Resolve-AsterhandDevTool -RepositoryRoot $r3Repo -CacheDir $sharedExt -CacheDirSpecified -Go $shimGo -NoPublish -TempOutputDir $tmpOutA
    Assert (Test-ValidNativeDevToolBinary $exeA) 'R3 P1-01 (a) -NoPublish build failed with external shared GOCACHE/GOMODCACHE.'
    Assert ($env:GOCACHE -eq $sharedGoBuild -and $env:GOMODCACHE -eq $sharedGoMod) 'R3 P1-01 (a) did not restore external GOCACHE/GOMODCACHE.'
    $logA = Get-Content -LiteralPath $envLogA -Raw
    Assert ($logA -match ('GOCACHE=' + [regex]::Escape($tmpOutA)) -and $logA -match ('GOMODCACHE=' + [regex]::Escape($tmpOutA))) "R3 P1-01 (a) go build did not receive private temp caches: $logA"
    Assert-TreeSnapshotUnchanged $sharedSnapBefore $sharedExt 'R3 P1-01 (a) external shared cache'

    # Case (b): external GOCACHE & GOMODCACHE point to legacy out/cache/{go-build,go-modules}.
    $legacyCache = Join-Path $r3Repo 'out\cache'
    Copy-Item -LiteralPath $sharedGoBuild -Destination (Join-Path $legacyCache 'go-build') -Recurse -Force
    Copy-Item -LiteralPath $sharedGoMod -Destination (Join-Path $legacyCache 'go-modules') -Recurse -Force
    $legacySnapBefore = Get-TreeSnapshot $legacyCache
    $r3LocalApp = Join-Path $OutputDirectory 'r3-p101-default-localappdata'
    [IO.Directory]::CreateDirectory($r3LocalApp) | Out-Null
    $envLogB = Join-Path $OutputDirectory 'r3-p101-env-b.txt'
    $tmpOutB = Join-Path $OutputDirectory 'r3-p101-tmp-b'
    $env:LOCALAPPDATA = $r3LocalApp
    $env:GOCACHE = Join-Path $legacyCache 'go-build'; $env:GOMODCACHE = Join-Path $legacyCache 'go-modules'; $env:ASTERHAND_TEST_GO_ENV_LOG = $envLogB
    $exeB = Resolve-AsterhandDevTool -RepositoryRoot $r3Repo -Go $shimGo -NoPublish -TempOutputDir $tmpOutB
    Assert (Test-ValidNativeDevToolBinary $exeB) 'R3 P1-01 (b) -NoPublish build failed with external legacy out/cache GOCACHE/GOMODCACHE.'
    Assert (-not (Test-Path -LiteralPath (Join-Path $r3LocalApp 'Asterhand'))) 'R3 P1-01 (b) wrote to default shared cache under -NoPublish.'
    $logB = Get-Content -LiteralPath $envLogB -Raw
    Assert ($logB -match ('GOCACHE=' + [regex]::Escape($tmpOutB)) -and $logB -match ('GOMODCACHE=' + [regex]::Escape($tmpOutB))) "R3 P1-01 (b) go build did not receive private temp caches: $logB"
    Assert-TreeSnapshotUnchanged $legacySnapBefore $legacyCache 'R3 P1-01 (b) external legacy out/cache'

    # Respect legacy out/.run.lock and out/local-install/.run.lock for both external GOMODCACHE and CacheRoot/go-modules.
    $lockHandle = [IO.File]::Open((Join-Path $r3Repo 'out\.run.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    try {
        Assert (-not (Seed-BootstrapTempModCache '' $r3Repo $false (Join-Path $OutputDirectory 'r3-p101-locked-ext') (Join-Path $legacyCache 'go-modules'))) 'R3 P1-01 did not skip locked external legacy GOMODCACHE.'
    } finally {
        $lockHandle.Dispose()
        Remove-Item -LiteralPath (Join-Path $r3Repo 'out\.run.lock') -Force -ErrorAction SilentlyContinue
    }
    $localInstallLockDir = Join-Path $r3Repo 'out\local-install'
    [IO.Directory]::CreateDirectory($localInstallLockDir) | Out-Null
    $localLockHandle = [IO.File]::Open((Join-Path $localInstallLockDir '.run.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    try {
        $lockedBothDst = Join-Path $OutputDirectory 'r4-p201-locked-both'
        [IO.Directory]::CreateDirectory($lockedBothDst) | Out-Null
        Assert (-not (Seed-BootstrapTempModCache $legacyCache $r3Repo $false $lockedBothDst (Join-Path $legacyCache 'go-modules'))) 'R4 P2-01 fell back to locked legacy CacheRoot/go-modules.'
        Assert (@(Get-ChildItem -LiteralPath $lockedBothDst -Recurse -Force).Count -eq 0) 'R4 P2-01 copied files while out/local-install/.run.lock was held.'
        $unlockedFallbackDst = Join-Path $OutputDirectory 'r4-p201-unlocked-fallback'
        [IO.Directory]::CreateDirectory($unlockedFallbackDst) | Out-Null
        Assert (Seed-BootstrapTempModCache $sharedExt $r3Repo $false $unlockedFallbackDst (Join-Path $legacyCache 'go-modules')) 'R4 P2-01 failed to fall back to independent non-locked CacheRoot.'
    } finally {
        $localLockHandle.Dispose()
        Remove-Item -LiteralPath (Join-Path $localInstallLockDir '.run.lock') -Force -ErrorAction SilentlyContinue
        $env:ASTERHAND_TEST_GO_ENV_LOG = $null
    }
}

function Test-BootstrapperColdStartPreservesLegacyGoBuild([string]$P102Fixture, [string]$OutputDirectory, $Shim, [string]$RealGoModCache, [string]$EmptyPathDir) {
    $r3Fixture = Join-Path $OutputDirectory 'r3-p201-coldstart-fixture'
    Copy-Item -LiteralPath $P102Fixture -Destination $r3Fixture -Recurse
    Set-Content -LiteralPath (Join-Path $r3Fixture 'packaging\dependencies.json') -Encoding utf8 -Value (@{ schema = 2; go = @{ version = '1.27.3'; windows_amd64_sha256 = $Shim.sha256 } } | ConvertTo-Json -Depth 4)
    Set-Content -LiteralPath (Join-Path $r3Fixture 'scripts\prepare-local-go.ps1') -Encoding utf8 -Value "param([Parameter(Mandatory)][string]`$Workspace); throw 'Network download forbidden in R3 P2-01 cold-start test.'"
    $legacyGoDir = Join-Path $r3Fixture 'out\local-install\go-legacy'
    [IO.Directory]::CreateDirectory($legacyGoDir) | Out-Null
    Copy-Item -LiteralPath $Shim.zip -Destination (Join-Path $legacyGoDir 'go.zip') -Force
    $legacyBuildSeed = Join-Path $r3Fixture 'out\cache\go-build\00'
    $legacySysMod = Join-Path $r3Fixture 'out\cache\go-modules\golang.org\x'
    $legacySysDl = Join-Path $r3Fixture 'out\cache\go-modules\cache\download\golang.org\x'
    [IO.Directory]::CreateDirectory($legacyBuildSeed) | Out-Null
    [IO.Directory]::CreateDirectory($legacySysMod) | Out-Null
    [IO.Directory]::CreateDirectory($legacySysDl) | Out-Null
    Set-Content -LiteralPath (Join-Path $legacyBuildSeed 'seed.txt') -Value 'legacy-build-seed' -Encoding ascii
    Get-ChildItem -LiteralPath (Join-Path $RealGoModCache 'golang.org\x') -Directory -Filter 'sys@*' | Copy-Item -Destination $legacySysMod -Recurse -Force
    Copy-Item -LiteralPath (Join-Path $RealGoModCache 'cache\download\golang.org\x\sys') -Destination $legacySysDl -Recurse -Force
    $legacySnapBefore = Get-TreeSnapshot (Join-Path $r3Fixture 'out\cache')

    $r3LocalApp = Join-Path $OutputDirectory 'r3-p201-default-localappdata'
    [IO.Directory]::CreateDirectory($r3LocalApp) | Out-Null
    $env:LOCALAPPDATA = $r3LocalApp
    $env:ASTERHAND_LOCAL_CACHE_DIR = $null; $env:ASTERHAND_DEV_TOOL = $null
    $env:GOCACHE = $null; $env:GOMODCACHE = $null; $env:GOPROXY = 'off'; $env:PATH = $EmptyPathDir
    & (Join-Path $r3Fixture 'scripts\install-local.ps1') -InstallDir (Join-Path $OutputDirectory 'r3-p201-inst') -LaunchMode Direct -Firewall Skip

    $ws = Join-Path $r3LocalApp 'Asterhand\Cache\local-build'
    $importedSeed = Join-Path $ws 'go-build\00\seed.txt'
    Assert (Test-Path -LiteralPath $importedSeed -PathType Leaf) 'R3 P2-01 cold-start pre-created go-build and blocked legacy out/cache/go-build import.'
    Assert ((Get-Content -LiteralPath $importedSeed -Raw).Trim() -eq 'legacy-build-seed') 'R3 P2-01 imported go-build seed content mismatch.'
    Assert (Test-Path -LiteralPath (Join-Path $ws 'go-modules\cache\download\golang.org\x\sys') -PathType Container) 'R3 P2-01 legacy go-modules was not imported.'
    Assert-TreeSnapshotUnchanged $legacySnapBefore (Join-Path $r3Fixture 'out\cache') 'R3 P2-01 legacy out/cache'
}

function Invoke-DevToolBootstrapperMatrix {
    param(
        [Parameter(Mandatory)][string]$RepoRoot,
        [Parameter(Mandatory)][string]$FixtureRoot,
        [Parameter(Mandatory)][string]$OutputDirectory,
        [Parameter(Mandatory)][string]$SharedCache
    )
    $saved = @{
        devTool  = $env:ASTERHAND_DEV_TOOL
        goos     = $env:GOOS
        path     = $env:PATH
        localApp = $env:LOCALAPPDATA
        goProxy  = $env:GOPROXY
        goCache  = $env:GOCACHE
        goMod    = $env:GOMODCACHE
        realGo   = $env:ASTERHAND_TEST_REAL_GO
        envLog   = $env:ASTERHAND_TEST_GO_ENV_LOG
    }
    try {
        $realGoExe = (Get-Command go -ErrorAction Stop).Source
        $realGoModCache = (& $realGoExe env GOMODCACHE).Trim()
        $shim = New-BootstrapGoShimFixture $OutputDirectory $realGoExe
        $env:ASTERHAND_TEST_REAL_GO = $realGoExe
        $emptyPathDir = Join-Path $OutputDirectory 'empty-path'
        [IO.Directory]::CreateDirectory($emptyPathDir) | Out-Null

        $p102Fixture = Join-Path $OutputDirectory 'p102-fixture'
        Test-BootstrapperEnvPinningAndPE $RepoRoot $OutputDirectory
        Test-BootstrapperCacheIsolationAndLinks $RepoRoot $FixtureRoot $p102Fixture $OutputDirectory $emptyPathDir $saved.path
        Test-BootstrapperDamagedToolchainRepair $RepoRoot $OutputDirectory $shim $emptyPathDir
        Test-BootstrapperOfflineLegacyAndGuards $RepoRoot $OutputDirectory $shim $realGoModCache $emptyPathDir $saved.path $saved.goProxy
        Test-BootstrapperColdStartFailureUnmasked $p102Fixture $OutputDirectory $emptyPathDir
        Test-BootstrapperNoPublishExternalGoEnvIsolation $RepoRoot $OutputDirectory $shim $realGoModCache $emptyPathDir
        Test-BootstrapperColdStartPreservesLegacyGoBuild $p102Fixture $OutputDirectory $shim $realGoModCache $emptyPathDir
    } finally {
        $env:ASTERHAND_DEV_TOOL = $saved.devTool
        $env:GOOS = $saved.goos
        $env:PATH = $saved.path
        $env:LOCALAPPDATA = $saved.localApp
        $env:GOPROXY = $saved.goProxy
        $env:GOCACHE = $saved.goCache
        $env:GOMODCACHE = $saved.goMod
        $env:ASTERHAND_TEST_REAL_GO = $saved.realGo
        $env:ASTERHAND_TEST_GO_ENV_LOG = $saved.envLog
        $env:ASTERHAND_LOCAL_CACHE_DIR = $SharedCache
    }
}
