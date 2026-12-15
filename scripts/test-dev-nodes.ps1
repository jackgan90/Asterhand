#requires -Version 7.0
[CmdletBinding()]
param([string]$Go = 'go', [switch]$Browser)
# Real isolated processes, TCP, TLS, SQLite and Web cookies. No model, existing
# node profile, user credentials, Tailscale account or installation required.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
$launcher = Join-Path $PSScriptRoot 'dev-nodes.ps1'
$groupName = 'test-' + [guid]::NewGuid().ToString('N').Substring(0,12)
$directory = Join-Path $repo "out/dev-nodes/$groupName"
$params = @{Group=$groupName; Headless=$true; Go=$Go; ProgramDirectory=(Join-Path $directory 'no-installation')}

function Get-TestPortRange {
    foreach ($attempt in 1..20) {
        $first = Get-Random -Minimum 21000 -Maximum 47000
        $ports = @()
        try {
            foreach ($offset in 0..3) {
                $socket = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $first+$offset)
                $ports += $socket
                $socket.Start()
            }
            return $first
        } catch [Net.Sockets.SocketException] {
            continue
        } finally {
            foreach ($socket in $ports) { $socket.Stop() }
        }
    }
    throw 'Could not allocate four consecutive loopback ports.'
}

function Assert-DevTest($Condition, [string]$Description) {
    if (-not $Condition) { throw "Failed: $Description" }
}

Import-Module Microsoft.PowerShell.Utility
$webSession = [Microsoft.PowerShell.Commands.WebRequestSession]::new()
function Connect-DevTestNode([string]$Name, [int]$Port) {
    $data = Join-Path $directory "$Name/home"
    $record = Get-Content -LiteralPath (Join-Path $data 'runtime.json') -Raw | ConvertFrom-Json
    $cfg = Get-Content -LiteralPath (Join-Path $data 'config.json') -Raw | ConvertFrom-Json
    Assert-DevTest ($record.address -eq "127.0.0.1:$Port" -and $record.development -ceq $Name -and $record.headless) 'runtime identity'
    Assert-DevTest ($cfg.peer_listen -eq "127.0.0.1:$($Port+1)" -and $cfg.endpoint -eq "https://$($cfg.peer_listen)") 'advertised loopback endpoint'
    $url = "http://$($record.address)"
    $login = @{token=[IO.File]::ReadAllText((Join-Path $data 'web-login.token'))} | ConvertTo-Json
    $result = Invoke-RestMethod "$url/api/login" -Method Post -Body $login -Headers @{Origin=$url} -ContentType 'application/json' -WebSession $webSession -MaximumRedirection 0 -NoProxy
    return [pscustomobject]@{Name=$Name; Data=$data; Url=$url; PID=$record.pid; ID=$cfg.node_id; Endpoint=$cfg.endpoint; CSRF=$result.csrf}
}

function Invoke-DevTest($Instance, [string]$Path, $InputBody = $null, [string]$Method = '') {
    $url = $Instance.Url
    $argsMap = @{WebSession=$webSession; NoProxy=$true; MaximumRedirection=0; TimeoutSec=15}
    if ($null -ne $InputBody) {
        $argsMap.Method = if ($Method) { $Method } else { 'POST' }
        $argsMap.Headers = @{Origin=$url; 'X-Asterhand-CSRF'=$Instance.CSRF}
        $argsMap.ContentType = 'application/json'
        $argsMap.Body = ConvertTo-Json -InputObject $InputBody -Depth 8 -Compress
    }
    return Invoke-RestMethod "$url/api/$Path" @argsMap
}

