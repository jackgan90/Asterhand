#requires -Version 7.0
[CmdletBinding()]
param(
    [ValidateSet('Start','Restart','Stop','Status','Open','Clean')][string]$Action = 'Start',
    [ValidateSet('A','B','C')][string]$Node,
    [ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$')][string]$Group = 'default',
    [ValidateRange(1024,65532)][int]$BasePort = 27432,
    [ValidateRange(2,3)][int]$Count = 2,
    [switch]$Headless, [switch]$NoOpen, [switch]$Browser, [switch]$UseRunningBuild,
    [string]$Go = 'go',
    [string]$ProgramDirectory = (Join-Path $env:LOCALAPPDATA 'Programs/Asterhand'),
    [string]$RuntimeDirectory
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (-not $IsWindows) { throw 'The local node launcher currently requires Windows.' }
$repo = Split-Path -Parent $PSScriptRoot
$root = Join-Path $repo "out/dev-nodes/$Group"
$manifest = Join-Path $root 'nodes.json'
$starting = $Action -in @('Start','Restart')
if ($Browser -and ($NoOpen -or ($Action -ne 'Open' -and (-not $starting -or $Headless)))) {
    throw 'Use -Browser with Open or an interactive Start/Restart without -NoOpen.'
}
$overrideCount = $PSBoundParameters.ContainsKey('Count')
$overridePort = $PSBoundParameters.ContainsKey('BasePort')

function Assert-DevPath([string]$Path) {
    $entry = [IO.Path]::GetFullPath($Path)
    while ($entry -and $entry -ne $repo) {
        if (Test-Path -LiteralPath $entry) {
            if ((Get-Item -LiteralPath $entry -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
                throw "Development paths must not contain a link or junction: $entry"
            }
        }
        $entry = Split-Path -Parent $entry
    }
    if ($entry -ne $repo) { throw 'Development path is outside the repository.' }
}

function Get-DevGroup([switch]$AllNodes) {
    Assert-DevPath $manifest
    if (-not (Test-Path -LiteralPath $manifest)) {
        if (-not $starting) { throw "Unknown development group: $Group" }
        if ($BasePort -gt 65536 - 2 * $Count) { throw 'Not enough ports for this development group.' }
        $initial = @{schema=1; count=$Count; base_port=$BasePort}
        [IO.File]::WriteAllText($manifest, ($initial | ConvertTo-Json))
    }
    if ((Get-Item -LiteralPath $manifest).Length -gt 4096) { throw 'Development group manifest is too large.' }
    $json = [Text.Json.JsonDocument]::Parse([IO.File]::ReadAllText($manifest))
    try {
        $entry = $json.RootElement
        if (@($entry.EnumerateObject()).Count -ne 3) { throw 'Unexpected development group fields.' }
        $spec = [pscustomobject]@{
            schema=$entry.GetProperty('schema').GetInt32()
            count=$entry.GetProperty('count').GetInt32()
            base_port=$entry.GetProperty('base_port').GetInt32()
        }
    } finally { $json.Dispose() }
    if ($spec.schema -ne 1 -or $spec.count -notin @(2,3) -or $spec.base_port -lt 1024 -or $spec.base_port -gt 65536 - 2 * $spec.count) {
        throw 'Invalid development group manifest.'
    }
    if (($overridePort -and $BasePort -ne $spec.base_port) -or ($overrideCount -and $Count -ne $spec.count)) {
        throw 'This group already has a different size or port range. Select a new -Group.'
    }
    foreach ($index in 0..($spec.count-1)) {
        $id = @('A','B','C')[$index]
        if (-not $AllNodes -and $Node -and $Node -ne $id) { continue }
        $directory = Join-Path $root $id
        $data = Join-Path $directory 'home'
        Assert-DevPath $data
        [pscustomobject]@{
            Name=$id; Directory=$directory; Data=$data; Record=(Join-Path $data 'runtime.json')
            Address="127.0.0.1:$($spec.base_port + $index*2)"
            Peer="127.0.0.1:$($spec.base_port + $index*2 + 1)"
        }
    }
}

function Get-DevHelperIdentity([string]$Build, [string]$ManifestName, [string]$Executable) {
    $record = Join-Path $Build $ManifestName
    $binary = Join-Path $Build $Executable
    Assert-DevPath $record
    Assert-DevPath $binary
    if (-not (Test-Path -LiteralPath $record -PathType Leaf) -or -not (Test-Path -LiteralPath $binary -PathType Leaf)) { return }
    try {
        if ((Get-Item -LiteralPath $record).Length -gt 4096) { return }
        $json = [Text.Json.JsonDocument]::Parse([IO.File]::ReadAllText($record))
        try {
            $entry = $json.RootElement
            if (@($entry.EnumerateObject()).Count -ne 4 -or $entry.GetProperty('schema').GetInt32() -ne 1) { return }
            $version = $entry.GetProperty('version').GetString()
            $source = $entry.GetProperty('source_sha256').GetString()
            $sha = $entry.GetProperty('sha256').GetString()
        } finally { $json.Dispose() }
        if ($version -and $source -cmatch '^[0-9a-f]{64}$' -and
            ($source.Substring(0,16) -ceq (Split-Path $Build -Leaf)) -and
            $sha -ceq (Get-FileHash -LiteralPath $binary).Hash.ToLowerInvariant()) {
            return @{version=$version;source=$source}
        }
    } catch { return }
}

function Test-DevMediaDecoder([string]$Build, [string]$Digest) {
    $decoder = Get-DevHelperIdentity $Build 'media-decoder.json' 'AsterhandMediaDecoder.exe'
    if (-not $decoder) { return $false }
    if ($Digest) {
        . (Join-Path $PSScriptRoot 'release-prepare.ps1')
        return $decoder.version -ceq (Get-ReleaseVersion $repo) -and $decoder.source -ceq $Digest
    }
    return $true
}

function Test-DevInputHost([string]$Build, [string]$Digest, [switch]$Legacy, [switch]$AllowWithoutDecoder, [switch]$WithManagement) {
    $inputIdentity = Get-DevHelperIdentity $Build 'input-host.json' 'AsterhandInputHost.exe'
    if (-not $inputIdentity) { return $false }
    if ($Legacy) { return $true } # Only for cleaning stopped builds created before the recorder.
    $recorder = Get-DevHelperIdentity $Build 'recorder.json' 'AsterhandRecorder.exe'
    if (-not $recorder -or $recorder.version -cne $inputIdentity.version -or $recorder.source -cne $inputIdentity.source) { return $false }
    if (-not $AllowWithoutDecoder) {
        $decoder = Get-DevHelperIdentity $Build 'media-decoder.json' 'AsterhandMediaDecoder.exe'
        if (-not $decoder -or $decoder.version -cne $inputIdentity.version -or $decoder.source -cne $inputIdentity.source) { return $false }
    }
    if ($WithManagement) {
        $management = Get-DevHelperIdentity $Build 'management-host.json' 'AsterhandManagementHost.exe'
        if (-not $management -or $management.version -cne $inputIdentity.version -or $management.source -cne $inputIdentity.source) { return $false }
    }
    if ($Digest) {
        . (Join-Path $PSScriptRoot 'release-prepare.ps1')
        return $inputIdentity.version -ceq (Get-ReleaseVersion $repo) -and $inputIdentity.source -ceq $Digest
    }
    return $true
}

function Get-DevApplication {
    if ($UseRunningBuild) {
        foreach ($instance in Get-DevGroup -AllNodes) {
            try { $live = Get-DevProcess $instance }
            catch { Write-Warning "$($instance.Name): $_"; continue }
            if ($live) {
                $liveDir = Split-Path $live.Path
                if (-not (Test-DevMediaDecoder $liveDir '')) {
                    Write-Warning "No valid media decoder in the running build of $($instance.Name)."
                    continue
                }
                if (-not $Headless -and -not (Test-DevInputHost $liveDir '' -WithManagement)) {
                    Write-Warning "No valid desktop hosts in the running build of $($instance.Name)."
                    continue
                }
                return $live.Path
            }
        }
        throw 'Cannot reuse a running build when all nodes are stopped.'
    }
    $envTarget = @{GOOS='windows';GOARCH='amd64';CGO_ENABLED='0';GOFLAGS='-mod=readonly';GOWORK='off';GOEXPERIMENT='';GOAMD64='v1';GOTOOLCHAIN='local'}
    $saved = @{}
    try {
        foreach ($name in $envTarget.Keys) {
            $saved[$name] = [Environment]::GetEnvironmentVariable($name)
            [Environment]::SetEnvironmentVariable($name, $envTarget[$name])
        }
        return Get-DevBuild
    } finally {
        foreach ($name in $saved.Keys) {
            [Environment]::SetEnvironmentVariable($name, ($saved[$name] ?? [NullString]::Value))
        }
    }
}

function Test-DevApplicationDigest([string]$Receipt, [string]$Executable) {
    if ((Get-Item -LiteralPath $Receipt).Length -gt 128) { return $false }
    $expected = [IO.File]::ReadAllText($Receipt).Trim()
    return $expected -match '^[0-9a-f]{64}$' -and $expected -eq (Get-FileHash -LiteralPath $Executable).Hash
}

function Get-DevBuild {
    . (Join-Path $PSScriptRoot 'dependency-tools.ps1')
    $digest = Get-SourceFingerprint $repo
    $build = Join-Path $root ('builds/' + $digest.Substring(0,16))
    $exe = Join-Path $build 'asterhand.exe'
    $receipt = Join-Path $build 'application.sha256'
    Assert-DevPath $exe
    Assert-DevPath $receipt
    [IO.Directory]::CreateDirectory($build) | Out-Null
    $building = -not (Test-Path -LiteralPath $receipt)
    if ($building) {
        $flags = "-s -w -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=$digest"
        & $Go -C $repo build -trimpath -ldflags $flags -o $exe ./cmd/asterhand
        if ($LASTEXITCODE -ne 0) { throw 'Failed to build the development node.' }
    } elseif (-not (Test-DevApplicationDigest $receipt $exe)) {
        throw "Application digest mismatch in $build"
    }
    $pendingDecoder = $null
    $pendingHost = $null
    $pendingManagement = $null
    try {
        if (-not (Test-DevMediaDecoder $build $digest)) {
            $pendingDecoder = Join-Path $build 'media-decoder.json'
            & (Join-Path $PSScriptRoot 'build-media-decoder.ps1') -Go $Go -OutputDirectory $build -SourceDigest $digest | Out-Host
            if (-not (Test-DevMediaDecoder $build $digest)) { throw 'Built media decoder failed validation.' }
        }
        if (-not $Headless -and -not (Test-DevInputHost $build $digest)) {
            $pendingHost = Join-Path $build 'input-host.json'
            & (Join-Path $PSScriptRoot 'build-input-host.ps1') -Go $Go -OutputDirectory $build -SourceDigest $digest -SkipMediaDecoder | Out-Host
            if (-not (Test-DevInputHost $build $digest)) { throw 'Built input host failed validation.' }
        }
        if (-not $Headless -and -not (Test-DevInputHost $build $digest -WithManagement)) {
            $pendingManagement = Join-Path $build 'management-host.json'
            & (Join-Path $PSScriptRoot 'build-management-host.ps1') -Go $Go -OutputDirectory $build -SourceDigest $digest | Out-Host
            if (-not (Test-DevInputHost $build $digest -WithManagement)) { throw 'Built management host failed validation.' }
        }
        if ($digest -ne (Get-SourceFingerprint $repo)) {
            if (-not $Headless -or -not $building) { throw 'Source changed during the build. Run again.' }
            Write-Warning 'Source changed during the headless build. Both nodes will share the same binary without caching this build.'
        } elseif ($building) {
            $temporary = "$receipt.tmp"
            Assert-DevPath $temporary
            [IO.File]::WriteAllText($temporary,(Get-FileHash -LiteralPath $exe).Hash)
            [IO.File]::Move($temporary,$receipt,$true)
        }
        $pendingDecoder = $null
        $pendingHost = $null
        $pendingManagement = $null
    } finally {
        foreach ($pending in @($pendingDecoder, $pendingHost, $pendingManagement)) {
            if ($pending -and (Test-Path -LiteralPath $pending)) {
                Assert-DevPath $pending
                [IO.File]::Delete($pending)
            }
        }
    }
    return $exe
}

function Get-DevRuntimeOptions {
    . (Join-Path $PSScriptRoot 'dependency-tools.ps1')
    . (Join-Path $PSScriptRoot 'local-build-cache.ps1')
    . (Join-Path $PSScriptRoot 'local-runtime-cache.ps1')
    $catalog = Read-DependencyCatalog (Join-Path $repo 'packaging/dependencies.json')
    $directory = $RuntimeDirectory
    if (-not $directory) {
        $directory = Find-LocalRuntime $ProgramDirectory (Get-LocalRuntimeKey $repo) $catalog
    }
    if (-not $directory) {
        Write-Warning 'No cached runtime. Node groups are available. Use -RuntimeDirectory for model chat.'
        return
    }
    $directory = (Get-Item -LiteralPath $directory).FullName
    $provider = ($catalog.components | Where-Object id -eq 'deepseek-provider').package
    $options = @{
        node_path = (Join-Path $directory 'node/node.exe')
        entry_path = (Join-Path $directory 'node_modules/openclaw/openclaw.mjs')
        plugin_path = (Join-Path $repo 'plugins/asterhand-tools')
        provider_paths = @{deepseek=(Join-Path $directory "node_modules/$provider")}
    }
    foreach ($path in @($options.node_path,$options.entry_path,$options.provider_paths.deepseek)) {
        if (-not (Test-Path -LiteralPath $path)) { throw "Missing runtime component: $path" }
    }
    $outputFile = Join-Path $root 'runtime-options.json'
    Assert-DevPath $outputFile
    $options | ConvertTo-Json | Set-Content -LiteralPath $outputFile -Encoding utf8NoBOM
    return $outputFile
}

function Open-DevServiceGuard($Instance) {
    $lock = Join-Path $Instance.Data 'service.lock'
    Assert-DevPath $lock
    if (Test-Path -LiteralPath $lock) {
        return [IO.File]::Open($lock, 'Open', 'ReadWrite', 'None')
    }
}

function Get-DevProcess($Instance, [switch]$ForStart) {
    if (-not (Test-Path -LiteralPath $Instance.Record)) { return }
    Assert-DevPath $Instance.Record
    $recordTime = (Get-Item -LiteralPath $Instance.Record).LastWriteTimeUtc
    $raw = Get-Content -LiteralPath $Instance.Record -Raw
    try {
        $record = $raw | ConvertFrom-Json
        if (-not $record.development -or -not $record.address -or -not $record.pid) { throw 'Incomplete runtime record.' }
    } catch {
        if (-not $ForStart) { throw "Invalid runtime metadata for $($Instance.Name)" }
        # Only a fresh launch may recover an abandoned record. Never infer a
        # PID from broken metadata or stop another process to make room.
        $guardFile = Open-DevServiceGuard $Instance
        if ($guardFile) { $guardFile.Dispose() }
        return
    }
    if ($record.development -cne $Instance.Name -or $record.address -ne $Instance.Address -or $record.pid -le 0) {
        throw "Unexpected runtime metadata for $($Instance.Name)"
    }
    $running = Get-Process -Id $record.pid -ErrorAction SilentlyContinue
    if (-not $running) { return }
    # A newer process cannot own this record, even when the PID was recycled.
    $started = $running.StartTime
    if ($started -and $started.ToUniversalTime() -gt $recordTime) { return }
    $path = $running.Path
    if (-not $path) { throw 'Cannot verify the recorded process path. No action taken.' }
    $relative = [IO.Path]::GetRelativePath($root, $path).Replace('\','/')
    if ($relative -notmatch '^builds/[0-9a-f]{16}/asterhand\.exe$') {
        throw "PID does not belong to group $Group. No action taken."
    }
    $config = Get-Content -LiteralPath (Join-Path $Instance.Data 'config.json') -Raw | ConvertFrom-Json
    $health = Invoke-RestMethod "http://$($Instance.Address)/health" -NoProxy -MaximumRedirection 0 -TimeoutSec 3
    if ($health.pid -ne $running.Id -or $health.node_id -cne $config.node_id -or -not $config.node_id) {
        throw 'Development node health check identity mismatch.'
    }
    return $running
}

function Stop-DevNode($Instance, $Running) {
    $url = "http://$($Instance.Address)"
    $session = [Microsoft.PowerShell.Commands.WebRequestSession]::new()
    $params = @{Method='POST'; WebSession=$session; ContentType='application/json'; NoProxy=$true; MaximumRedirection=0; TimeoutSec=5}
    $login = @{token=[IO.File]::ReadAllText((Join-Path $Instance.Data 'web-login.token'))} | ConvertTo-Json
    $auth = Invoke-RestMethod "$url/api/login" @params -Headers @{Origin=$url} -Body $login
    $null = Invoke-RestMethod "$url/api/stop" @params -Body '{}' -Headers @{Origin=$url; 'X-Asterhand-CSRF'=$auth.csrf}
    if (-not $Running.WaitForExit(60000)) { throw "Timeout stopping $($Instance.Name). The process was left intact." }
}

function Start-DevNode($Instance, $Executable, $Options) {
    [IO.Directory]::CreateDirectory($Instance.Directory) | Out-Null
    $stdout = Join-Path $Instance.Directory 'startup.log'
    $stderr = Join-Path $Instance.Directory 'error.log'
    Assert-DevPath $stdout
    Assert-DevPath $stderr
    $arguments = @('dev-node','--manifest',('"' + $manifest + '"'),'--instance',$Instance.Name)
    if ($Headless) { $arguments += '--headless' }
    if ($Options) { $arguments += @('--runtime-options',('"' + $Options + '"')) }
    $install = Join-Path $ProgramDirectory 'installation.json'
    if (Test-Path -LiteralPath $install) {
        $normal = (Get-Content -LiteralPath $install -Raw | ConvertFrom-Json).Data
        if (-not [IO.Path]::IsPathFullyQualified($normal) -or $normal -match '["\r\n]') { throw 'Invalid installation data path.' }
        $arguments += @('--installed-home',('"' + [IO.Path]::TrimEndingDirectorySeparator($normal) + '"'))
    }
    $running = Start-Process -FilePath $Executable -ArgumentList $arguments -WorkingDirectory $Instance.Directory -PassThru -WindowStyle Hidden -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    $ready = $false
    try {
        $until = [DateTime]::UtcNow.AddSeconds(30)
        while ([DateTime]::UtcNow -lt $until -and -not $running.HasExited) {
            Start-Sleep -Milliseconds 150
            try { $verified = Get-DevProcess $Instance }
            catch { continue }
            if ($verified -and $verified.Id -eq $running.Id -and -not $running.HasExited) {
                $ready = $true
                return $running
            }
        }
        throw "Development node $($Instance.Name) did not start. Check $stderr"
    } finally {
        # Only the original handle returned by this launch is eligible for cleanup.
        if (-not $ready -and -not $running.HasExited) {
            $running.Kill()
            if (-not $running.WaitForExit(5000)) { throw "Unconfirmed startup cleanup of $($Instance.Name)." }
        }
    }
}

function Get-DevCacheFiles($Directory) {
    if ($Directory.Name -cnotmatch '^[0-9a-f]{16}$' -or $Directory.Attributes -band [IO.FileAttributes]::ReparsePoint) { return }
    $build = $Directory.FullName
    Assert-DevPath $build
    $files = @(Get-ChildItem -LiteralPath $build -Force)
    foreach ($file in $files) {
        if ($file.PSIsContainer -or $file.Attributes -band [IO.FileAttributes]::ReparsePoint) { return }
    }
    $actual = (@($files | ForEach-Object Name | Sort-Object)) -join '|'
    $shapes = @{
        legacy2   = (@('asterhand.exe','application.sha256') | Sort-Object) -join '|'
        headless4 = (@('asterhand.exe','application.sha256','AsterhandMediaDecoder.exe','media-decoder.json') | Sort-Object) -join '|'
        legacy4   = (@('asterhand.exe','application.sha256','AsterhandInputHost.exe','input-host.json') | Sort-Object) -join '|'
        legacy6   = (@('asterhand.exe','application.sha256','AsterhandInputHost.exe','input-host.json','AsterhandRecorder.exe','recorder.json') | Sort-Object) -join '|'
        desktop8  = (@('asterhand.exe','application.sha256','AsterhandInputHost.exe','input-host.json','AsterhandRecorder.exe','recorder.json','AsterhandMediaDecoder.exe','media-decoder.json') | Sort-Object) -join '|'
    }
    $shapes.desktop10 = (($shapes.desktop8.Split('|') + @('AsterhandManagementHost.exe','management-host.json')) | Sort-Object) -join '|'
    $matched = $shapes.GetEnumerator() | Where-Object { $_.Value -ceq $actual } | Select-Object -First 1
    if (-not $matched) { return }
    $shape = $matched.Key
    if (-not (Test-DevApplicationDigest (Join-Path $build 'application.sha256') (Join-Path $build 'asterhand.exe'))) { return }
    if ($shape -eq 'headless4' -and -not (Test-DevMediaDecoder $build '')) { return }
    if ($shape -eq 'legacy4' -and -not (Test-DevInputHost $build '' -Legacy)) { return }
    if ($shape -eq 'legacy6' -and -not (Test-DevInputHost $build '' -AllowWithoutDecoder)) { return }
    if ($shape -eq 'desktop8' -and -not (Test-DevInputHost $build '')) { return }
    if ($shape -eq 'desktop10' -and -not (Test-DevInputHost $build '' -WithManagement)) { return }
    return $files
}

function Clear-DevBuildCache {
    if ($Node) { throw 'Clean applies to the entire stopped group. Omit -Node.' }
    $builds = Join-Path $root 'builds'
    Assert-DevPath $builds
    if (-not (Test-Path -LiteralPath $builds -PathType Container)) { return }
    $guards = [Collections.Generic.List[IO.FileStream]]::new()
    try {
        foreach ($instance in Get-DevGroup -AllNodes) {
            if (Get-DevProcess $instance) { throw 'Stop the development group before cleaning its build cache.' }
            $guardFile = Open-DevServiceGuard $instance
            if ($guardFile) { $guards.Add($guardFile) }
        }
        . (Join-Path $PSScriptRoot 'dependency-tools.ps1')
        $current = (Get-SourceFingerprint $repo).Substring(0,16)
        $keep = 2
        foreach ($dir in Get-ChildItem -LiteralPath $builds -Directory -Force | Sort-Object LastWriteTimeUtc -Descending) {
            $handles = [Collections.Generic.List[IO.FileStream]]::new()
            try {
                $files = @(Get-DevCacheFiles $dir)
                if (-not $files.Count) { continue }
                if ($keep -gt 0) { $keep--; continue }
                if ($dir.Name -eq $current) { continue }
                # No active image or reader may be using any part of this build.
                foreach ($file in $files) {
                    $handles.Add([IO.File]::Open($file.FullName, 'Open', 'ReadWrite', 'Delete'))
                }
                foreach ($file in $files) { [IO.File]::Delete($file.FullName) }
                foreach ($handle in $handles) { $handle.Dispose() }
                $handles.Clear()
                [IO.Directory]::Delete($dir.FullName)
                Write-Host "Removed cached build $($dir.Name)"
            } catch { Write-Warning "Skipped build $($dir.Name): $_" }
            finally { foreach ($handle in $handles) { $handle.Dispose() } }
        }
    } finally { foreach ($guardFile in $guards) { $guardFile.Dispose() } }
}

Assert-DevPath $root
if ($starting) { [IO.Directory]::CreateDirectory($root) | Out-Null }
if (-not (Test-Path -LiteralPath $root)) { throw "Unknown development group: $Group" }
$guard = [IO.File]::Open((Join-Path $root '.run.lock'),'OpenOrCreate','ReadWrite','None')
try {
    $targets = @(Get-DevGroup)
    if (-not $targets.Count) { throw "The current group has no node $Node." }
    if ($Action -eq 'Clean') { Clear-DevBuildCache; return }
    if ($starting) {
        $application = Get-DevApplication
        $runtimeOptions = Get-DevRuntimeOptions
    }
    $failures = [Collections.Generic.List[string]]::new()
    foreach ($instance in $targets) {
        try {
            $process = Get-DevProcess $instance -ForStart:$starting
            if ($process -and $Action -in @('Restart','Stop')) {
                Stop-DevNode $instance $process
                $process = $null
            }
            if ($starting -and -not $process) {
                $process = Start-DevNode $instance $application $runtimeOptions
            }
            if (-not $process) {
                if ($Action -eq 'Open') { throw "$($instance.Name) is stopped." }
                Write-Host "$($instance.Name) stopped"
                continue
            }
            Write-Host "$($instance.Name) PID $($process.Id) | Web http://$($instance.Address) | Peer https://$($instance.Peer)"
            if ($Action -eq 'Open' -or ($starting -and -not $NoOpen -and -not $Headless)) {
                $openArgs = @('open', '--home', $instance.Data)
                if ($Browser) { $openArgs += '--browser' }
                & $process.Path @openArgs
                if ($LASTEXITCODE -ne 0) { throw 'Could not open the requested management interface.' }
            }
        } catch {
            $failures.Add("$($instance.Name): $_")
        }
    }
    if ($failures.Count -gt 0) { throw ($failures -join [Environment]::NewLine) }
} finally {
    $guard.Dispose()
}
