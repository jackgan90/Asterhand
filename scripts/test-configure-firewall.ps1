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
            param([string]$Name, [string]$Direction, [string]$Action, [string]$Enabled)
            $items = @($Store.rules)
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
                $Store.removed.Add($InputObject.Id)
                $Store.rules = @($Store.rules | Where-Object { $_.Id -ne $InputObject.Id })
            }
        }
        function New-NetFirewallRule {
            param([string]$Name, [string]$DisplayName, [string]$Direction, [string]$Action, [string]$Protocol, [string]$LocalPort, [string]$Program, [string[]]$RemoteAddress, [string]$Profile)
            $normalizedRemote = @($RemoteAddress | ForEach-Object { if ($_ -eq '100.64.0.0/10') { '100.64.0.0/255.192.0.0' } else { $_ } })
            $rule = [pscustomobject]@{
                Id            = ('created-' + $Store.nextId++)
                Name          = $Name
                DisplayName   = $DisplayName
                Enabled       = 'True'
                Direction     = $Direction
                Action        = $Action
                Profile       = $Profile
                Protocol      = $Protocol
                LocalPort     = $LocalPort
                RemotePort    = 'Any'
                LocalAddress  = 'Any'
                RemoteAddress = $normalizedRemote
                Program       = $Program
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
        $global:LASTEXITCODE = 0
        & $TargetScript @params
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

    # 3. Missing rule fails -Check.
    $stateMissing = New-MockState @()
    $code = Invoke-MockFirewallScript -State $stateMissing -ScriptArgs @('-Check')
    Assert ($code -eq 1) "Expected -Check exit 1 when rule is missing, got $code."
    $checks.Add('check-fails-when-rule-missing')

    # 4. Outdated version rule fails -Check; -Apply updates rule and removes conflicting Block rules for managed versions only (leaving external app Block rule untouched).
    $stateConflict = New-MockState @(
        [pscustomobject]@{ Id='old-allow'; Name='Asterhand-Tailnet-TCP-17433'; DisplayName='Asterhand from Tailscale devices'; Enabled='True'; Direction='Inbound'; Action='Allow'; Profile='Any'; Protocol='TCP'; LocalPort='17433'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48'); Program=$verOld },
        [pscustomobject]@{ Id='block-new-tcp'; Name='win-block-1'; DisplayName='asterhand.exe'; Enabled='True'; Direction='Inbound'; Action='Block'; Profile='Private'; Protocol='TCP'; LocalPort='Any'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('Any'); Program=$verNew.ToLowerInvariant() },
        [pscustomobject]@{ Id='block-old-udp'; Name='win-block-2'; DisplayName='asterhand.exe'; Enabled='True'; Direction='Inbound'; Action='Block'; Profile='Private'; Protocol='UDP'; LocalPort='Any'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('Any'); Program=$verOld },
        [pscustomobject]@{ Id='block-external'; Name='win-block-ext'; DisplayName='asterhand.exe'; Enabled='True'; Direction='Inbound'; Action='Block'; Profile='Private'; Protocol='TCP'; LocalPort='Any'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('Any'); Program=$otherApp }
    )
    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Check')
    Assert ($code -eq 1) 'Outdated allow rule + conflicting Block rule must fail -Check.'

    $null = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Apply')
    Assert ($stateConflict.created.Count -eq 1) 'Apply must create one replacement Allow rule.'
    Assert ($stateConflict.removed.Contains('old-allow')) 'Apply must replace previous Allow rule.'
    Assert ($stateConflict.removed.Contains('block-new-tcp')) 'Apply must remove case-insensitive Block rule for active executable.'
    Assert ($stateConflict.removed.Contains('block-old-udp')) 'Apply must remove stale managed version Block rule.'
    Assert (-not $stateConflict.removed.Contains('block-external')) 'Apply must not touch Block rules outside this installation versions directory.'
    $code = Invoke-MockFirewallScript -State $stateConflict -ScriptArgs @('-Check')
    Assert ($code -eq 0) "Post-apply -Check must return 0, got $code."
    $checks.Add('apply-updates-allow-rule-and-cleans-only-managed-block-rules')

    # 5. Valid Allow rule + conflicting Block rule on active executable must STILL fail -Check.
    $stateValidPlusBlock = New-MockState @(
        [pscustomobject]@{ Id='good-allow'; Name='Asterhand-Tailnet-TCP-17433'; DisplayName='Asterhand from Tailscale devices'; Enabled='True'; Direction='Inbound'; Action='Allow'; Profile='Any'; Protocol='TCP'; LocalPort='17433'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48'); Program=$verNew },
        [pscustomobject]@{ Id='block-active'; Name='win-block-active'; DisplayName='asterhand.exe'; Enabled='True'; Direction='Inbound'; Action='Block'; Profile='Private'; Protocol='TCP'; LocalPort='Any'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('Any'); Program=$verNew }
    )
    $code = Invoke-MockFirewallScript -State $stateValidPlusBlock -ScriptArgs @('-Check')
    Assert ($code -eq 1) 'Active Block rule must invalidate compliance even when Allow rule matches.'
    $checks.Add('check-detects-conflicting-block-rule-overriding-valid-allow')

    # 6. Idempotent -NoPrompt skips elevation completely when already compliant.
    $stateCompliant = New-MockState @(
        [pscustomobject]@{ Id='good-allow'; Name='Asterhand-Tailnet-TCP-17433'; DisplayName='Asterhand from Tailscale devices'; Enabled='True'; Direction='Inbound'; Action='Allow'; Profile='Any'; Protocol='TCP'; LocalPort='17433'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48'); Program=$verNew }
    )
    $null = Invoke-MockFirewallScript -State $stateCompliant -ScriptArgs @('-NoPrompt')
    Assert ($stateCompliant.elevations.Count -eq 0 -and $stateCompliant.created.Count -eq 0) 'Already compliant -NoPrompt must skip elevation and writes.'
    $checks.Add('noprompt-is-idempotent-and-skips-elevation-when-compliant')

    # 7. Non-compliant -NoPrompt verifies elevated Start-Process arguments (including -ExecutionPolicy Bypass) and fails on non-zero exit code (when running non-elevated).
    $isAdmin = (New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    if (-not $isAdmin -and [Environment]::UserInteractive) {
        $stateElevateOk = New-MockState @()
        $stateElevateOk.elevationAction = {
            param($s)
            $s.rules = @([pscustomobject]@{ Id='elevated-allow'; Name='Asterhand-Tailnet-TCP-17433'; DisplayName='Asterhand from Tailscale devices'; Enabled='True'; Direction='Inbound'; Action='Allow'; Profile='Any'; Protocol='TCP'; LocalPort='17433'; RemotePort='Any'; LocalAddress='Any'; RemoteAddress=@('100.64.0.0/255.192.0.0','fd7a:115c:a1e0::/48'); Program=$verNew })
        }
        $null = Invoke-MockFirewallScript -State $stateElevateOk -ScriptArgs @('-NoPrompt')
        Assert ($stateElevateOk.elevations.Count -eq 1) 'Expected one elevated Start-Process invocation.'
        $argLine = ($stateElevateOk.elevations[0].ArgumentList -join ' ')
        Assert ($stateElevateOk.elevations[0].Verb -eq 'RunAs' -and $argLine -match '-ExecutionPolicy Bypass' -and $argLine -match '-Apply') "Unexpected elevation args: $argLine"

        $stateElevateFail = New-MockState @()
        $stateElevateFail.elevationExitCode = 1
        $threw = $false
        try { $null = Invoke-MockFirewallScript -State $stateElevateFail -ScriptArgs @('-NoPrompt') }
        catch { if ($_.Exception.Message -match 'exit code: 1') { $threw = $true } else { throw } }
        Assert $threw 'Non-zero elevated child exit code must fail.'
        $checks.Add('noprompt-elevates-with-bypass-and-verifies-exit-and-compliance')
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