function Test-DevWorkerAccess($A, $B) {
    $enable = @{harness_id='claude-code'; collab_worker_enabled=$true}
    $status = Invoke-DevTest $B 'harnesses/policy' $enable
    $worker = $status.harnesses | Where-Object id -eq 'claude-code'
    Assert-DevTest ($status.development -and $worker.collab_worker_enabled -and -not $worker.allow_workspace_write) 'B enabled a read-only Worker'
    $badRequest = @{harness_id='claude-code'; general_tools_enabled=$true; reconcile_mcp=$true; allow_workspace_write=$true}
    try {
        $null = Invoke-DevTest $B 'harnesses/policy' $badRequest
        throw 'Development node accepted an MCP request.'
    } catch [Microsoft.PowerShell.Commands.HttpResponseException] {
        Assert-DevTest ($_.Exception.Response.StatusCode.value__ -eq 400) 'reject user-level MCP changes'
    }
    $before = Invoke-DevTest $A 'harnesses/status'
    try {
        $null = Invoke-DevTest $A 'harnesses/policy' $enable
        throw 'Second Worker enable did not require confirmation.'
    } catch [Microsoft.PowerShell.Commands.HttpResponseException] {
        $details = $_.ErrorDetails.Message | ConvertFrom-Json
        Assert-DevTest ($_.Exception.Response.StatusCode.value__ -eq 409 -and $details.code -eq 'dev_worker_confirmation_required' -and ($details.nodes -join ',') -eq 'B') 'identify the node already using this Worker'
    }
    $after = Invoke-DevTest $A 'harnesses/status'
    Assert-DevTest ($after.revision -eq $before.revision) 'unconfirmed policy not persisted'
    $enable.confirmed_nodes = @('B')
    $enabled = Invoke-DevTest $A 'harnesses/policy' $enable
    Assert-DevTest (($enabled.harnesses | Where-Object id -eq 'claude-code').collab_worker_enabled) 'A enabled the Worker after confirming'
}

function Test-DevPair($A, $B) {
    $null = Invoke-DevTest $A 'pair/window' @{}
    $null = Invoke-DevTest $B 'pair/window' @{}
    $candidates = Invoke-DevTest $A 'pair/candidates' @{}
    Assert-DevTest ($candidates.Count -eq 1 -and $candidates[0].endpoint -eq $B.Endpoint) 'only the other group member appears'
    $sent = Invoke-DevTest $A 'pair' @{endpoint=$B.Endpoint}
    $received = Invoke-DevTest $B 'pair/status' @{}
    Assert-DevTest ($sent.id -eq $received.id -and $sent.outgoing -and -not $received.outgoing) 'matching pair requests'
    Assert-DevTest ($sent.number -cmatch '^\d{6}$' -and $sent.number -ceq $received.number) 'matching six digits'
    $first = Invoke-DevTest $A 'pair/decision' @{id=$sent.id; reject=$false}
    Assert-DevTest ($first.approved -and -not $first.paired) 'one confirmation alone does not pair'
    $null = Invoke-DevTest $B 'pair/decision' @{id=$received.id; reject=$false}
    Assert-DevTest ((Invoke-DevTest $A 'pair/status' @{}).paired) 'initiator paired'
    Assert-DevTest ((Invoke-DevTest $B 'pair/status' @{}).paired) 'receiver paired'
}

function Get-TestPeer($Instance, $Other) {
    $rows = Invoke-DevTest $Instance 'peers'
    $peer = $rows | Where-Object id -eq $Other.ID
    Assert-DevTest ($null -ne $peer) 'paired peer found'
    return $peer
}

function Test-DevChatAccess($SourceNode, $TargetNode, [bool]$Allowed) {
    $PSNativeCommandUseErrorActionPreference = $false
    $executable = (Get-Process -Id $SourceNode.PID).Path
    $json = @{target_node_id=$TargetNode.ID; role_id='default'; action='list'} | ConvertTo-Json -Compress
    $response = $json | & $executable automation node_chat_read --home $SourceNode.Data --input - | ConvertFrom-Json
    $status = $LASTEXITCODE
    $direction = "$($SourceNode.Name) to $($TargetNode.Name)"
    Assert-DevTest ($response.node_id -ceq $SourceNode.ID) "CLI connects to $($SourceNode.Name)"
    if ($Allowed) {
        Assert-DevTest ($response.data.target.role_id -ceq 'default') "default assistant on $($TargetNode.Name)"
        Assert-DevTest ($status -eq 0 -and $response.data.target_node_id -ceq $TargetNode.ID -and $response.data.conversations.Count -eq 0) "empty remote chat list $direction (exit $status)"
    } else {
        Assert-DevTest ($status -eq 3 -and $response.error.code -eq 'forbidden') "remote chat denied $direction (exit $status)"
    }
}

