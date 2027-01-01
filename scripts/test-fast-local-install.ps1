#requires -Version 7.0
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutputDirectory, [switch]$ApplicationOnly)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'test-helpers.ps1')
$OutputDirectory = Initialize-TestOutputDirectory -Path $OutputDirectory -ExistsMessage 'Choose a new fast-install test directory.'
foreach ($helper in @('dependency-tools.ps1','build-progress.ps1','local-dev-tool.ps1','local-build-cache.ps1','local-runtime-cache.ps1')) { . (Join-Path $PSScriptRoot $helper) }
$savedDevToolEnv = $env:ASTERHAND_DEV_TOOL
$checks = [Collections.Generic.List[string]]::new()
$report = @{status='running';powershell=$PSVersionTable.PSVersion.ToString();checks=$checks;boundaries='real-fingerprints-receipts-files-and-junctions; synthetic-runtime-preparation; no-node-or-system-install'}
function Write-Text([string]$Path,[string]$Text='fixture') {
    [IO.Directory]::CreateDirectory((Split-Path -Parent $Path)) | Out-Null
    [IO.File]::WriteAllText($Path,$Text)
}
function Write-TestManagementHost([string]$Directory, [string]$Source) {
    $binary = Join-Path $Directory 'AsterhandManagementHost.exe'
    Write-Text $binary
    $identity = [ordered]@{schema=1;version='1.0.0';source_sha256=$Source;sha256=(Get-FileHash -LiteralPath $binary).Hash.ToLowerInvariant()}
    Write-Text (Join-Path $Directory 'management-host.json') ($identity | ConvertTo-Json)
}
$ast = Read-ScriptAst (Join-Path $repo 'install.ps1')
. (Get-ScriptFunctionsBlock $ast @('Initialize-InstallNative','Assert-ChildPath','Publish-InstallDirectory','Assert-LocalInstallFile','Assert-LocalInstallFiles','Assert-LocalApplicationInventory','Get-LocalInstallId','Read-LocalInstallCandidate','Assert-LocalVersion'))
try {
    if ([string]::IsNullOrWhiteSpace($env:ASTERHAND_DEV_TOOL) -or -not (Test-Path -LiteralPath $env:ASTERHAND_DEV_TOOL -PathType Leaf)) {
        $devToolCache = Join-Path $OutputDirectory 'devtool-cache'
        $env:ASTERHAND_DEV_TOOL = Resolve-AsterhandDevTool -RepositoryRoot $repo -CacheDir $devToolCache
    }
    $staging = Join-Path $OutputDirectory 'publish/staging'
    $published = Join-Path $OutputDirectory 'publish/version'
    $sharedRuntime = Join-Path $OutputDirectory 'publish/shared-runtime'
    $sharedReceipt = Join-Path $sharedRuntime 'runtime-receipt.json'
    $heldFile = Join-Path $staging 'application.exe'
    Write-Text $sharedReceipt 'shared runtime fixture'
    Write-Text $heldFile
    New-Item -ItemType Junction -Path (Join-Path $staging 'runtime') -Target $sharedRuntime | Out-Null
    $handle = [IO.File]::Open($heldFile, 'Open', 'Read', 'Read')
    try {
        $renameFailure = $null
        try { Publish-InstallDirectory $staging $published }
        catch { $renameFailure = $_.Exception.GetBaseException() }
        Assert ($null -ne $renameFailure -and $renameFailure.HResult -in @(0x80070005, 0x80070020, 0x80070021)) 'Publishing with an open descendant must report the original rename error.'
        Assert (-not (Test-Path -LiteralPath $published)) 'Failed rename left a partially published version.'
        Assert (([IO.File]::ReadAllText($sharedReceipt)) -eq 'shared runtime fixture') 'Failed publish modified the shared runtime.'
    } finally { $handle.Dispose() }
    Publish-InstallDirectory $staging $published
    $publishedRuntime = Get-Item -LiteralPath (Join-Path $published 'runtime') -Force
    Assert ($publishedRuntime.LinkType -eq 'Junction' -and $publishedRuntime.Target -eq $sharedRuntime) 'Publishing after release did not preserve the runtime junction.'
    Assert (([IO.File]::ReadAllText($sharedReceipt)) -eq 'shared runtime fixture') 'Publishing moved shared runtime files.'
    $checks.Add('contended-publish-preserves-shared-runtime-and-junction')

    & {
        $staging = Join-Path $OutputDirectory 'applications/.staging-test'
        $published = Join-Path $OutputDirectory 'applications/published'
        $heldFile = Join-Path $staging 'application.exe'
        Write-Text $heldFile
        $handle = [IO.File]::Open($heldFile, 'Open', 'Read', 'Read')
        try {
            # Persistent contention fails cleanly without partially publishing; deterministic 100/200/400/800ms schedule is verified in internal/devtool Go tests.
            Expect-Failure { Publish-LocalApplicationDirectory $staging $published } 'Access is denied|being used by another process|sharing violation|move application cache'
            Assert (-not (Test-Path -LiteralPath $published) -and (Test-Path -LiteralPath $staging)) 'Persistent contention partially published or lost staging.'
        } finally { $handle.Dispose() }
        Publish-LocalApplicationDirectory $staging $published
        Assert ([IO.File]::ReadAllText((Join-Path $published 'application.exe')) -eq 'fixture') 'Cache rename did not succeed after handle release.'
    }
    $checks.Add('application-cache-rename-retries-transient-and-persistent-contention')

    $sourceRoot = Join-Path $OutputDirectory 'source'
    foreach ($directory in @('cmd','internal','web','plugins','packaging','scripts','tests')) { [IO.Directory]::CreateDirectory((Join-Path $sourceRoot $directory)) | Out-Null }
    foreach ($path in @('go.mod','go.sum','install.ps1','install.sh','install-local.cmd','LICENSE','docs/installation/quickstart.md','internal/prompt/default-chat.txt','web/app.js','cmd/main.go','plugins/tool.js')) { Write-Text (Join-Path $sourceRoot $path) }
    $baseline = Get-SourceFingerprint $sourceRoot
    foreach ($relative in @('internal/prompt/default-chat.txt','web/app.js','cmd/main.go','plugins/tool.js')) {
        $path = Join-Path $sourceRoot $relative
        Write-Text $path 'modified'
        Assert ((Get-SourceFingerprint $sourceRoot) -ne $baseline) "Fingerprint missed $relative"
        Write-Text $path
    }
    $added = Join-Path $sourceRoot 'internal/new-resource.data'
    Write-Text $added
    $withAdded = Get-SourceFingerprint $sourceRoot
    Assert ($withAdded -ne $baseline) 'Untracked input was ignored.'
    Rename-Item -LiteralPath $added -NewName 'renamed-resource.data'
    Assert ((Get-SourceFingerprint $sourceRoot) -ne $withAdded) 'Rename was ignored.'
    Remove-Item -LiteralPath (Join-Path $sourceRoot 'internal/renamed-resource.data')
    Assert ((Get-SourceFingerprint $sourceRoot) -eq $baseline) 'Deleted input was retained.'
    foreach ($relative in @('root.go','support/value.go','support/prompt.txt','native/recording/main.cpp','native/recording/audio.h')) {
        $path = Join-Path $sourceRoot $relative
        Write-Text $path 'before'
        $before = Get-SourceFingerprint $sourceRoot
        Write-Text $path 'after'
        Assert ((Get-SourceFingerprint $sourceRoot) -ne $before) "New first-party input was ignored: $relative"
        Remove-Item -LiteralPath $path
        Assert ((Get-SourceFingerprint $sourceRoot) -eq $baseline) "Deleted first-party input was retained: $relative"
    }
    Write-Text (Join-Path $sourceRoot 'web/node_modules/generated.js')
    Write-Text (Join-Path $sourceRoot 'out/build/application.exe')
    Write-Text (Join-Path $sourceRoot '.git/index')
    foreach ($agentDir in @('.codex','.agents','.gemini','.claude','.cursor')) {
        Write-Text (Join-Path $sourceRoot "$agentDir/skills/example.md")
    }
    $agentLink = Join-Path $sourceRoot '.gemini/linked-skills'
    New-Item -ItemType Junction -Path $agentLink -Target (Join-Path $sourceRoot '.codex/skills') | Out-Null
    Assert ((Get-SourceFingerprint $sourceRoot) -eq $baseline) 'Generated dependencies or excluded agent directories entered source fingerprint.'
    $sourceLink = Join-Path $sourceRoot 'internal/reparse-input'
    New-Item -ItemType Junction -Path $sourceLink -Target (Join-Path $sourceRoot '.codex/skills') | Out-Null
    try { Expect-Failure { Get-SourceFingerprint $sourceRoot } 'reparse point' }
    finally { [IO.Directory]::Delete($sourceLink) }
    Write-Text (Join-Path $sourceRoot 'go.mod') 'replace example.test/module => ../external'
    Expect-Failure { Get-SourceFingerprint $sourceRoot } 'Local Go replacements'
    $checks.Add('real-input-fingerprint-txt-web-go-plugin-untracked-rename-delete-and-external-replace')

    $program = Join-Path $OutputDirectory 'program space'
    $data = Join-Path $OutputDirectory 'data space'
    $initialized = & (Join-Path $repo 'install.ps1') -InitializeLocalCache -InstallDir $program -DataDir $data
    Assert ($initialized -eq $program -and -not (Test-Path $data)) 'Initialization changed node data or returned wrong path.'
    $foreign = Join-Path $OutputDirectory 'foreign'
    Write-Text (Join-Path $foreign 'user-file')
    Expect-Failure { & (Join-Path $repo 'install.ps1') -InitializeLocalCache -InstallDir $foreign -DataDir $data } 'not owned'
    $alias = Join-Path $OutputDirectory 'program alias'
    New-Item -ItemType Junction -Path $alias -Target $program | Out-Null
    Expect-Failure { & (Join-Path $repo 'install.ps1') -InitializeLocalCache -InstallDir $program -DataDir (Join-Path $alias 'data') } 'separate|contain'
    $lock = [IO.File]::Open((Join-Path $program '.activation.lock'),[IO.FileMode]::OpenOrCreate,[IO.FileAccess]::ReadWrite,[IO.FileShare]::None)
    try { Expect-Failure { & (Join-Path $repo 'install.ps1') -InitializeLocalCache -InstallDir $program -DataDir $data } 'Another installation' }
    finally { $lock.Dispose() }
    $checks.Add('first-root-owned-before-cache-foreign-alias-overlap-and-cross-entry-lock-rejected')

    $catalog = Read-DependencyCatalog (Join-Path $repo 'packaging/dependencies.json')
    $preparedNode = Join-Path $OutputDirectory 'prepared/node'
    $preparedRuntime = Join-Path $OutputDirectory 'prepared/runtime'
    Write-Text (Join-Path $preparedNode 'node.exe')
    Write-Text (Join-Path $preparedRuntime 'package.json') '{}'
    Copy-Item -LiteralPath (Join-Path $repo 'packaging/runtime-lock.json') -Destination (Join-Path $preparedRuntime 'package-lock.json')
    foreach ($component in $catalog.components) {
        $root = Join-Path $preparedRuntime ('node_modules/'+$component.package)
        Write-Text (Join-Path $root 'package.json') ('{"main":"entry.js","version":"'+$component.version+'"}')
        Write-Text (Join-Path $root 'entry.js')
    }
    foreach ($native in $catalog.windows_native_modules) { Write-Text (Join-Path $preparedRuntime $native.Substring(8)) }
    $script:prepareFresh = [Collections.Generic.List[bool]]::new()
    function Get-LocalPreparedDependencies($Repository,$Workspace,$BuilderGo,$PreparedPath,[switch]$Fresh) {
        $script:prepareFresh.Add([bool]$Fresh)
        return @{node_distribution=$preparedNode;runtime_root=$preparedRuntime}
    }
    function Assert-PreparedDependencies($Repository,$NodeDistribution,$RuntimeRoot,$Go) { return $catalog }
    $workspace = Join-Path $OutputDirectory 'cache'
    [IO.Directory]::CreateDirectory($workspace) | Out-Null
    $first = Get-LocalInstalledRuntime $repo $workspace $program 'unused' ''
    $again = Get-LocalInstalledRuntime $repo $workspace $program 'unused' ''
    Assert ($again.reused -and $again.directory -eq $first.directory -and $script:prepareFresh.Count -eq 1) 'Warm runtime repeated preparation.'
    Write-Text (Join-Path $first.directory 'node/node.exe') 'corrupted'
    $repaired = Get-LocalInstalledRuntime $repo $workspace $program 'unused' ''
    Assert ($repaired.directory -ne $first.directory -and $script:prepareFresh[1]) 'Corrupt runtime did not force a fresh generation.'
    $explicitRepair = Get-LocalInstalledRuntime $repo $workspace $program 'unused' '' -Repair
    Assert ($script:prepareFresh[2] -and $explicitRepair.directory -ne $repaired.directory) 'Explicit repair reused prepared data.'
    $checks.Add('runtime-hit-zero-copy-key-corruption-fresh-repair-and-immutable-generations')

    $app = Join-Path $workspace 'app'
    foreach ($name in @('asterhand.exe','asterhand-mcp.exe','asterhand-cli.exe','AsterhandLauncher.exe','AsterhandInputHost.exe','packaging/start.ps1','packaging/configure-firewall.ps1')) { Write-Text (Join-Path $app $name) }
    foreach ($name in @('dependencies.json','runtime-lock.json')) { Copy-Item -LiteralPath (Join-Path $repo ('packaging/'+$name)) -Destination (Join-Path $app 'packaging') }
    $source = 'a'*64
    Write-TestManagementHost $app $source
    Write-Text (Join-Path $app 'input-host.json') ('{"schema":1,"version":"1.0.0","source_sha256":"'+$source+'"}')
    New-LocalApplicationReceipt $app $source $repaired.key
    Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'Missing local application entry: AsterhandRecorder.exe'
    Write-Text (Join-Path $app 'AsterhandRecorder.exe')
    Write-Text (Join-Path $app 'recorder.json') ('{"schema":1,"version":"2.0.0","source_sha256":"'+$source+'"}')
    New-LocalApplicationReceipt $app $source $repaired.key
    Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'Missing local application entry: AsterhandMediaDecoder.exe'
    Write-Text (Join-Path $app 'AsterhandMediaDecoder.exe')
    Write-Text (Join-Path $app 'media-decoder.json') ('{"schema":1,"version":"1.0.0","source_sha256":"'+$source+'"}')
    New-LocalApplicationReceipt $app $source $repaired.key
    Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'identity does not match recorder.json'
    Write-Text (Join-Path $app 'recorder.json') ('{"schema":1,"version":"1.0.0","source_sha256":"'+$source+'"}')
    Write-Text (Join-Path $app 'media-decoder.json') ('{"schema":1,"version":"2.0.0","source_sha256":"'+$source+'"}')
    New-LocalApplicationReceipt $app $source $repaired.key
    Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'identity does not match media-decoder.json'
    Write-Text (Join-Path $app 'media-decoder.json') ('{"schema":1,"version":"1.0.0","source_sha256":"'+$source+'"}')
    $checks.Add('local-recorder-and-media-decoder-required-and-match-build')
    New-LocalApplicationReceipt $app $source $repaired.key
    Save-LocalApplication $workspace $app
    Assert ((Find-LocalApplication $workspace $source $repaired.key) -eq $app) 'Valid app cache missed.'
    $candidate1 = Read-LocalInstallCandidate $app $repaired.directory $program
    $candidate2 = Read-LocalInstallCandidate $app $explicitRepair.directory $program
    Assert ($candidate1.id -ne $candidate2.id) 'Same-source runtime repair reused installed version identity.'
    Write-Text (Join-Path $app 'extra.txt')
    Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'Unexpected application file'
    Remove-Item -LiteralPath (Join-Path $app 'extra.txt')
    $manifestPath = Join-Path $app 'local-build.json'
    $original = [IO.File]::ReadAllText($manifestPath)
    $managementPath = Join-Path $app 'management-host.json'
    $managementBinary = Join-Path $app 'AsterhandManagementHost.exe'
    foreach ($path in @($managementPath, $managementBinary)) {
        Remove-Item -LiteralPath $path
        Expect-Failure { New-LocalApplicationReceipt $app $source $repaired.key } 'Management host verification failed|管理窗口程序校验失败'
        $receipt = $original | ConvertFrom-Json
        $receipt.files = @($receipt.files | Where-Object path -ne (Split-Path $path -Leaf))
        Write-LocalRecord $receipt $manifestPath
        Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } "Missing local application entry: $(Split-Path $path -Leaf)"
        Write-TestManagementHost $app $source
    }
    $validIdentity = [IO.File]::ReadAllText($managementPath)
    foreach ($field in 'sha256','source_sha256','version') {
        $identity = $validIdentity | ConvertFrom-Json
        $identity.$field = if ($field -eq 'version') { '2.0.0' } else { 'd'*64 }
        Write-Text $managementPath ($identity | ConvertTo-Json)
        Expect-Failure { New-LocalApplicationReceipt $app $source $repaired.key } 'Management host verification failed|管理窗口程序校验失败'
        $receipt = $original | ConvertFrom-Json
        $entry = $receipt.files | Where-Object path -eq 'management-host.json'
        $entry.sha256 = (Get-FileHash -LiteralPath $managementPath).Hash
        $entry.size = (Get-Item -LiteralPath $managementPath).Length
        Write-LocalRecord $receipt $manifestPath
        Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'identity does not match management-host.json'
    }
    Write-Text $managementPath $validIdentity
    $checks.Add('management-host-required-and-bound-to-version-source-and-executable')
    foreach ($field in @('source_sha256','version')) {
        $receipt = $original | ConvertFrom-Json
        $receipt.$field = if ($field -eq 'source_sha256') { 'b'*64 } else { '2.0.0' }
        Write-LocalRecord $receipt $manifestPath
        Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'identity does not match'
    }
    foreach ($fault in @('../escape','/absolute','packaging/../escape','bad:stream','bad\path','packaging./file')) {
        $receipt = $original | ConvertFrom-Json
        $receipt.files[0].path = $fault
        Write-LocalRecord $receipt $manifestPath
        Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'Invalid local receipt path'
    }
    [IO.File]::WriteAllText($manifestPath,$original)
    foreach ($binary in @('AsterhandManagementHost.exe','AsterhandRecorder.exe','AsterhandMediaDecoder.exe','asterhand.exe')) {
        Write-Text (Join-Path $app $binary) 'broken'
        Assert ($null -eq (Find-LocalApplication $workspace $source $repaired.key)) "Corrupted $binary was reused."
        Expect-Failure { Read-LocalInstallCandidate $app $repaired.directory $program } 'checksum mismatch'
        Write-Text (Join-Path $app $binary)
        Save-LocalApplication $workspace $app
    }
    Expect-Failure { & (Join-Path $repo 'install.ps1') -PackagePath 'unused' -BeforeLocalActivation {} -InstallDir $program -DataDir $data } 'require a local'
    Expect-Failure { & (Join-Path $PSScriptRoot 'install-local.ps1') -RepairDependencies -PreparedPath 'unused' } 'cannot be combined'
    $checks.Add('app-cache-hashes-exact-inventory-path-rejection-repair-version-identity-and-mode-boundaries')
    if ($ApplicationOnly) {
        $report.status = 'passed'
        $report.boundaries = 'application receipts and source inputs only, synthetic runtime, no node or installation'
        Write-Host "Application boundary checks passed: $($checks.Count) groups."
        return
    }

    $encodingDir = Join-Path $OutputDirectory 'encoding'
    [IO.Directory]::CreateDirectory($encodingDir) | Out-Null
    $leafScript = Join-Path $encodingDir 'leaf.ps1'
    $middleScript = Join-Path $encodingDir 'middle.ps1'
    $outerScript = Join-Path $encodingDir 'outer.ps1'
    $transcriptPath = Join-Path $encodingDir 'nested.log'
    $progressPath = Join-Path $PSScriptRoot 'build-progress.ps1'
    $pwshExe = Join-Path $PSHOME 'pwsh.exe'
    Write-Text $leafScript @'
