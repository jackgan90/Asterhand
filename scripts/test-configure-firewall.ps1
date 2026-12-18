#requires -Version 5.1
[CmdletBinding()]
param([Parameter(Mandatory)][string]$OutputDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$repo = Split-Path -Parent $PSScriptRoot
$OutputDirectory = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)
if (Test-Path -LiteralPath $OutputDirectory) { throw 'Choose a new firewall test directory.' }
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null

$checks = New-Object System.Collections.Generic.List[string]
function Assert([bool]$Condition, [string]$Message) { if (-not $Condition) { throw $Message } }

$installDir = Join-Path $OutputDirectory 'program space'
$verOld = Join-Path $installDir 'versions\local-old\asterhand.exe'
$verNew = Join-Path $installDir 'versions\local-new\asterhand.exe'
$otherApp = Join-Path $OutputDirectory 'other-app\asterhand.exe'
foreach ($p in @($verOld, $verNew, $otherApp)) {
    New-Item -ItemType Directory -Path (Split-Path -Parent $p) -Force | Out-Null
    Set-Content -LiteralPath $p -Value 'stub' -Encoding ascii
}
Copy-Item -LiteralPath (Join-Path $repo 'packaging\configure-firewall.ps1') -Destination (Join-Path $installDir 'configure-firewall.ps1')
$scriptPath = Join-Path $installDir 'configure-firewall.ps1'

function Write-InstallRecord([string]$ExecutablePath) {
    @{ schema = 1; executable = $ExecutablePath; data = (Join-Path $OutputDirectory 'data') } |
        ConvertTo-Json | Set-Content -LiteralPath (Join-Path $installDir 'installation.json') -Encoding utf8
}

function New-MockRule {
    param(
        [Parameter(Mandatory)][string]$Id,
        [Parameter(Mandatory)][string]$Name,
        [string]$DisplayName = 'asterhand.exe',
        [string]$Enabled = 'True',
        [string]$Direction = 'Inbound',
        [string]$Action = 'Block',
        [string]$Profile = 'Private',
        [string]$Protocol = 'TCP',
        $LocalPort = 'Any',
        $RemotePort = 'Any',
        $LocalAddress = 'Any',
        $RemoteAddress = @('Any'),
        [string]$Program = '',
        [string]$PolicyStoreSourceType = 'Local',
        [string]$Description = ''
    )
    return [pscustomobject]@{
        Id                    = $Id
        Name                  = $Name
        DisplayName           = $DisplayName
        Description           = $Description
        Enabled               = $Enabled
        Direction             = $Direction
        Action                = $Action
        Profile               = $Profile
        Protocol              = $Protocol
        LocalPort             = $LocalPort
        RemotePort            = $RemotePort
        LocalAddress          = $LocalAddress
        RemoteAddress         = $RemoteAddress
        Program               = $Program
        PolicyStoreSourceType = $PolicyStoreSourceType
    }
}

