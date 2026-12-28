#requires -Version 7.0
. (Join-Path $PSScriptRoot 'local-dev-tool.ps1')

function Get-LocalProcessJobInfo {
    param([Alias('Pid')][int]$ProcessId = 0)
    $res = Invoke-AsterhandDevTool -Arguments @('launch', 'probe-job', '--target-pid', ([string]$PID), '--pid', ([string]$ProcessId))
    return [pscustomobject]@{
        InJob             = [bool]$res.in_job
        QueryOk           = [bool]$res.query_ok
        LimitFlags        = [uint32]$res.limit_flags
        KillOnClose       = [bool]$res.kill_on_close
        BreakawayOk       = [bool]$res.breakaway_ok
        SilentBreakawayOk = [bool]$res.silent_breakaway_ok
        KillOnCloseRisk   = [bool]$res.kill_on_close_risk
        PidInCurrentJob   = [string]$res.pid_in_current_job
    }
}

function Test-LocalProcessInCurrentJob {
    param([Parameter(Position = 0)][Alias('Pid')][int]$ProcessId = 0)
    $probe = Get-LocalProcessJobInfo -ProcessId $ProcessId
    return ($probe.PidInCurrentJob -eq 'in_current_job')
}

function Test-LocalProcessInKillOnCloseJob {
    $info = Get-LocalProcessJobInfo
    return [bool]$info.InJob
}

function Test-LocalDesktopShellAvailable {
    if (-not [Environment]::UserInteractive) { return $false }
    $res = Invoke-AsterhandDevTool -Arguments @('launch', 'desktop-shell')
    return [bool]$res.available
}

function Resolve-LocalLaunchMode([string]$RequestedMode, [bool]$InKillOnCloseJob, [bool]$DesktopShellAvailable, [bool]$InAnyJob = $false) {
    $argsList = [Collections.Generic.List[string]]::new()
    $argsList.AddRange([string[]]@('launch', 'resolve-mode', '--mode', $RequestedMode))
    if ($InKillOnCloseJob) { $argsList.Add('--in-kill-job') }
    if ($DesktopShellAvailable) { $argsList.Add('--desktop-shell') }
    if ($InAnyJob) { $argsList.Add('--in-any-job') }
    $res = Invoke-AsterhandDevTool -Arguments $argsList.ToArray()
    return [pscustomobject]@{
        mode    = [string]$res.mode
        reason  = [string]$res.reason
        warning = [string]$res.warning
    }
}

function Assert-LocalDetachedLauncherTarget([string]$InstallDir, [string]$LauncherPath, [string]$Arguments) {
    $res = Invoke-AsterhandDevTool -Arguments @(
        'launch', 'verify-target',
        '--install-dir', $InstallDir,
        '--launcher', $LauncherPath,
        '--args', $Arguments
    )
    return [pscustomobject]@{
        install_dir = [string]$res.install_dir
        launcher    = [string]$res.launcher
        arguments   = [string]$res.arguments
    }
}

function Start-LocalInstalledNode {
    param(
        [Parameter(Mandatory)][string]$InstallDir,
        [Parameter(Mandatory)][string]$ExpectedSourceDigest,
        [ValidateSet('direct','detached')][string]$LaunchMode = 'detached',
        [switch]$AutoSelected,
        [switch]$NoBrowser,
        [string]$DevToolPath
    )
    if ($LaunchMode -eq 'detached') {
        Write-Host 'Starting the installed node detached via Windows Explorer desktop shell and waiting for verification.'
    } else {
        Write-Host 'Starting the installed node directly and waiting for verification.'
    }
    $argsList = [Collections.Generic.List[string]]::new()
    $argsList.AddRange([string[]]@(
        'launch', 'start',
        '--install-dir', $InstallDir,
        '--expected-source', $ExpectedSourceDigest,
        '--mode', $LaunchMode,
        '--caller-pid', ([string]$PID)
    ))
    if ($AutoSelected) { $argsList.Add('--auto-selected') }
    if ($NoBrowser) { $argsList.Add('--no-browser') }
    if ($PSBoundParameters.ContainsKey('DevToolPath')) {
        if (-not (Test-ValidNativeDevToolBinary $DevToolPath)) { throw 'The selected local launch tool is unavailable or invalid.' }
        $res = Invoke-AsterhandDevToolBinary -Executable $DevToolPath -Arguments $argsList.ToArray()
    } else {
        $res = Invoke-AsterhandDevTool -Arguments $argsList.ToArray()
    }
    if ($res.PSObject.Properties['warning'] -and $res.warning) {
        Write-Warning ([string]$res.warning)
    }
    if ($res.PSObject.Properties['job_check'] -and $res.job_check -eq 'desktop_job') {
        Write-Host 'Verified desktop launch in a shared Windows Job Object.'
    }
    Write-Host "Verified running source ($LaunchMode): $ExpectedSourceDigest"
}
