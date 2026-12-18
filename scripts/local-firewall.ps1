#requires -Version 7.0
function Test-LocalTailscaleInstalled {
    if ($env:ProgramFiles) {
        $defaultPath = Join-Path $env:ProgramFiles 'Tailscale\tailscale.exe'
        if (Test-Path -LiteralPath $defaultPath -PathType Leaf) { return $true }
    }
    if (Get-Command 'tailscale.exe' -ErrorAction SilentlyContinue) { return $true }
    return $false
}

function Resolve-LocalFirewallPlan {
    param(
        [ValidateSet('Auto','Apply','Skip')][string]$RequestedMode = 'Auto',
        [bool]$SkipTailscale = $false,
        [bool]$TailscaleInstalled = $false,
        [bool]$InstallTailscale = $false
    )
    switch ($RequestedMode) {
        'Skip' {
            return [pscustomobject]@{ action = 'skip'; reason = 'explicit_skip'; strict = $false }
        }
        'Apply' {
            return [pscustomobject]@{ action = 'apply'; reason = 'explicit_apply'; strict = $true }
        }
        'Auto' {
            if ($SkipTailscale) {
                return [pscustomobject]@{ action = 'skip'; reason = 'skip_tailscale'; strict = $false }
            }
            if ($InstallTailscale) {
                return [pscustomobject]@{ action = 'apply'; reason = 'install_tailscale_requested'; strict = $false }
            }
            if ($TailscaleInstalled) {
                return [pscustomobject]@{ action = 'apply'; reason = 'tailscale_installed'; strict = $false }
            }
            return [pscustomobject]@{ action = 'skip'; reason = 'tailscale_not_installed'; strict = $false }
        }
    }
}

function Invoke-LocalTailscaleFirewallSync {
    param(
        [Parameter(Mandatory)][string]$InstallDir,
        [Parameter(Mandatory)]$Plan
    )
    if ($Plan.action -ne 'apply') {
        return [pscustomobject]@{ status = 'skipped'; reason = [string]$Plan.reason; error = '' }
    }
    $scriptPath = Join-Path $InstallDir 'configure-firewall.ps1'
    $recordPath = Join-Path $InstallDir 'installation.json'
    if (-not (Test-Path -LiteralPath $scriptPath -PathType Leaf) -or -not (Test-Path -LiteralPath $recordPath -PathType Leaf)) {
        if ($Plan.strict) {
            throw "Tailscale firewall configuration requires '$scriptPath' and '$recordPath'."
        }
        return [pscustomobject]@{ status = 'skipped'; reason = 'script_unavailable'; error = '' }
    }
    try {
        $global:LASTEXITCODE = 0
        & $scriptPath -Check
        $checkExit = $LASTEXITCODE
        if ($checkExit -eq 0) {
            Write-Host 'Tailscale firewall rule is already active for this version; skipping UAC.'
            return [pscustomobject]@{ status = 'already_active'; reason = [string]$Plan.reason; error = '' }
        }
        if ($checkExit -eq 2) {
            $conflictMsg = 'Tailscale allow rule is already active for this version, but conflicting non-installer inbound Block rule(s) were detected and left untouched. Review Windows Defender Firewall rules for TCP 17433.'
            if ($Plan.strict) { throw $conflictMsg }
            Write-Warning $conflictMsg
            return [pscustomobject]@{ status = 'conflict'; reason = [string]$Plan.reason; error = $conflictMsg }
        }
        $global:LASTEXITCODE = 0
        & $scriptPath -NoPrompt
        $applyExit = $LASTEXITCODE
        if ($applyExit -eq 2) {
            $conflictMsg = 'Tailscale allow rule was updated for this version, but conflicting non-installer inbound Block rule(s) were detected and left untouched. Review Windows Defender Firewall rules for TCP 17433.'
            if ($Plan.strict) { throw $conflictMsg }
            Write-Warning $conflictMsg
            return [pscustomobject]@{ status = 'applied_with_conflicts'; reason = [string]$Plan.reason; error = $conflictMsg }
        }
        if ($applyExit -ne 0) {
            throw "configure-firewall.ps1 exited with code $applyExit."
        }
        return [pscustomobject]@{ status = 'applied'; reason = [string]$Plan.reason; error = '' }
    } catch {
        $message = $_.Exception.Message
        if ($Plan.strict) { throw }
        Write-Warning ("Tailscale firewall rule was not updated ({0}). Incoming peer connections on TCP 17433 may be blocked until you run: & '{1}'" -f $message, $scriptPath)
        return [pscustomobject]@{ status = 'failed'; reason = [string]$Plan.reason; error = $message }
    }
}