function Test-DevPermissions($A, $B) {
    $before = Get-TestPeer $B $A
    Assert-DevTest ($before.online -and $before.allow_chat -and -not $before.allow_execute) 'default B inbound access'
    Test-DevChatAccess $A $B $true
    $request = @{id=$A.ID; revision=$before.revision; allow_chat=$true; allow_execute=$true}
    $null = Invoke-DevTest $B 'peers' $request
    $changed = Get-TestPeer $B $A
    Assert-DevTest ($changed.allow_execute -and $changed.revision -ne $before.revision) 'B enabled tools'
    Assert-DevTest (-not (Get-TestPeer $A $B).allow_execute) 'A remains chat only'
    $status = 0
    try { $null = Invoke-DevTest $B 'peers' $request }
    catch { $status = [int]$_.Exception.Response.StatusCode }
    Assert-DevTest ($status -eq 409) 'stale permission revision rejected'
    $null = Invoke-DevTest $B 'peers' @{id=$A.ID; revision=$changed.revision; allow_chat=$false; allow_execute=$true}
    $blocked = Get-TestPeer $B $A
    Assert-DevTest (-not $blocked.allow_chat -and -not $blocked.allow_execute) 'blocking chat also removes tool access'
    Test-DevChatAccess $A $B $false
    Test-DevChatAccess $B $A $true
    $null = Invoke-DevTest $B 'peers' @{id=$A.ID; revision=$blocked.revision; allow_chat=$true; allow_execute=$false}
}

$basePort = Get-TestPortRange
try {
    & $launcher @params -BasePort $basePort
    $a = Connect-DevTestNode 'A' $basePort
    $b = Connect-DevTestNode 'B' ($basePort+2)
    Assert-DevTest ($a.PID -ne $b.PID -and $a.ID -ne $b.ID) 'independent processes and node IDs'
    $certA = Get-FileHash -LiteralPath (Join-Path $a.Data 'node.crt')
    $certB = Get-FileHash -LiteralPath (Join-Path $b.Data 'node.crt')
    Assert-DevTest ($certA.Hash -ne $certB.Hash) 'independent certificates'
    foreach ($instance in @($a, $b)) {
        $info = Invoke-DevTest $instance 'info'
        Assert-DevTest ($info.node_id -eq $instance.ID -and $info.development) 'shared browser session isolation'
        Assert-DevTest (-not (Invoke-DevTest $instance 'desktop/shortcut').supported) 'desktop shortcut disabled'
        Assert-DevTest (-not (Invoke-DevTest $instance 'desktop/autostart').supported) 'login registration disabled'
        $harnesses = Invoke-DevTest $instance 'harnesses/status'
        Assert-DevTest ($harnesses.development -and $harnesses.harnesses.Count -ge 1) 'development worker settings available'
        foreach ($item in $harnesses.harnesses) {
            Assert-DevTest (-not ($item.collab_worker_enabled -or $item.allow_workspace_write -or $item.capabilities.caller_managed -or $item.mcp_desired -or $item.caller_credential_active)) 'no initial Worker access or user-level MCP registration'
        }
    }
    if ($Browser) {
        & node (Join-Path $repo 'tests/dev-nodes-browser.mjs') $groupName
        if ($LASTEXITCODE -ne 0) { throw 'Browser pairing check failed.' }
    }
    Test-DevWorkerAccess $a $b
    Test-DevPair $a $b
    Test-DevPermissions $a $b
    $previous = $b
    & $launcher @params -Action Stop -Node B
    Assert-DevTest ((Invoke-DevTest $a 'info').node_id -eq $a.ID) 'A continues while B is stopped'
    & $launcher @params -Action Start -Node B -UseRunningBuild
    $b = Connect-DevTestNode 'B' ($basePort+2)
    Assert-DevTest ($b.PID -ne $previous.PID -and $b.ID -eq $previous.ID) 'B retained its identity across restart'
    $worker = (Invoke-DevTest $b 'harnesses/status').harnesses | Where-Object id -eq 'claude-code'
    Assert-DevTest ($worker.collab_worker_enabled -and -not $worker.allow_workspace_write) 'B retained only its authorized Worker access'
    $peer = Get-TestPeer $b $a
    Assert-DevTest ($peer.online -and $peer.allow_chat -and -not $peer.allow_execute) 'B retained pairing and policy across restart'
    Test-DevChatAccess $a $b $true
    $null = Invoke-DevTest $b 'peers' @{id=$a.ID; revision=$peer.revision} 'DELETE'
    Assert-DevTest ((Get-TestPeer $b $a).revoked) 'revocation persisted'
    Test-DevChatAccess $b $a $false
    Write-Host 'PASS: isolated profiles, Worker authorization and confirmation, shared browser, pairing, inbound permissions, remote chat CLI, restart and revocation.'
} finally {
    if (Test-Path -LiteralPath (Join-Path $directory 'nodes.json')) {
        & $launcher @params -Action Stop
    }
}