# Run configure-firewall.ps1 in an isolated child scope with mocked NetSecurity cmdlets so the host firewall is never modified.
function Invoke-MockFirewallScript {
    param(
        [hashtable]$State,
        [string[]]$ScriptArgs = @()
    )
    $stateRef = $State
    $harness = {
        param($TargetScript, $ForwardedArgs, $Store)
        function Get-NetFirewallRule {
            param([string]$PolicyStore, [string]$Name, [string]$Direction, [string]$Action, [string]$Enabled)
            $items = @($Store.rules)
            if ($PolicyStore -ne 'ActiveStore') {
                $items = @($items | Where-Object { $_.PolicyStoreSourceType -eq 'Local' })
            }
            if ($Name) { $items = @($items | Where-Object { $_.Name -eq $Name }) }
            if ($Direction) { $items = @($items | Where-Object { $_.Direction -eq $Direction }) }
            if ($Action) { $items = @($items | Where-Object { $_.Action -eq $Action }) }
            if ($Enabled) { $items = @($items | Where-Object { $_.Enabled -eq $Enabled }) }
            return $items
        }
        function Get-NetFirewallPortFilter {
            param([Parameter(ValueFromPipeline)]$AssociatedNetFirewallRule)
            process { return [pscustomobject]@{ Protocol = $AssociatedNetFirewallRule.Protocol; LocalPort = $AssociatedNetFirewallRule.LocalPort; RemotePort = $AssociatedNetFirewallRule.RemotePort } }
        }
        function Get-NetFirewallAddressFilter {
            param([Parameter(ValueFromPipeline)]$AssociatedNetFirewallRule)
            process { return [pscustomobject]@{ LocalAddress = $AssociatedNetFirewallRule.LocalAddress; RemoteAddress = $AssociatedNetFirewallRule.RemoteAddress } }
        }
        function Get-NetFirewallApplicationFilter {
            param([Parameter(ValueFromPipeline)]$AssociatedNetFirewallRule)
            process { return [pscustomobject]@{ Program = $AssociatedNetFirewallRule.Program } }
        }
        function Remove-NetFirewallRule {
            param([Parameter(ValueFromPipeline)]$InputObject)
            process {
                if ($InputObject.PolicyStoreSourceType -ne 'Local') {
                    throw "Refused to remove non-local rule: $($InputObject.Id)"
                }
                $Store.removed.Add($InputObject.Id)
                $Store.rules = @($Store.rules | Where-Object { $_.Id -ne $InputObject.Id })
            }
        }
        function New-NetFirewallRule {
            param([string]$Name, [string]$DisplayName, [string]$Description, [string]$Direction, [string]$Action, [string]$Protocol, [string]$LocalPort, [string]$Program, [string[]]$RemoteAddress, [string]$Profile)
            $normalizedRemote = @($RemoteAddress | ForEach-Object { if ($_ -eq '100.64.0.0/10') { '100.64.0.0/255.192.0.0' } else { $_ } })
            $rule = [pscustomobject]@{
                Id                    = ('created-' + $Store.nextId++)
                Name                  = $Name
                DisplayName           = $DisplayName
                Description           = $Description
                Enabled               = 'True'
                Direction             = $Direction
                Action                = $Action
                Profile               = $Profile
                Protocol              = $Protocol
                LocalPort             = $LocalPort
                RemotePort            = 'Any'
                LocalAddress          = 'Any'
                RemoteAddress         = $normalizedRemote
                Program               = $Program
                PolicyStoreSourceType = 'Local'
            }
            $Store.rules = @($Store.rules) + @($rule)
            $Store.created.Add($rule)
            return $rule
        }
        function Start-Process {
            param($FilePath, $ArgumentList, $Verb, $WindowStyle, [switch]$PassThru, [switch]$Wait)
            $Store.elevations.Add(@{ FilePath = $FilePath; ArgumentList = @($ArgumentList); Verb = $Verb })
            if ($Store.elevationAction) { & $Store.elevationAction $Store }
            return [pscustomobject]@{ ExitCode = $Store.elevationExitCode }
        }

        $params = @{}
        foreach ($arg in $ForwardedArgs) { $params[$arg.TrimStart('-')] = $true }
        $Store.warnings.Clear()
        $capturedWarnings = $null
        $global:LASTEXITCODE = 0
        & $TargetScript @params -WarningVariable capturedWarnings -WarningAction SilentlyContinue
        foreach ($w in @($capturedWarnings)) {
            if ($null -ne $w) { $Store.warnings.Add([string]$w) }
        }
        return $global:LASTEXITCODE
    }
    return (& $harness $scriptPath $ScriptArgs $stateRef)
}

function New-MockState([object[]]$InitialRules) {
    return @{
        rules             = @($InitialRules)
        removed           = New-Object System.Collections.Generic.List[string]
        created           = New-Object System.Collections.Generic.List[object]
        elevations        = New-Object System.Collections.Generic.List[object]
        warnings          = New-Object System.Collections.Generic.List[string]
        nextId            = 1
        elevationExitCode = 0
        elevationAction   = $null
    }
}

