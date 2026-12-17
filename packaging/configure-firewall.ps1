#requires -Version 5.1
[CmdletBinding()]
param(
    [switch]$Apply,
    [switch]$NoPrompt,
    [switch]$Check
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

if ($Apply -and $Check) { throw 'Apply and Check cannot be combined.' }

$ruleName = 'Asterhand-Tailnet-TCP-17433'
$installation = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'installation.json') -Raw | ConvertFrom-Json
$executable = [IO.Path]::GetFullPath([string]$installation.executable)
$prefix = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot 'versions')).TrimEnd('\') + '\'
if (-not $executable.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) { throw 'Invalid executable path.' }

function Test-FirewallProgramMatch([string]$RuleProgram, [string]$TargetExecutable) {
    if ([string]::IsNullOrWhiteSpace($RuleProgram)) { return $false }
    $trimmed = $RuleProgram.Trim()
    if ($trimmed -eq 'Any' -or $trimmed -eq 'System') { return $false }
    $expanded = [Environment]::ExpandEnvironmentVariables($trimmed)
    if (-not [IO.Path]::IsPathRooted($expanded)) { return $false }
    try { $normalized = [IO.Path]::GetFullPath($expanded) } catch { return $false }
    return [StringComparer]::OrdinalIgnoreCase.Equals($normalized, $TargetExecutable)
}

function Test-FirewallManagedAsterhandProgram([string]$RuleProgram, [string]$VersionsPrefix) {
    if ([string]::IsNullOrWhiteSpace($RuleProgram)) { return $false }
    $trimmed = $RuleProgram.Trim()
    if ($trimmed -eq 'Any' -or $trimmed -eq 'System') { return $false }
    $expanded = [Environment]::ExpandEnvironmentVariables($trimmed)
    if (-not [IO.Path]::IsPathRooted($expanded)) { return $false }
    try { $normalized = [IO.Path]::GetFullPath($expanded) } catch { return $false }
    return $normalized.StartsWith($VersionsPrefix, [StringComparison]::OrdinalIgnoreCase) -and ([IO.Path]::GetFileName($normalized) -ieq 'asterhand.exe')
}

function Test-TailnetRemoteAddresses([object[]]$Addresses) {
    if ($Addresses.Count -ne 2) { return $false }
    $hasIPv4 = $false
    $hasIPv6 = $false
    foreach ($addr in $Addresses) {
        $text = ([string]$addr).Trim()
        if ($text -ieq '100.64.0.0/255.192.0.0' -or $text -ieq '100.64.0.0/10') { $hasIPv4 = $true }
        elseif ($text -ieq 'fd7a:115c:a1e0::/48') { $hasIPv6 = $true }
    }
    return $hasIPv4 -and $hasIPv6
}

function Get-ConflictingFirewallBlockRules([string]$TargetExecutable, [string]$VersionsPrefix, [switch]$IncludeManagedVersions) {
    $matched = New-Object System.Collections.Generic.List[object]
    $blockRules = @(Get-NetFirewallRule -Direction Inbound -Action Block -Enabled True -ErrorAction SilentlyContinue)
    foreach ($rule in $blockRules) {
        $filters = @($rule | Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue)
        foreach ($filter in $filters) {
            $prog = [string]$filter.Program
            $hit = (Test-FirewallProgramMatch $prog $TargetExecutable) -or ($IncludeManagedVersions -and (Test-FirewallManagedAsterhandProgram $prog $VersionsPrefix))
            if ($hit) {
                $matched.Add($rule)
                break
            }
        }
    }
    return $matched.ToArray()
}

function Test-TailnetFirewallRuleValid([string]$Name, [string]$TargetExecutable) {
    $rules = @(Get-NetFirewallRule -Name $Name -ErrorAction SilentlyContinue)
    if ($rules.Count -ne 1) { return $false }
    $rule = $rules[0]
    if (([string]$rule.Enabled -ine 'True') -or ([string]$rule.Direction -ine 'Inbound') -or ([string]$rule.Action -ine 'Allow') -or ([string]$rule.Profile -ine 'Any')) {
        return $false
    }
    $portFilters = @($rule | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue)
    if ($portFilters.Count -ne 1) { return $false }
    $localPorts = @($portFilters[0].LocalPort)
    $remotePorts = @($portFilters[0].RemotePort)
    if (([string]$portFilters[0].Protocol -ine 'TCP') -or $localPorts.Count -ne 1 -or ([string]$localPorts[0] -ne '17433') -or $remotePorts.Count -ne 1 -or ([string]$remotePorts[0] -ine 'Any')) {
        return $false
    }
    $addrFilters = @($rule | Get-NetFirewallAddressFilter -ErrorAction SilentlyContinue)
    if ($addrFilters.Count -ne 1) { return $false }
    $localAddrs = @($addrFilters[0].LocalAddress)
    if ($localAddrs.Count -ne 1 -or ([string]$localAddrs[0] -ine 'Any') -or (-not (Test-TailnetRemoteAddresses @($addrFilters[0].RemoteAddress)))) {
        return $false
    }
    $appFilters = @($rule | Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue)
    if ($appFilters.Count -ne 1) { return $false }
    return (Test-FirewallProgramMatch ([string]$appFilters[0].Program) $TargetExecutable)
}

function Get-TailnetFirewallCompliance([string]$Name, [string]$TargetExecutable, [string]$VersionsPrefix) {
    $ruleValid = Test-TailnetFirewallRuleValid $Name $TargetExecutable
    $blocking = @(Get-ConflictingFirewallBlockRules $TargetExecutable $VersionsPrefix)
    return [pscustomobject]@{
        Compliant     = ($ruleValid -and $blocking.Count -eq 0)
        RuleValid     = $ruleValid
        BlockingCount = $blocking.Count
    }
}

function Test-CurrentProcessElevated {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Invoke-ApplyTailnetFirewallRule([string]$Name, [string]$TargetExecutable, [string]$VersionsPrefix) {
    $existing = @(Get-NetFirewallRule -Name $Name -ErrorAction SilentlyContinue)
    if ($existing.Count -gt 0) { $existing | Remove-NetFirewallRule }
    New-NetFirewallRule -Name $Name -DisplayName 'Asterhand from Tailscale devices' -Direction Inbound -Action Allow -Protocol TCP -LocalPort 17433 -Program $TargetExecutable -RemoteAddress '100.64.0.0/10','fd7a:115c:a1e0::/48' -Profile Any | Out-Null
    $blocking = @(Get-ConflictingFirewallBlockRules $TargetExecutable $VersionsPrefix -IncludeManagedVersions)
    if ($blocking.Count -gt 0) {
        $blocking | Remove-NetFirewallRule
        Write-Host ("Removed {0} conflicting Windows Firewall inbound Block rule(s) for Asterhand." -f $blocking.Count)
    }
    Write-Host 'The Tailscale-only Asterhand firewall rule is active. Tailnet ACLs must also allow this connection.'
}

if ($Check) {
    $state = Get-TailnetFirewallCompliance $ruleName $executable $prefix
    if ($state.Compliant) {
        Write-Host 'The Tailscale-only Asterhand firewall rule is active for the current version with no conflicting block rules.'
        exit 0
    }
    $reasons = New-Object System.Collections.Generic.List[string]
    if (-not $state.RuleValid) { $reasons.Add('allow rule missing or points to a different version') }
    if ($state.BlockingCount -gt 0) { $reasons.Add(("{0} conflicting inbound Block rule(s)" -f $state.BlockingCount)) }
    Write-Host ("Tailscale firewall rule needs update: {0}." -f ($reasons -join '; '))
    exit 1
}

if ($Apply) {
    Invoke-ApplyTailnetFirewallRule $ruleName $executable $prefix
    return
}

$compliance = Get-TailnetFirewallCompliance $ruleName $executable $prefix
if ($compliance.Compliant) {
    Write-Host 'The Tailscale-only Asterhand firewall rule is already active for the current version with no conflicting block rules.'
    return
}

if (-not $NoPrompt) {
    Write-Host 'This updates one Windows firewall rule: inbound TCP 17433 to Asterhand, only from Tailscale address ranges, and removes any conflicting inbound Block rules for this installation.'
    $choice = Read-Host 'Apply this rule with administrator approval? [y/N]'
    if ($choice -notmatch '^[yY]') { return }
}

if (Test-CurrentProcessElevated) {
    Invoke-ApplyTailnetFirewallRule $ruleName $executable $prefix
    return
}

if (-not [Environment]::UserInteractive) {
    throw 'Administrator approval is required to update the Windows Firewall rule, but this session is non-interactive.'
}

$windowsPowerShell = Join-Path $env:WINDIR 'System32\WindowsPowerShell\v1.0\powershell.exe'
$proc = Start-Process -FilePath $windowsPowerShell -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-File',('"' + $PSCommandPath + '"'),'-Apply') -Verb RunAs -WindowStyle Hidden -PassThru -Wait
if ($null -eq $proc -or $proc.ExitCode -ne 0) {
    $code = if ($null -ne $proc) { $proc.ExitCode } else { 'unknown' }
    throw "Elevated firewall configuration failed (exit code: $code)."
}
$verified = Get-TailnetFirewallCompliance $ruleName $executable $prefix
if (-not $verified.Compliant) {
    throw 'Firewall configuration completed, but the expected Tailscale allow rule or block-rule cleanup could not be verified.'
}
Write-Host 'The Tailscale-only Asterhand firewall rule is active. Tailnet ACLs must also allow this connection.'