$utf8 = [Text.UTF8Encoding]::new($false)
$stdoutLine = "$([char]0x2714) $([char]0x2139) $([char]0x4E2D)$([char]0x6587) stdout`n"
$stderrLine = "$([char]0x2139) $([char]0x4E2D)$([char]0x6587) stderr`n"
$outStream = [Console]::OpenStandardOutput()
$outBytes = $utf8.GetBytes($stdoutLine)
$outStream.Write($outBytes, 0, $outBytes.Length)
$outStream.Flush()
$errStream = [Console]::OpenStandardError()
$errBytes = $utf8.GetBytes($stderrLine)
$errStream.Write($errBytes, 0, $errBytes.Length)
$errStream.Flush()
'@
    Write-Text $middleScript @"
. '$($progressPath.Replace("'","''"))'
Invoke-BuildProcess 'Leaf UTF-8 check' '$($pwshExe.Replace("'","''"))' @('-NoProfile','-File','$($leafScript.Replace("'","''"))')
"@
    Write-Text $outerScript @"
. '$($progressPath.Replace("'","''"))'
Start-Transcript -LiteralPath '$($transcriptPath.Replace("'","''"))' | Out-Null
try {
    Invoke-BuildProcess 'Nested UTF-8 check' '$($pwshExe.Replace("'","''"))' @('-NoProfile','-File','$($middleScript.Replace("'","''"))')
} finally { Stop-Transcript | Out-Null }
"@
    $cmdLine = "chcp 936 >nul && `"$pwshExe`" -NoProfile -File `"$outerScript`""
    & cmd.exe /d /c $cmdLine | Out-Null
    Assert ($LASTEXITCODE -eq 0) 'Nested UTF-8 build-progress probe failed.'
    $nestedLog = Get-Content -LiteralPath $transcriptPath -Raw -Encoding UTF8
    $expectedStdout = "$([char]0x2714) $([char]0x2139) $([char]0x4E2D)$([char]0x6587) stdout"
    $expectedStderr = "$([char]0x2139) $([char]0x4E2D)$([char]0x6587) stderr"
    Assert ($nestedLog.Contains($expectedStdout)) 'Nested Invoke-BuildProcess corrupted UTF-8 stdout under CP936.'
    Assert ($nestedLog.Contains($expectedStderr)) 'Nested Invoke-BuildProcess corrupted UTF-8 stderr under CP936.'
    $checks.Add('nested-build-progress-preserves-utf8-stdout-and-stderr-under-cp936')

    # Shared build cache path resolution, ancestor/subpath reparse guards, separation checks
    $savedCacheEnv = $env:ASTERHAND_LOCAL_CACHE_DIR
    try {
        Expect-Failure { Resolve-LocalBuildCacheDir '' -ExplicitSpecified } 'must not be empty'
        $env:ASTERHAND_LOCAL_CACHE_DIR = '   '
        Expect-Failure { Resolve-LocalBuildCacheDir '' } 'must not be empty'
        $env:ASTERHAND_LOCAL_CACHE_DIR = $null
        $defaultResolved = Resolve-LocalBuildCacheDir ''
        Assert ($defaultResolved.is_default -and $defaultResolved.path -eq (Join-Path $env:LOCALAPPDATA 'Asterhand\Cache\local-build')) 'Default Windows shared cache dir mismatch.'
        $envCache = Join-Path $OutputDirectory 'env cache'
        $env:ASTERHAND_LOCAL_CACHE_DIR = $envCache
        $envResolved = Resolve-LocalBuildCacheDir ''
        Assert ((-not $envResolved.is_default) -and $envResolved.path -eq $envCache) 'ASTERHAND_LOCAL_CACHE_DIR override failed.'
        $explicitCache = Join-Path $OutputDirectory 'explicit cache'
        $explicitResolved = Resolve-LocalBuildCacheDir $explicitCache -ExplicitSpecified
        Assert ((-not $explicitResolved.is_default) -and $explicitResolved.path -eq $explicitCache) 'Explicit -CacheDir did not take precedence over env var.'
        Expect-Failure { Resolve-LocalBuildCacheDir $env:USERPROFILE -ExplicitSpecified } 'drive root or user home'
        Expect-Failure { Resolve-LocalBuildCacheDir ([IO.Path]::GetPathRoot($OutputDirectory)) -ExplicitSpecified } 'drive root or user home'
        $cacheLinkTarget = Join-Path $OutputDirectory 'cache link target'
        [IO.Directory]::CreateDirectory($cacheLinkTarget) | Out-Null
        $cacheLink = Join-Path $OutputDirectory 'cache junction'
        New-Item -ItemType Junction -Path $cacheLink -Target $cacheLinkTarget | Out-Null
        try {
            Expect-Failure { Resolve-LocalBuildCacheDir $cacheLink -ExplicitSpecified } 'reparse point'
            Expect-Failure { Resolve-LocalBuildCacheDir (Join-Path $cacheLink 'nested/child') -ExplicitSpecified } 'reparse point'
            Expect-Failure { Remove-LocalCacheTree (Join-Path $cacheLink 'nested') } 'reparse point'
            # Physical alias overlap: InstallDir is a junction pointing to the cache directory.
            Expect-Failure { Assert-LocalBuildCacheSeparate $cacheLinkTarget $sourceRoot $cacheLink '' } 'must be separate'
        } finally { [IO.Directory]::Delete($cacheLink) }
        $subGuardRoot = Join-Path $OutputDirectory 'subpath-guard'
        [IO.Directory]::CreateDirectory($subGuardRoot) | Out-Null
        $subLink = Join-Path $subGuardRoot 'runs'
        New-Item -ItemType Junction -Path $subLink -Target $cacheLinkTarget | Out-Null
        try { Expect-Failure { Assert-LocalCacheSubpath $subGuardRoot 'runs/test-run' 'Directory' } 'reparse point' }
        finally { [IO.Directory]::Delete($subLink) }
        Expect-Failure { Assert-LocalBuildCacheSeparate (Join-Path $sourceRoot 'internal/cache') $sourceRoot $program $data } 'excluded output directory'
        Expect-Failure { Assert-LocalBuildCacheSeparate $sourceRoot $sourceRoot $program $data } 'must not equal or contain'
        Expect-Failure { Assert-LocalBuildCacheSeparate (Join-Path $program 'cache') $sourceRoot $program $data } 'must be separate'
        Expect-Failure { Assert-LocalBuildCacheSeparate (Join-Path $data 'cache') $sourceRoot $program $data } 'must be separate'
        # First-install default DataDir (%APPDATA%\Asterhand) overlap must also be rejected when no DataDir/installation.json exists.
        $freshProg = Join-Path $OutputDirectory 'fresh-prog-no-record'
        Expect-Failure { Assert-LocalBuildCacheSeparate (Join-Path $env:APPDATA 'Asterhand\nested-cache') $sourceRoot $freshProg '' } 'must be separate'
        Assert-LocalBuildCacheSeparate (Join-Path $sourceRoot 'out/test-cache') $sourceRoot $program $data
        # Unix literal trailing backslash path containment check.
        Assert (Test-LocalPathInside '/tmp/dir\/sub' '/tmp/dir\' -UnixStyle) 'Unix path with literal trailing backslash should match child.'
        Assert (-not (Test-LocalPathInside '/tmp/dir/sub' '/tmp/dir\' -UnixStyle)) 'Unix path comparison must not strip literal trailing backslash.'
        # No-follow handle deletion refuses child junctions without touching external sentinel (mid-traversal swap hook is covered by internal/devtool Go tests).
        $swapParent = Join-Path $OutputDirectory 'swap-parent'
        $swapTarget = Join-Path $swapParent 'victim'
        $swapChild = Join-Path $swapTarget 'sub'
        $outsideSentinelDir = Join-Path $OutputDirectory 'outside-sentinel'
        $outsideSentinelFile = Join-Path $outsideSentinelDir 'keep.txt'
        [IO.Directory]::CreateDirectory($swapTarget) | Out-Null
        Write-Text $outsideSentinelFile 'must-survive'
        New-Item -ItemType Junction -Path $swapChild -Target $outsideSentinelDir | Out-Null
        try {
            Expect-Failure { Remove-LocalCacheTree $swapTarget $swapParent } 'reparse point'
            Assert (Test-Path -LiteralPath $outsideSentinelFile -PathType Leaf) 'Child junction deletion touched external sentinel.'
        } finally {
            if (Test-Path -LiteralPath $swapChild) {
                $ci = Get-Item -LiteralPath $swapChild -Force
                if ($ci.Attributes -band [IO.FileAttributes]::ReparsePoint) { [IO.Directory]::Delete($swapChild) }
            }
        }
    } finally { $env:ASTERHAND_LOCAL_CACHE_DIR = $savedCacheEnv }
    $checks.Add('shared-cache-dir-default-env-explicit-empty-reparse-swap-and-separation')

    # Multi-entry application cache, LRU eviction, corrupt index recovery, malicious directory guard, orphan adoption & delete retry
    $lruWorkspace = Join-Path $OutputDirectory 'lru-cache'
    [IO.Directory]::CreateDirectory((Join-Path $lruWorkspace 'applications')) | Out-Null
    $depKey = 'c' * 64
    $sources = 1..7 | ForEach-Object { ([string]$_) * 64 }
    function New-LruApp([string]$Src) {
        $dir = Join-Path $lruWorkspace ("applications/$Src-$depKey")
        Write-Text (Join-Path $dir 'app.bin') $Src
        Write-Text (Join-Path $dir 'input-host.json') ('{"schema":1,"version":"1.0.0","source_sha256":"'+$Src+'"}')
        Write-TestManagementHost $dir $Src
        New-LocalApplicationReceipt $dir $Src $depKey
        Save-LocalApplication $lruWorkspace $dir 5
        return $dir
    }
    $lruDirs = @()
    foreach ($i in 0..4) { $lruDirs += (New-LruApp $sources[$i]) }
    # Touch entry 0 so entry 1 becomes least recently used.
    Assert ((Find-LocalApplication $lruWorkspace $sources[0] $depKey) -eq $lruDirs[0]) 'Entry 0 should hit before LRU eviction.'
    # Poison index with a bad entry and point entry 1's indexed directory at entry 5's future directory to prove eviction only deletes key-derived directories.
    $poisonIndex = Get-Content -LiteralPath (Join-Path $lruWorkspace 'applications-index.json') -Raw | ConvertFrom-Json
    $poisonIndex.entries.("$($sources[1])-$depKey").directory = Join-Path $lruWorkspace ("applications/$($sources[5])-$depKey")
    $poisonIndex.entries | Add-Member -NotePropertyName 'not-a-valid-key' -NotePropertyValue @{ directory = ''; sha256 = 'bad'; last_used_utc = ''; last_used_seq = 0 }
    Write-LocalRecord $poisonIndex (Join-Path $lruWorkspace 'applications-index.json')
    # Hold a file inside entry 1 to verify failed deletion keeps entry 1 tracked for retry rather than leaking it.
    $heldEvict = [IO.File]::Open((Join-Path $lruDirs[1] 'app.bin'), 'Open', 'Read', 'Read')
    try {
        $lruDirs += (New-LruApp $sources[5])
        Assert (Test-Path -LiteralPath $lruDirs[5]) 'Malicious index entry deleted the newly published application.'
        Assert (Test-Path -LiteralPath $lruDirs[1]) 'Held directory unexpectedly disappeared.'
        $afterHeld = Read-LocalApplicationIndex $lruWorkspace
        Assert ($afterHeld.entries.ContainsKey("$($sources[1])-$depKey")) 'Failed eviction dropped entry from retry tracking.'
    } finally { $heldEvict.Dispose() }
    # Add an unmanaged orphan directory under applications/ and save entry 6; both held entry 1 and orphan should be reclaimed under limit 5.
    $orphanKey = ('f' * 64) + '-' + $depKey
    $orphanDir = Join-Path $lruWorkspace ("applications/$orphanKey")
    Write-Text (Join-Path $orphanDir 'app.bin') 'orphan'
    $lruDirs += (New-LruApp $sources[6])
    Assert (-not (Test-Path -LiteralPath $lruDirs[1])) 'Previously held directory was not retried and evicted after handle release.'
    Assert (-not (Test-Path -LiteralPath $orphanDir)) 'Orphan directory under applications/ was not adopted and evicted.'
    # A stale entry (entry 3, now least recently used) replaced with a junction must not abort publishing a healthy new candidate or delete the junction target.
    $juncEvictTarget = Join-Path $OutputDirectory 'lru-junc-target'
    $juncEvictSentinel = Join-Path $juncEvictTarget 'keep.txt'
    Write-Text $juncEvictSentinel 'untouched'
    $juncVictimDir = $lruDirs[3]
    Remove-Item -LiteralPath $juncVictimDir -Recurse -Force
    New-Item -ItemType Junction -Path $juncVictimDir -Target $juncEvictTarget | Out-Null
    try {
        $srcExtra = ('e' * 64)
        $extraDir = New-LruApp $srcExtra
        Assert (Test-Path -LiteralPath $extraDir -PathType Container) 'Junction on stale eviction target aborted publishing a healthy candidate.'
        Assert (Test-Path -LiteralPath $juncEvictSentinel -PathType Leaf) 'Eviction followed junction into external target.'
    } finally { [IO.Directory]::Delete($juncVictimDir) }
    foreach ($kept in @(0,4,5,6)) {
        Assert ((Find-LocalApplication $lruWorkspace $sources[$kept] $depKey) -eq $lruDirs[$kept]) "Retained entry $kept missed after LRU eviction."
    }
    $checks.Add('multi-entry-application-cache-lru-poison-guard-retry-and-orphan-adoption')

    # Legacy Go archive import (single-pass stream verify, corrupt go.json fallback, full bin+pkg/tool receipt, no overwrite of existing target)
    $legacyRepo = Join-Path $OutputDirectory 'legacy-repo'
    $archiveSrc = Join-Path $OutputDirectory 'archive-src/go'
    $fakeGoSrc = Join-Path $OutputDirectory 'fake-go-src'
    Write-Text (Join-Path $fakeGoSrc 'main.go') "package main`nimport `"fmt`"`nfunc main() { fmt.Println(`"go version go1.27.3 windows/amd64`") }`n"
    [IO.Directory]::CreateDirectory((Join-Path $archiveSrc 'bin')) | Out-Null
    $stubGoInfo = Resolve-AsterhandDevToolGo -RepositoryRoot $repo -CacheRoot (Join-Path $OutputDirectory 'stub-go-cache')
    $savedStubCgo = $env:CGO_ENABLED
    try {
        $env:CGO_ENABLED = '0'
        & $stubGoInfo.executable build -o (Join-Path $archiveSrc 'bin/go.exe') (Join-Path $fakeGoSrc 'main.go')
        Assert ($LASTEXITCODE -eq 0) 'Failed to build synthetic go.exe stub for legacy Go archive import test.'
    } finally { $env:CGO_ENABLED = $savedStubCgo }
    Write-Text (Join-Path $archiveSrc 'pkg/tool/windows_amd64/compile.exe') 'verified-compile-tool'
    Write-Text (Join-Path $archiveSrc 'VERSION') 'go1.27.3'
    $trustedZip = Join-Path $legacyRepo 'out/local-install/go-trusted/go.zip'
    [IO.Directory]::CreateDirectory((Split-Path -Parent $trustedZip)) | Out-Null
    Compress-Archive -Path $archiveSrc -DestinationPath $trustedZip
    $trustedZipHash = (Get-FileHash -LiteralPath $trustedZip).Hash.ToLowerInvariant()
    # Corrupt go.json in legacy repo must not block scanning go-*/go.zip.
    Write-Text (Join-Path $legacyRepo 'out/local-install/go.json') '{not valid json'
    $outsideGo = Join-Path $OutputDirectory 'outside/go/bin/go.exe'
    Write-Text $outsideGo 'untrusted-outside-binary'
    $legacyModFile = Join-Path $legacyRepo 'out/cache/go-modules/example.org/mod.txt'
    Write-Text $legacyModFile 'module-bytes'
    [IO.File]::SetAttributes($legacyModFile, [IO.FileAttributes]::ReadOnly)
    $legacyBuildFile = Join-Path $legacyRepo 'out/cache/go-build/00/obj.a'
    Write-Text $legacyBuildFile 'build-bytes'
    $importWorkspace = Join-Path $OutputDirectory 'import-cache'
    [IO.Directory]::CreateDirectory($importWorkspace) | Out-Null
    $savedGoTc = $env:GOTOOLCHAIN
    try {
        $env:GOTOOLCHAIN = 'auto'
        Assert (-not (Test-LocalGoVersion $outsideGo '1.27.3')) 'Unrunnable binary must return false without throwing.'
        Assert ($env:GOTOOLCHAIN -eq 'auto') 'Test-LocalGoVersion did not restore GOTOOLCHAIN.'
    } finally { $env:GOTOOLCHAIN = $savedGoTc }
    $wrongCatalog = @{ go = @{ version = '1.27.3'; windows_amd64_sha256 = ('0' * 64) } }
    Assert ($null -eq (Import-LegacyLocalGo $wrongCatalog $importWorkspace @($legacyRepo))) 'Archive with mismatched SHA-256 must be rejected.'
    try {
        $trustedCatalog = @{ go = @{ version = '1.27.3'; windows_amd64_sha256 = $trustedZipHash } }
        $importedGo = Import-LegacyLocalGo $trustedCatalog $importWorkspace @($legacyRepo)
        Assert ($importedGo -eq (Join-Path $importWorkspace 'toolchains/go/1.27.3/toolchain/go/bin/go.exe')) 'Verified legacy go.zip was not imported despite corrupt go.json.'
        Assert ((Test-LocalGoToolchain $importWorkspace $trustedCatalog) -eq $importedGo) 'Imported Go toolchain receipt did not verify.'
        # Tampering with pkg/tool subtool (while go.exe stays intact) must invalidate toolchain receipt.
        $subTool = Join-Path $importWorkspace 'toolchains/go/1.27.3/toolchain/go/pkg/tool/windows_amd64/compile.exe'
        Write-Text $subTool 'tampered-compiler-subtool'
        Assert ($null -eq (Test-LocalGoToolchain $importWorkspace $trustedCatalog)) 'Tampered pkg/tool subtool was accepted.'
        # Existing damaged version directory must NOT be overwritten by legacy import (recovers via verified download instead).
        Assert ($null -eq (Import-LegacyLocalGo $trustedCatalog $importWorkspace @($legacyRepo))) 'Legacy Go import overwrote an existing version directory.'
        Assert (Test-Path -LiteralPath $trustedZip -PathType Leaf) 'Legacy go.zip must be preserved.'
        $emptyTarget = Join-Path $importWorkspace 'go-build'
        [IO.Directory]::CreateDirectory($emptyTarget) | Out-Null
        Assert ((Import-LegacyGoCache $importWorkspace 'go-build' 'out/cache/go-build' @($legacyRepo) 'Go build cache') -eq $false) 'Existing empty destination must not be replaced by legacy import.'
        # Absent or empty legacy cache source must not create out/local-install/.run.lock.
        $noCacheRepo = Join-Path $OutputDirectory 'legacy-repo-no-cache'
        [IO.Directory]::CreateDirectory((Join-Path $noCacheRepo 'out/local-install')) | Out-Null
        [IO.Directory]::CreateDirectory((Join-Path $noCacheRepo 'out/cache/go-modules')) | Out-Null
        $noCacheLock = Join-Path $noCacheRepo 'out/local-install/.run.lock'
        Assert ((Import-LegacyGoCache $importWorkspace 'go-modules' 'out/cache/go-modules' @($noCacheRepo) 'Go module cache') -eq $false) 'Empty legacy Go cache source must skip import.'
        Assert (-not (Test-Path -LiteralPath $noCacheLock)) 'Empty legacy Go cache source must not create legacy .run.lock.'
        Assert ((Import-LegacyGoCache $importWorkspace 'go-modules' 'out/cache/missing-cache' @($noCacheRepo) 'Go module cache') -eq $false) 'Missing legacy Go cache source must skip import.'
        Assert (-not (Test-Path -LiteralPath $noCacheLock)) 'Missing legacy Go cache source must not create legacy .run.lock.'
        $legacyRunLockPath = Join-Path $legacyRepo 'out/local-install/.run.lock'
        $legacyLockHandle = [IO.File]::Open($legacyRunLockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
        try {
            Assert ((Import-LegacyGoCache $importWorkspace 'go-modules' 'out/cache/go-modules' @($legacyRepo) 'Go module cache') -eq $false) 'Active legacy .run.lock must skip Go cache import.'
        } finally { $legacyLockHandle.Dispose() }
        $importedMods = Import-LegacyGoCache $importWorkspace 'go-modules' 'out/cache/go-modules' @($legacyRepo) 'Go module cache'
        Assert ($importedMods -and (Test-Path -LiteralPath $legacyModFile -PathType Leaf)) 'Legacy Go module cache import failed or deleted source.'
        $importedModFile = Join-Path $importWorkspace 'go-modules/example.org/mod.txt'
        Assert ((Test-Path -LiteralPath $importedModFile -PathType Leaf) -and [IO.File]::ReadAllText($importedModFile) -eq 'module-bytes') 'Imported Go module file content mismatch.'
        Assert (([IO.File]::GetAttributes($importedModFile) -band [IO.FileAttributes]::ReadOnly) -ne 0) 'Imported Go module file lost ReadOnly attribute.'
        Remove-LocalCacheTree (Join-Path $importWorkspace 'go-modules') $importWorkspace
        Assert (-not (Test-Path -LiteralPath (Join-Path $importWorkspace 'go-modules'))) 'Remove-LocalCacheTree failed to clean read-only module files.'
        # release.ps1 must not default GOCACHE/GOMODCACHE into legacy out/cache directories imported by local-go-toolchain-cache.ps1.
        $releaseScript = Get-Content -LiteralPath (Join-Path $repo 'scripts/release.ps1') -Raw
        Assert ($releaseScript -notmatch "out/cache/go-(build|modules)") 'release.ps1 must keep its default Go caches separate from legacy out/cache.'
    } finally {
        [IO.File]::SetAttributes($legacyModFile, [IO.FileAttributes]::Normal)
    }
    # Resolve-LegacyRepositoryRoots returns only current worktree + main worktree (excludes sibling worktrees) and handles --separate-git-dir.
    $stdMain = Join-Path $OutputDirectory 'git-std-main'
    $stdWt1 = Join-Path $OutputDirectory 'git-std-wt1'
    $stdWt2 = Join-Path $OutputDirectory 'git-std-wt2'
    [IO.Directory]::CreateDirectory($stdMain) | Out-Null
    & git -C $stdMain init -q
    & git -C $stdMain config user.email 'test@example.com'
    & git -C $stdMain config user.name 'Test User'
    Write-Text (Join-Path $stdMain 'README.md') "hello`n"
    & git -C $stdMain add README.md
    & git -C $stdMain commit -q -m 'init'
    & git -C $stdMain worktree add -q -b wt-std-1 $stdWt1
    & git -C $stdMain worktree add -q -b wt-std-2 $stdWt2
    $stdRoots = @(Resolve-LegacyRepositoryRoots $stdWt2)
    Assert ($stdRoots.Count -eq 2 -and $stdRoots[0] -eq $stdWt2 -and $stdRoots[1] -eq $stdMain) "3-worktree resolution must include only current + main (not sibling wt1): $($stdRoots -join ', ')"
    $gitMain = Join-Path $OutputDirectory 'git-sep-main'
    $gitSeparate = Join-Path $OutputDirectory 'git-sep-dir'
    $gitWt = Join-Path $OutputDirectory 'git-sep-wt'
    [IO.Directory]::CreateDirectory($gitMain) | Out-Null
    & git -C $gitMain init -q --separate-git-dir $gitSeparate
    & git -C $gitMain config user.email 'test@example.com'
    & git -C $gitMain config user.name 'Test User'
    Write-Text (Join-Path $gitMain 'README.md') "hello`n"
    & git -C $gitMain add README.md
    & git -C $gitMain commit -q -m 'init'
    & git -C $gitMain worktree add -q -b wt-sep $gitWt
    $sepRootsNoCore = @(Resolve-LegacyRepositoryRoots $gitWt)
    Assert ($sepRootsNoCore.Count -eq 1 -and $sepRootsNoCore[0] -eq $gitWt) "Separate-git-dir without core.worktree must not misclassify raw git dir as worktree: $($sepRootsNoCore -join ', ')"
    & git -C $gitMain config core.worktree $gitMain
    $sepRootsWithCore = @(Resolve-LegacyRepositoryRoots $gitWt)
    Assert ($sepRootsWithCore.Count -eq 2 -and $sepRootsWithCore[0] -eq $gitWt -and $sepRootsWithCore[1] -eq $gitMain) "Separate-git-dir with core.worktree failed to resolve main worktree: $($sepRootsWithCore -join ', ')"
    $checks.Add('legacy-verified-go-archive-full-receipt-3wt-main-only-and-separate-git-dir')

    # Explicit -PreparedPath does not pollute shared cache, and auto-read prepared.json rejects external paths outside <CacheDir>/prepared/
    $explicitPrepWorkspace = Join-Path $OutputDirectory 'explicit-prep-cache'
    [IO.Directory]::CreateDirectory($explicitPrepWorkspace) | Out-Null
    $explicitPrepFile = Join-Path $OutputDirectory 'explicit-prepared.json'
    Write-LocalRecord @{ node_distribution = $preparedNode; runtime_root = $preparedRuntime } $explicitPrepFile
    . (Join-Path $PSScriptRoot 'local-runtime-cache.ps1')
    $explicitRes = Get-LocalPreparedDependencies $repo $explicitPrepWorkspace 'unused' $explicitPrepFile
    Assert ($explicitRes.runtime_root -eq $preparedRuntime -and -not (Test-Path -LiteralPath (Join-Path $explicitPrepWorkspace 'prepared/prepared.json'))) 'Explicit -PreparedPath polluted shared prepared.json.'
    $rkReal = Get-LocalRuntimeKey $repo
    # External path written to prepared/prepared.json must be rejected by Resolve-ManagedPreparedRecord before any Node execution.
    $badPrepId = 'dependencies-' + ('a' * 32)
    [IO.Directory]::CreateDirectory((Join-Path $explicitPrepWorkspace ('prepared/' + $badPrepId))) | Out-Null
    $badPrepRec = (@{ schema = 2; key = $rkReal; id = $badPrepId; node_relative = '../../outside'; runtime_relative = 'rt'; node_exe_size = 7; node_exe_sha256 = ('0' * 64) } | ConvertTo-Json | ConvertFrom-Json)
    Expect-Failure { Resolve-ManagedPreparedRecord $explicitPrepWorkspace $badPrepRec $rkReal $repo } 'Invalid local cache subpath'
    $legacySchema1Rec = (@{ key = $rkReal; node_distribution = $preparedNode; runtime_root = $preparedRuntime } | ConvertTo-Json | ConvertFrom-Json)
    Assert ($null -eq (Resolve-ManagedPreparedRecord $explicitPrepWorkspace $legacySchema1Rec $rkReal $repo)) 'Managed prepared lookup accepted legacy schema-1 external paths.'
    $checks.Add('explicit-prepared-path-and-managed-prepared-boundary')

    # LF guardrail for runtime key inputs (rejects both CRLF and bare CR, single-read hash stability)
    $lfRepo = Join-Path $OutputDirectory 'lf-repo'
    $runtimeKeyFiles = @('packaging/dependencies.json','packaging/runtime-lock.json','scripts/prepare-dependencies.ps1','scripts/dependency-tools.ps1','scripts/local-runtime-cache.ps1','scripts/build-progress.ps1')
    foreach ($rf in $runtimeKeyFiles) {
        $dst = Join-Path $lfRepo $rf
        [IO.Directory]::CreateDirectory((Split-Path -Parent $dst)) | Out-Null
        [IO.File]::WriteAllText($dst, "line1`nline2`n", [Text.UTF8Encoding]::new($false))
    }
    $lfKey = Get-LocalRuntimeKey $lfRepo
    [IO.File]::WriteAllText((Join-Path $lfRepo 'packaging/dependencies.json'), "line1`r`nline2`r`n", [Text.UTF8Encoding]::new($false))
    Expect-Failure { Get-LocalRuntimeKey $lfRepo } 'contains CRLF line endings'
    [IO.File]::WriteAllText((Join-Path $lfRepo 'packaging/dependencies.json'), "line1`rline2`n", [Text.UTF8Encoding]::new($false))
    Expect-Failure { Get-LocalRuntimeKey $lfRepo } 'contains CR line endings'
    [IO.File]::WriteAllText((Join-Path $lfRepo 'packaging/dependencies.json'), "line1`nline2`n", [Text.UTF8Encoding]::new($false))
    Assert ((Get-LocalRuntimeKey $lfRepo) -eq $lfKey) 'Restoring LF did not reproduce the identical runtime key.'
    $checks.Add('runtime-key-lf-guardrail-rejects-crlf-and-cr-with-single-read-hash')

    $report.status = 'passed'
} catch { $report.status='failed'; $report.error=$_.Exception.Message; throw }
finally {
    try { Write-LocalRecord $report (Join-Path $OutputDirectory 'fast-local-install.json') }
    finally { $env:ASTERHAND_DEV_TOOL = $savedDevToolEnv }
}
Write-Host "Fast local boundary checks passed: $($checks.Count) groups."