$report = [ordered]@{ status = 'running'; powershell = $PSVersionTable.PSVersion.ToString(); checks = $checks; boundaries = 'mocked-netsecurity-cmdlets; host-firewall-untouched' }
try {
    # 1. Invalid executable outside versions/ is rejected.
    Write-InstallRecord $otherApp
    $threw = $false
    try { $null = Invoke-MockFirewallScript -State (New-MockState @()) -ScriptArgs @('-Check') }
    catch { if ($_.Exception.Message -match 'Invalid executable path') { $threw = $true } else { throw } }
    Assert $threw 'Executable outside versions\ must be rejected.'
    $checks.Add('rejects-executable-outside-versions-directory')

    # 2. Apply and Check cannot be combined.
    Write-InstallRecord $verNew
    $threw = $false
    try { $null = Invoke-MockFirewallScript -State (New-MockState @()) -ScriptArgs @('-Apply','-Check') }
    catch { if ($_.Exception.Message -match 'cannot be combined') { $threw = $true } else { throw } }
    Assert $threw 'Apply and Check must be mutually exclusive.'
    $checks.Add('rejects-apply-and-check-combination')

    # 3. Missing rule fails -Check with exit code 1.
    $stateMissing = New-MockState @()
    $code = Invoke-MockFirewallScript -State $stateMissing -ScriptArgs @('-Check')
    Assert ($code -eq 1 -and $stateMissing.warnings.Count -eq 0) "Expected -Check exit 1 with no conflict warnings when rule is missing, got $code."
    $checks.Add('check-fails-when-rule-missing')

    # 4. Non-conflicting manual Block rules (UDP, other TCP ports, non-Tailnet IPs, non-ephemeral RemotePort, old version, external app, disabled/outbound) are NEVER flagged as conflicts and NEVER deleted.
    $nonConflictingState = New-MockState @(
        (New-MockRule -Id 'old-allow' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'Asterhand from Tailscale devices' -Action 'Allow' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48') -Program $verOld),
        (New-MockRule -Id 'block-udp' -Name 'manual-udp' -DisplayName 'Block Asterhand UDP' -Profile 'Any' -Protocol 'UDP' -LocalPort 'Any' -Program $verNew),
        (New-MockRule -Id 'block-other-port' -Name 'manual-17432' -DisplayName 'Block Asterhand Web Port' -Profile 'Any' -Protocol 'TCP' -LocalPort '17432' -Program $verNew),
        (New-MockRule -Id 'block-port-range-miss' -Name 'manual-range-miss' -DisplayName 'Block Other Port Range' -Profile 'Any' -Protocol 'TCP' -LocalPort '17434-18000' -Program $verNew),
        (New-MockRule -Id 'block-non-tailnet-v4' -Name 'manual-lan-v4' -DisplayName 'Block LAN IPv4' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('192.168.1.0/24','10.0.0.0/8','100.128.0.0/10','100.0.0.0/10') -Program $verNew),
        (New-MockRule -Id 'block-non-tailnet-v6' -Name 'manual-lan-v6' -DisplayName 'Block Non-Tailnet IPv6' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('fe80::/10','fd7a:115c:a1e1::/48','2001:db8::/32') -Program $verNew),
        (New-MockRule -Id 'block-non-tailnet-local' -Name 'manual-local-loopback' -DisplayName 'Block Loopback LocalAddr' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -LocalAddress '127.0.0.1' -RemoteAddress @('Any') -Program $verNew),
        (New-MockRule -Id 'block-family-mismatch' -Name 'manual-v4-local-v6-remote' -DisplayName 'Mismatched IP Family' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -LocalAddress '100.64.0.1' -RemoteAddress @('fd7a:115c:a1e0::1') -Program $verNew),
        (New-MockRule -Id 'block-numeric-udp' -Name 'manual-proto-17' -DisplayName 'Numeric UDP 17' -Profile 'Any' -Protocol '17' -LocalPort '17433' -RemoteAddress @('Any') -Program $verNew),
        (New-MockRule -Id 'block-rpc-port' -Name 'manual-rpc-port' -DisplayName 'RPC Dynamic Port' -Profile 'Any' -Protocol 'TCP' -LocalPort 'RPC' -RemoteAddress @('Any') -Program $verNew),
        (New-MockRule -Id 'block-non-tailnet-range' -Name 'manual-v4-range-miss' -DisplayName 'Non-Tailnet Range' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('192.168.1.1-192.168.1.50') -Program $verNew),
        (New-MockRule -Id 'block-remote-port-443' -Name 'manual-rport-443' -DisplayName 'Block RemotePort 443' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemotePort '443' -RemoteAddress @('Any') -Program $verNew),
        (New-MockRule -Id 'block-old-version' -Name 'old-ver-block' -DisplayName 'Old Version Block' -Profile 'Private' -Protocol 'TCP' -LocalPort 'Any' -Program $verOld),
        (New-MockRule -Id 'block-external-app' -Name 'ext-app-block' -DisplayName 'External App Block' -Profile 'Private' -Protocol 'TCP' -LocalPort 'Any' -Program $otherApp),
        (New-MockRule -Id 'block-disabled' -Name 'disabled-block' -DisplayName 'Disabled Block' -Enabled 'False' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -Program $verNew),
        (New-MockRule -Id 'block-outbound' -Name 'outbound-block' -DisplayName 'Outbound Block' -Direction 'Outbound' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -Program $verNew)
    )
    $code = Invoke-MockFirewallScript -State $nonConflictingState -ScriptArgs @('-Check')
    Assert ($code -eq 1 -and $nonConflictingState.warnings.Count -eq 0) "Outdated allow rule with only non-conflicting blocks must exit 1 with no conflict warnings, got $code."

    $code = Invoke-MockFirewallScript -State $nonConflictingState -ScriptArgs @('-Apply')
    Assert ($code -eq 0) "Expected -Apply exit 0 when only non-conflicting blocks exist, got $code."
    Assert ($nonConflictingState.created.Count -eq 1) 'Apply must create one replacement Allow rule.'
    Assert ($nonConflictingState.removed.Count -eq 1 -and $nonConflictingState.removed.Contains('old-allow')) 'Apply must remove ONLY the installer-managed Allow rule.'
    Assert ($nonConflictingState.warnings.Count -eq 0) 'Non-conflicting manual Block rules must not produce conflict warnings.'
    $code = Invoke-MockFirewallScript -State $nonConflictingState -ScriptArgs @('-Check')
    Assert ($code -eq 0) "Post-apply -Check must return 0 when only non-conflicting blocks exist, got $code."
    $code = Invoke-MockFirewallScript -State $nonConflictingState -ScriptArgs @('-NoPrompt')
    Assert ($code -eq 0 -and $nonConflictingState.elevations.Count -eq 0 -and $nonConflictingState.created.Count -eq 1) 'Compliant -NoPrompt alongside non-conflicting Block rules must skip elevation.'
    $checks.Add('non-conflicting-block-rules-preserved-and-not-flagged')

    # 5. Conflicting non-installer Block rules (Windows popup TCP Any, manual port range + Tailnet IPv4, manual Tailnet IPv6, GPO Block) are REPORTED and NEVER deleted.
    $stateConflict = New-MockState @(
        (New-MockRule -Id 'old-allow' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'Asterhand from Tailscale devices' -Action 'Allow' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48') -Program $verOld),
        (New-MockRule -Id 'block-popup-tcp' -Name '{popup-rule-guid}' -DisplayName 'asterhand.exe' -Profile 'Private' -Protocol 'TCP' -LocalPort 'Any' -RemoteAddress @('Any') -Program $verNew.ToLowerInvariant()),
        (New-MockRule -Id 'block-range-v4' -Name 'manual-range-v4' -DisplayName 'Manual TCP Range Block' -Profile 'Any' -Protocol 'TCP' -LocalPort '17400-17500' -RemotePort '49152-65535' -RemoteAddress @('100.100.1.5') -Program $verNew),
        (New-MockRule -Id 'block-tailnet-v6' -Name 'manual-tailnet-v6' -DisplayName 'Manual IPv6 Tailnet Block' -Profile 'Public' -Protocol 'Any' -LocalPort 'Any' -RemoteAddress @('fd7a:115c:a1e0::1-fd7a:115c:a1e0::ff') -Program $verNew),
        (New-MockRule -Id 'block-proto6-list' -Name 'manual-proto6-list' -DisplayName 'Numeric TCP 6 Port List' -Profile 'Any' -Protocol '6' -LocalPort @('80','17433') -RemoteAddress @('100.64.0.1-100.64.0.255') -Program $verNew),
        (New-MockRule -Id 'block-gpo' -Name 'gpo-block-17433' -DisplayName 'Corporate GPO Block' -Profile 'Domain' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('100.64.0.0/255.192.0.0') -Program $verNew -PolicyStoreSourceType 'GroupPolicy'),
        (New-MockRule -Id 'keep-udp' -Name 'manual-udp-keep' -DisplayName 'Manual UDP Block' -Profile 'Any' -Protocol 'UDP' -LocalPort 'Any' -Program $verNew)
    )
    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Check')
    Assert ($code -eq 1) "Outdated allow rule + conflicting Block rules must exit 1, got $code."
    $warnText = $stateConflict.warnings -join "`n"
    Assert ($warnText -match 'popup-rule-guid' -and $warnText -match 'manual-range-v4' -and $warnText -match 'manual-tailnet-v6' -and $warnText -match 'manual-proto6-list' -and $warnText -match 'gpo-block-17433' -and $warnText -match 'Group Policy') 'Check warning must report all conflicting external Block rules and GPO note.'
    Assert ($warnText -notmatch 'manual-udp-keep') 'Non-conflicting UDP rule must not be reported as a conflict.'

    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Apply')
    Assert ($code -eq 2) "Apply with remaining non-installer conflicting Block rules must exit 2, got $code."
    Assert ($stateConflict.created.Count -eq 1) 'Apply must still create the updated Allow rule.'
    Assert ($stateConflict.removed.Count -eq 1 -and $stateConflict.removed.Contains('old-allow')) 'Apply must ONLY remove installer-owned old Allow rule and NEVER delete unknown-origin Block rules.'
    $remainingIds = @($stateConflict.rules | ForEach-Object { $_.Id })
    foreach ($mustKeep in @('block-popup-tcp','block-range-v4','block-tailnet-v6','block-proto6-list','block-gpo','keep-udp')) {
        Assert ($remainingIds -contains $mustKeep) "Rule $mustKeep must not be deleted by Apply."
    }

    # Post-apply -Check must exit 2 (allow valid, conflicts remain) and -NoPrompt must skip UAC and exit 2.
    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Check')
    Assert ($code -eq 2) "Valid allow rule + conflicting external Block rules must return -Check exit 2, got $code."
    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-NoPrompt')
    Assert ($code -eq 2 -and $stateConflict.elevations.Count -eq 0 -and $stateConflict.created.Count -eq 1 -and $stateConflict.removed.Count -eq 1) 'Valid allow rule + conflicting external Block rules must skip UAC and exit 2 in -NoPrompt.'
    $checks.Add('conflicting-external-block-rules-reported-only-never-deleted-and-skip-uac-when-allow-valid')

    # 6. Installer-owned local rule tampered to Block is safely replaced; GPO rule with same name is NOT deleted and reported as conflict.
    $stateTamperedLocal = New-MockState @(
        (New-MockRule -Id 'tampered-local' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'Asterhand from Tailscale devices' -Action 'Block' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('Any') -Program $verNew -PolicyStoreSourceType 'Local')
    )
    $code = Invoke-MockFirewallScript -State $stateTamperedLocal -ScriptArgs @('-Check')
    Assert ($code -eq 1 -and $stateTamperedLocal.warnings.Count -eq 0) "Tampered local installer rule must fail -Check with exit 1 and no external conflict warning, got $code."
    $code = Invoke-MockFirewallScript -State $stateTamperedLocal -ScriptArgs @('-Apply')
    Assert ($code -eq 0 -and $stateTamperedLocal.removed.Contains('tampered-local')) 'Apply must replace tampered local installer-managed rule.'
    $code = Invoke-MockFirewallScript -State $stateTamperedLocal -ScriptArgs @('-Check')
    Assert ($code -eq 0) "Post-replace -Check must return 0, got $code."

    $stateGpoSameName = New-MockState @(
        (New-MockRule -Id 'gpo-same-name' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'GPO Block Same Name' -Action 'Block' -Profile 'Domain' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('Any') -Program $verNew -PolicyStoreSourceType 'GroupPolicy')
    )
    $code = Invoke-MockFirewallScript -State $stateGpoSameName -ScriptArgs @('-Apply')
    Assert ($code -eq 2 -and $stateGpoSameName.removed.Count -eq 0 -and $stateGpoSameName.created.Count -eq 1) 'GPO rule with managed name must not be removed and must be reported as conflict (exit 2).'
    $checks.Add('installer-owned-local-rule-replaced-while-gpo-same-name-untouched')

    # 7. Non-compliant -NoPrompt verifies elevated Start-Process arguments (including -ExecutionPolicy Bypass), exit 0 clean, exit 2 conflict-reported, and non-zero failure (when running non-elevated).
    $isAdmin = (New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    if (-not $isAdmin -and [Environment]::UserInteractive) {
        $stateElevateOk = New-MockState @()
        $stateElevateOk.elevationAction = {
            param($s)
            $s.rules = @((New-MockRule -Id 'elevated-allow' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'Asterhand from Tailscale devices' -Action 'Allow' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48') -Program $verNew))
        }
        $code = Invoke-MockFirewallScript -State $stateElevateOk -ScriptArgs @('-NoPrompt')
        Assert ($code -eq 0 -and $stateElevateOk.elevations.Count -eq 1) 'Expected one elevated Start-Process invocation returning 0.'
        $argLine = ($stateElevateOk.elevations[0].ArgumentList -join ' ')
        Assert ($stateElevateOk.elevations[0].Verb -eq 'RunAs' -and $argLine -match '-ExecutionPolicy Bypass' -and $argLine -match '-Apply') "Unexpected elevation args: $argLine"

        # Elevated child updates allow rule and returns 2 because an external conflicting Block rule remains; parent reports conflict and exits 2 without throwing.
        $stateElevateConflict = New-MockState @(
            (New-MockRule -Id 'ext-block-keep' -Name 'user-block-17433' -DisplayName 'User Block 17433' -Profile 'Private' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('Any') -Program $verNew)
        )
        $stateElevateConflict.elevationExitCode = 2
        $stateElevateConflict.elevationAction = {
            param($s)
            $s.rules = @($s.rules) + @((New-MockRule -Id 'elevated-allow-2' -Name 'Asterhand-Tailnet-TCP-17433' -DisplayName 'Asterhand from Tailscale devices' -Action 'Allow' -Profile 'Any' -Protocol 'TCP' -LocalPort '17433' -RemoteAddress @('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48') -Program $verNew))
        }
        $code = Invoke-MockFirewallScript -State $stateElevateConflict -ScriptArgs @('-NoPrompt')
        Assert ($code -eq 2 -and $stateElevateConflict.elevations.Count -eq 1) "Expected elevated conflict flow to return 2, got $code."
        Assert (($stateElevateConflict.warnings -join "`n") -match 'user-block-17433') 'Parent must report remaining external conflicting Block rule after hidden elevated apply.'

        $stateElevateFail = New-MockState @()
        $stateElevateFail.elevationExitCode = 1
        $threw = $false
        try { $null = Invoke-MockFirewallScript -State $stateElevateFail -ScriptArgs @('-NoPrompt') }
        catch { if ($_.Exception.Message -match 'exit code: 1') { $threw = $true } else { throw } }
        Assert $threw 'Non-zero elevated child exit code must fail.'
        $checks.Add('noprompt-elevates-with-bypass-and-verifies-clean-conflict-and-failure')
    } else {
        $checks.Add('noprompt-elevation-branch-skipped-under-elevated-or-noninteractive-host')
    }

    $report.status = 'passed'
} catch {
    $report.status = 'failed'
    $report.error = $_.Exception.Message
    throw
} finally {
    $report | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $OutputDirectory 'configure-firewall-test.json') -Encoding utf8
}
Write-Host "Firewall script regression passed: $($checks.Count) checks ($($PSVersionTable.PSVersion))."
