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
$ruleDisplayName = 'Asterhand from Tailscale devices'
$ruleDescription = 'Managed by Asterhand configure-firewall.ps1 (Tailscale TCP 17433 inbound allow).'
$targetPort = 17433
$tailnetIPv4Start = [byte[]]@(100, 64, 0, 0)
$tailnetIPv4End = [byte[]]@(100, 127, 255, 255)
$tailnetIPv6Start = [byte[]]@(0xfd, 0x7a, 0x11, 0x5c, 0xa1, 0xe0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
$tailnetIPv6End = [byte[]]@(0xfd, 0x7a, 0x11, 0x5c, 0xa1, 0xe0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff)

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

function Test-FirewallRuleInstallerManaged($Rule, [string]$ManagedName) {
    if ($null -eq $Rule) { return $false }
    if ([string]$Rule.Name -ine $ManagedName) { return $false }
    $storeProp = $Rule.PSObject.Properties['PolicyStoreSourceType']
    if ($null -ne $storeProp -and -not [string]::IsNullOrWhiteSpace([string]$storeProp.Value)) {
        if ([string]$storeProp.Value -ine 'Local') { return $false }
    }
    return $true
}

function Expand-FirewallFilterValues($Values) {
    $result = New-Object System.Collections.Generic.List[string]
    if ($null -eq $Values) { return $result.ToArray() }
    foreach ($item in @($Values)) {
        if ($null -eq $item) { continue }
        foreach ($part in ([string]$item).Split(',')) {
            $trimmed = $part.Trim()
            if (-not [string]::IsNullOrWhiteSpace($trimmed)) { $result.Add($trimmed) }
        }
    }
    return $result.ToArray()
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

function Test-FirewallProtocolMatchesTcp([string]$Protocol) {
    if ([string]::IsNullOrWhiteSpace($Protocol)) { return $true }
    $trimmed = $Protocol.Trim()
    return ($trimmed -ieq 'Any') -or ($trimmed -ieq 'TCP') -or ($trimmed -eq '6')
}

function Test-FirewallPortMatchesTarget($Ports, [int]$Port) {
    $tokens = @(Expand-FirewallFilterValues $Ports)
    if ($tokens.Count -eq 0) { return $true }
    $nonTargetKeywords = @('RPC', 'RPC-EPMap', 'RPCEPMAP', 'IPHTTPS', 'IPHTTPSIn', 'IPHTTPSOut', 'Teredo', 'PlayToDiscovery', 'mDNS')
    foreach ($token in $tokens) {
        if ($token -ieq 'Any') { return $true }
        if ($token -match '^\d+$') {
            $parsed = 0
            if ([int]::TryParse($token, [ref]$parsed) -and $parsed -eq $Port) { return $true }
            continue
        }
        if ($token -match '^(\d+)\s*-\s*(\d+)$') {
            $lo = 0; $hi = 0
            if ([int]::TryParse($Matches[1], [ref]$lo) -and [int]::TryParse($Matches[2], [ref]$hi) -and $lo -le $hi) {
                if ($Port -ge $lo -and $Port -le $hi) { return $true }
            }
            continue
        }
        $isKnownOther = $false
        foreach ($kw in $nonTargetKeywords) {
            if ($token -ieq $kw) { $isKnownOther = $true; break }
        }
        if (-not $isKnownOther) { return $true }
    }
    return $false
}

function Test-FirewallRemotePortCanBlockClient($RemotePorts) {
    $tokens = @(Expand-FirewallFilterValues $RemotePorts)
    if ($tokens.Count -eq 0) { return $true }
    foreach ($token in $tokens) {
        if ($token -ieq 'Any') { return $true }
        if ($token -match '^\d+$') { continue }
        if ($token -match '^(\d+)\s*-\s*(\d+)$') {
            $lo = 0; $hi = 0
            if ([int]::TryParse($Matches[1], [ref]$lo) -and [int]::TryParse($Matches[2], [ref]$hi) -and $lo -le $hi) {
                if ($hi -ge 1024 -and $lo -le 65535) { return $true }
            }
            continue
        }
        return $true
    }
    return $false
}

function Compare-UnsignedByteArrays([byte[]]$Left, [byte[]]$Right) {
    for ($i = 0; $i -lt $Left.Length; $i++) {
        if ($Left[$i] -lt $Right[$i]) { return -1 }
        if ($Left[$i] -gt $Right[$i]) { return 1 }
    }
    return 0
}

function Test-ByteRangeOverlap([byte[]]$StartA, [byte[]]$EndA, [byte[]]$StartB, [byte[]]$EndB) {
    return ((Compare-UnsignedByteArrays $StartA $EndB) -le 0) -and ((Compare-UnsignedByteArrays $EndA $StartB) -ge 0)
}

function Try-ParseStrictIPAddress([string]$Text, [ref]$Address) {
    if ([string]::IsNullOrWhiteSpace($Text)) { return $false }
    $trimmed = $Text.Trim()
    $parsed = $null
    if ($trimmed -match '^\d{1,3}(\.\d{1,3}){3}$') {
        if ([System.Net.IPAddress]::TryParse($trimmed, [ref]$parsed) -and $parsed.AddressFamily -eq [System.Net.Sockets.AddressFamily]::InterNetwork) {
            $Address.Value = $parsed
            return $true
        }
        return $false
    }
    if ($trimmed -like '*:*') {
        $zoneIndex = $trimmed.IndexOf('%')
        $clean = if ($zoneIndex -ge 0) { $trimmed.Substring(0, $zoneIndex) } else { $trimmed }
        if ([System.Net.IPAddress]::TryParse($clean, [ref]$parsed) -and $parsed.AddressFamily -eq [System.Net.Sockets.AddressFamily]::InterNetworkV6) {
            $Address.Value = $parsed
            return $true
        }
    }
    return $false
}

function Get-CidrByteRange([byte[]]$Bytes, [int]$PrefixLength) {
    $start = New-Object byte[] $Bytes.Length
    $end = New-Object byte[] $Bytes.Length
    for ($i = 0; $i -lt $Bytes.Length; $i++) {
        $bits = $PrefixLength - ($i * 8)
        if ($bits -ge 8) { $mask = 0xFF }
        elseif ($bits -le 0) { $mask = 0x00 }
        else { $mask = (0xFF -shl (8 - $bits)) -band 0xFF }
        $start[$i] = [byte]($Bytes[$i] -band $mask)
        $end[$i] = [byte]($Bytes[$i] -bor ((-bnot $mask) -band 0xFF))
    }
    return @{ Start = $start; End = $end }
}

function Get-AddressTokenTailnetOverlap([string]$Token) {
    $broadKeywords = @('Any', 'LocalSubnet', 'Intranet', 'Internet')
    foreach ($kw in $broadKeywords) {
        if ($Token -ieq $kw) { return [pscustomobject]@{ IPv4 = $true; IPv6 = $true } }
    }
    $infraKeywords = @('DefaultGateway', 'DHCP', 'DNS', 'WINS', 'PlayToDevice')
    foreach ($kw in $infraKeywords) {
        if ($Token -ieq $kw) { return [pscustomobject]@{ IPv4 = $false; IPv6 = $false } }
    }
    if ($Token.Contains('-')) {
        $parts = $Token.Split('-')
        if ($parts.Count -eq 2) {
            $ipStart = $null; $ipEnd = $null
            if ((Try-ParseStrictIPAddress $parts[0] ([ref]$ipStart)) -and (Try-ParseStrictIPAddress $parts[1] ([ref]$ipEnd)) -and $ipStart.AddressFamily -eq $ipEnd.AddressFamily) {
                $bStart = $ipStart.GetAddressBytes()
                $bEnd = $ipEnd.GetAddressBytes()
                if ((Compare-UnsignedByteArrays $bStart $bEnd) -gt 0) { return [pscustomobject]@{ IPv4 = $false; IPv6 = $false } }
                if ($ipStart.AddressFamily -eq [System.Net.Sockets.AddressFamily]::InterNetwork) {
                    return [pscustomobject]@{ IPv4 = (Test-ByteRangeOverlap $bStart $bEnd $tailnetIPv4Start $tailnetIPv4End); IPv6 = $false }
                }
                return [pscustomobject]@{ IPv4 = $false; IPv6 = (Test-ByteRangeOverlap $bStart $bEnd $tailnetIPv6Start $tailnetIPv6End) }
            }
        }
        return [pscustomobject]@{ IPv4 = $true; IPv6 = $true }
    }
    if ($Token.Contains('/')) {
        $parts = $Token.Split('/')
        if ($parts.Count -eq 2) {
            $ip = $null
            if (Try-ParseStrictIPAddress $parts[0] ([ref]$ip)) {
                $bytes = $ip.GetAddressBytes()
                $isV4 = ($ip.AddressFamily -eq [System.Net.Sockets.AddressFamily]::InterNetwork)
                $maxPrefix = if ($isV4) { 32 } else { 128 }
                $prefixLen = 0
                if ($parts[1].Trim() -match '^\d+$' -and [int]::TryParse($parts[1].Trim(), [ref]$prefixLen) -and $prefixLen -ge 0 -and $prefixLen -le $maxPrefix) {
                    $range = Get-CidrByteRange $bytes $prefixLen
                    if ($isV4) { return [pscustomobject]@{ IPv4 = (Test-ByteRangeOverlap $range.Start $range.End $tailnetIPv4Start $tailnetIPv4End); IPv6 = $false } }
                    return [pscustomobject]@{ IPv4 = $false; IPv6 = (Test-ByteRangeOverlap $range.Start $range.End $tailnetIPv6Start $tailnetIPv6End) }
                }
                $maskIp = $null
                if ($isV4 -and (Try-ParseStrictIPAddress $parts[1] ([ref]$maskIp))) {
                    $mBytes = $maskIp.GetAddressBytes()
                    $start = New-Object byte[] 4
                    $end = New-Object byte[] 4
                    for ($i = 0; $i -lt 4; $i++) {
                        $start[$i] = [byte]($bytes[$i] -band $mBytes[$i])
                        $end[$i] = [byte]($bytes[$i] -bor ((-bnot $mBytes[$i]) -band 0xFF))
                    }
                    return [pscustomobject]@{ IPv4 = (Test-ByteRangeOverlap $start $end $tailnetIPv4Start $tailnetIPv4End); IPv6 = $false }
                }
            }
        }
        return [pscustomobject]@{ IPv4 = $true; IPv6 = $true }
    }
    $single = $null
    if (Try-ParseStrictIPAddress $Token ([ref]$single)) {
        $bytes = $single.GetAddressBytes()
        if ($single.AddressFamily -eq [System.Net.Sockets.AddressFamily]::InterNetwork) {
            return [pscustomobject]@{ IPv4 = (Test-ByteRangeOverlap $bytes $bytes $tailnetIPv4Start $tailnetIPv4End); IPv6 = $false }
        }
        return [pscustomobject]@{ IPv4 = $false; IPv6 = (Test-ByteRangeOverlap $bytes $bytes $tailnetIPv6Start $tailnetIPv6End) }
    }
    return [pscustomobject]@{ IPv4 = $true; IPv6 = $true }
}

function Get-AddressTailnetOverlapFlags($Addresses) {
    $tokens = @(Expand-FirewallFilterValues $Addresses)
    if ($tokens.Count -eq 0) { return [pscustomobject]@{ IPv4 = $true; IPv6 = $true } }
    $ipv4 = $false
    $ipv6 = $false
    foreach ($token in $tokens) {
        $flags = Get-AddressTokenTailnetOverlap $token
        if ($flags.IPv4) { $ipv4 = $true }
        if ($flags.IPv6) { $ipv6 = $true }
        if ($ipv4 -and $ipv6) { break }
    }
    return [pscustomobject]@{ IPv4 = $ipv4; IPv6 = $ipv6 }
}

function Test-FirewallAddressFilterMatchesTailnet($AddressFilter) {
    $local = Get-AddressTailnetOverlapFlags $AddressFilter.LocalAddress
    $remote = Get-AddressTailnetOverlapFlags $AddressFilter.RemoteAddress
    return ($local.IPv4 -and $remote.IPv4) -or ($local.IPv6 -and $remote.IPv6)
}

function Get-EnabledInboundBlockRules {
    $queryErr = $null
    $rules = @(Get-NetFirewallRule -PolicyStore ActiveStore -Direction Inbound -Action Block -Enabled True -ErrorAction SilentlyContinue -ErrorVariable queryErr)
    $nonNotFound = @($queryErr | Where-Object { $null -ne $_ -and $null -ne $_.CategoryInfo -and $_.CategoryInfo.Category -ne [System.Management.Automation.ErrorCategory]::ObjectNotFound })
    if ($rules.Count -eq 0 -and $nonNotFound.Count -gt 0) {
        return @(Get-NetFirewallRule -Direction Inbound -Action Block -Enabled True -ErrorAction SilentlyContinue)
    }
    return $rules
}

function Get-ConflictingFirewallBlockRules([string]$ManagedName, [string]$TargetExecutable) {
    $matched = New-Object System.Collections.Generic.List[object]
    $blockRules = @(Get-EnabledInboundBlockRules)
    foreach ($rule in $blockRules) {
        if (Test-FirewallRuleInstallerManaged $rule $ManagedName) { continue }
        if ([string]$rule.Profile -ieq 'NotApplicable') { continue }

        $appFilters = @($rule | Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue)
        $programMatched = $false
        foreach ($filter in $appFilters) {
            if (Test-FirewallProgramMatch ([string]$filter.Program) $TargetExecutable) {
                $programMatched = $true
                break
            }
        }
        if (-not $programMatched) { continue }

        $portFilters = @($rule | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue)
        $matchedProto = 'Any'
        $matchedLocalPort = 'Any'
        if ($portFilters.Count -gt 0) {
            $portMatched = $false
            foreach ($pf in $portFilters) {
                if ((Test-FirewallProtocolMatchesTcp ([string]$pf.Protocol)) -and (Test-FirewallPortMatchesTarget $pf.LocalPort $targetPort) -and (Test-FirewallRemotePortCanBlockClient $pf.RemotePort)) {
                    $portMatched = $true
                    $matchedProto = if ([string]::IsNullOrWhiteSpace([string]$pf.Protocol)) { 'Any' } else { [string]$pf.Protocol }
                    $lpTokens = @(Expand-FirewallFilterValues $pf.LocalPort)
                    $matchedLocalPort = if ($lpTokens.Count -gt 0) { $lpTokens -join ',' } else { 'Any' }
                    break
                }
            }
            if (-not $portMatched) { continue }
        }

        $addrFilters = @($rule | Get-NetFirewallAddressFilter -ErrorAction SilentlyContinue)
        $matchedRemoteAddr = 'Any'
        if ($addrFilters.Count -gt 0) {
            $addrMatched = $false
            foreach ($af in $addrFilters) {
                if (Test-FirewallAddressFilterMatchesTailnet $af) {
                    $addrMatched = $true
                    $raTokens = @(Expand-FirewallFilterValues $af.RemoteAddress)
                    $matchedRemoteAddr = if ($raTokens.Count -gt 0) { $raTokens -join ',' } else { 'Any' }
                    break
                }
            }
            if (-not $addrMatched) { continue }
        }

        $storeProp = $rule.PSObject.Properties['PolicyStoreSourceType']
        $store = if ($null -ne $storeProp -and -not [string]::IsNullOrWhiteSpace([string]$storeProp.Value)) { [string]$storeProp.Value } else { 'Unknown' }
        $matched.Add([pscustomobject]@{
            Rule          = $rule
            Name          = [string]$rule.Name
            DisplayName   = [string]$rule.DisplayName
            Profile       = [string]$rule.Profile
            Protocol      = $matchedProto
            LocalPort     = $matchedLocalPort
            RemoteAddress = $matchedRemoteAddr
            Store         = $store
        })
    }
    return $matched.ToArray()
}

function Write-FirewallBlockConflictReport([object[]]$Conflicts, [string]$TargetExecutable) {
    if ($null -eq $Conflicts -or $Conflicts.Count -eq 0) { return }
    $lines = New-Object System.Collections.Generic.List[string]
    $lines.Add(("Detected {0} conflicting non-installer Windows Firewall inbound Block rule(s) affecting Tailscale TCP {1} for '{2}'. Asterhand does not automatically delete firewall rules it did not create:" -f $Conflicts.Count, $targetPort, $TargetExecutable))
    $hasGpo = $false
    $firstLocalName = $null
    foreach ($c in $Conflicts) {
        if ($c.Store -ieq 'GroupPolicy') { $hasGpo = $true }
        elseif ($null -eq $firstLocalName -and -not [string]::IsNullOrWhiteSpace($c.Name)) { $firstLocalName = $c.Name }
        $lines.Add(("  - Name='{0}' DisplayName='{1}' Profile={2} Protocol={3} LocalPort={4} RemoteAddress={5} Store={6}" -f $c.Name, $c.DisplayName, $c.Profile, $c.Protocol, $c.LocalPort, $c.RemoteAddress, $c.Store))
    }
    if ($null -ne $firstLocalName) {
        $lines.Add(("Review these rules in Windows Defender Firewall (wf.msc), or disable/remove an unwanted local rule in an elevated PowerShell session, e.g.: Disable-NetFirewallRule -Name '{0}' or Remove-NetFirewallRule -Name '{0}'." -f $firstLocalName))
    }
    if ($hasGpo) {
        $lines.Add('Group Policy (GPO) firewall rules must be updated by your policy administrator.')
    }
    Write-Warning ($lines -join [Environment]::NewLine)
}

function Test-TailnetFirewallRuleValid([string]$Name, [string]$TargetExecutable) {
    $rules = @(Get-NetFirewallRule -Name $Name -ErrorAction SilentlyContinue)
    if ($rules.Count -ne 1) { return $false }
    $rule = $rules[0]
    if (-not (Test-FirewallRuleInstallerManaged $rule $Name)) { return $false }
    if (([string]$rule.Enabled -ine 'True') -or ([string]$rule.Direction -ine 'Inbound') -or ([string]$rule.Action -ine 'Allow') -or ([string]$rule.Profile -ine 'Any')) {
        return $false
    }
    $portFilters = @($rule | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue)
    if ($portFilters.Count -ne 1) { return $false }
    $localPorts = @($portFilters[0].LocalPort)
    $remotePorts = @($portFilters[0].RemotePort)
    if (([string]$portFilters[0].Protocol -ine 'TCP') -or $localPorts.Count -ne 1 -or ([string]$localPorts[0] -ne [string]$targetPort) -or $remotePorts.Count -ne 1 -or ([string]$remotePorts[0] -ine 'Any')) {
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

function Get-TailnetFirewallCompliance([string]$Name, [string]$TargetExecutable) {
    $ruleValid = Test-TailnetFirewallRuleValid $Name $TargetExecutable
    $blocking = @(Get-ConflictingFirewallBlockRules $Name $TargetExecutable)
    return [pscustomobject]@{
        Compliant     = ($ruleValid -and $blocking.Count -eq 0)
        RuleValid     = $ruleValid
        BlockingCount = $blocking.Count
        BlockingRules = $blocking
    }
}

function Test-CurrentProcessElevated {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Invoke-ApplyTailnetFirewallRule([string]$Name, [string]$TargetExecutable) {
    $existing = @(Get-NetFirewallRule -Name $Name -ErrorAction SilentlyContinue | Where-Object { Test-FirewallRuleInstallerManaged $_ $Name })
    if ($existing.Count -gt 0) { $existing | Remove-NetFirewallRule }
    New-NetFirewallRule -Name $Name -DisplayName $ruleDisplayName -Description $ruleDescription -Direction Inbound -Action Allow -Protocol TCP -LocalPort $targetPort -Program $TargetExecutable -RemoteAddress '100.64.0.0/10','fd7a:115c:a1e0::/48' -Profile Any | Out-Null
    $verified = Get-TailnetFirewallCompliance $Name $TargetExecutable
    if (-not $verified.RuleValid) {
        throw 'Firewall configuration completed, but the expected Tailscale allow rule could not be verified.'
    }
    Write-Host 'The Tailscale-only Asterhand firewall rule is active. Tailnet ACLs must also allow this connection.'
    if ($verified.BlockingCount -gt 0) {
        Write-FirewallBlockConflictReport $verified.BlockingRules $TargetExecutable
        return 2
    }
    return 0
}

if ($Check) {
    $state = Get-TailnetFirewallCompliance $ruleName $executable
    if ($state.Compliant) {
        Write-Host 'The Tailscale-only Asterhand firewall rule is active for the current version with no conflicting block rules.'
        exit 0
    }
    if ($state.RuleValid) {
        Write-Host ("Tailscale firewall allow rule is active, but {0} conflicting non-installer inbound Block rule(s) were detected (not removed automatically)." -f $state.BlockingCount)
        Write-FirewallBlockConflictReport $state.BlockingRules $executable
        exit 2
    }
    $reasons = New-Object System.Collections.Generic.List[string]
    $reasons.Add('allow rule missing or points to a different version')
    if ($state.BlockingCount -gt 0) { $reasons.Add(("{0} conflicting non-installer inbound Block rule(s)" -f $state.BlockingCount)) }
    Write-Host ("Tailscale firewall rule needs update: {0}." -f ($reasons -join '; '))
    if ($state.BlockingCount -gt 0) {
        Write-FirewallBlockConflictReport $state.BlockingRules $executable
    }
    exit 1
}

if ($Apply) {
    $applyExit = Invoke-ApplyTailnetFirewallRule $ruleName $executable
    exit $applyExit
}

$compliance = Get-TailnetFirewallCompliance $ruleName $executable
if ($compliance.Compliant) {
    Write-Host 'The Tailscale-only Asterhand firewall rule is already active for the current version with no conflicting block rules.'
    exit 0
}

if ($compliance.RuleValid) {
    Write-Host 'The Tailscale-only Asterhand firewall rule is already active for the current version.'
    Write-FirewallBlockConflictReport $compliance.BlockingRules $executable
    exit 2
}

if (-not $NoPrompt) {
    Write-Host 'This updates one Windows firewall rule: inbound TCP 17433 to Asterhand, only from Tailscale address ranges. Existing non-installer firewall rules are not modified or removed.'
    if ($compliance.BlockingCount -gt 0) {
        Write-FirewallBlockConflictReport $compliance.BlockingRules $executable
    }
    $choice = Read-Host 'Apply this rule with administrator approval? [y/N]'
    if ($choice -notmatch '^[yY]') { exit 0 }
}

if (Test-CurrentProcessElevated) {
    $elevatedExit = Invoke-ApplyTailnetFirewallRule $ruleName $executable
    exit $elevatedExit
}

if (-not [Environment]::UserInteractive) {
    throw 'Administrator approval is required to update the Windows Firewall rule, but this session is non-interactive.'
}

$windowsPowerShell = Join-Path $env:WINDIR 'System32\WindowsPowerShell\v1.0\powershell.exe'
$proc = Start-Process -FilePath $windowsPowerShell -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-File',('"' + $PSCommandPath + '"'),'-Apply') -Verb RunAs -WindowStyle Hidden -PassThru -Wait
if ($null -eq $proc -or ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 2)) {
    $code = if ($null -ne $proc) { $proc.ExitCode } else { 'unknown' }
    throw "Elevated firewall configuration failed (exit code: $code)."
}
$verified = Get-TailnetFirewallCompliance $ruleName $executable
if (-not $verified.RuleValid) {
    throw 'Firewall configuration completed, but the expected Tailscale allow rule could not be verified.'
}
Write-Host 'The Tailscale-only Asterhand firewall rule is active. Tailnet ACLs must also allow this connection.'
if ($verified.BlockingCount -gt 0) {
    Write-FirewallBlockConflictReport $verified.BlockingRules $executable
    exit 2
}
exit 0
