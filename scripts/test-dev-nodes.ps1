#requires -Version 7.0
[CmdletBinding()]
param([string]$Go = 'go', [switch]$Browser)
# Real isolated processes, TCP, TLS, SQLite and Web cookies. No model, existing
# node profile, user credentials, Tailscale account or installation required.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'test-helpers.ps1')
$launcher = Join-Path $PSScriptRoot 'dev-nodes.ps1'
$groupName = 'test-' + [guid]::NewGuid().ToString('N').Substring(0,12)
$directory = Join-Path $repo "out/dev-nodes/$groupName"
$params = @{Group=$groupName; Headless=$true; Go=$Go; ProgramDirectory=(Join-Path $directory 'no-installation')}

function Get-TestPortRange {
    foreach ($attempt in 1..20) {
        $first = Get-Random -Minimum 21000 -Maximum 47000
        $ports = @()
        try {
            foreach ($offset in 0..5) {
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
    throw 'Could not allocate six consecutive loopback ports.'
}

function Assert-DevTest($Condition, [string]$Description) {
    Assert ([bool]$Condition) "Failed: $Description"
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

function Wait-DevCondition([scriptblock]$Check, [string]$Description) {
    $end = (Get-Date).AddSeconds(30)
    do {
        if (& $Check) { return }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $end)
    throw "Timeout: $Description"
}

function Join-DevGroup($Applicant, $Member, $ExpectedOnline) {
    $groups = @(Invoke-DevTest $Applicant 'group/discover' @{})
    Assert-DevTest ($groups.Count -eq 1 -and $groups[0].online -eq $ExpectedOnline) 'discovery counts responding members'
    $null = Invoke-DevTest $Applicant 'group/join' @{group_id=$groups[0].group_id}
    $view = Invoke-DevTest $Applicant 'group'
    Assert-DevTest ($view.state -eq 'joining') 'waiting for approval'
    $pending = (Invoke-DevTest $Member 'group').pending_requests
    Assert-DevTest ($pending.Count -eq 1 -and $pending[0].request_id -eq $view.request_id) 'member sees the same request'
    $null = Invoke-DevTest $Member 'group/join/decision' @{request_id=$view.request_id; reject=$false}
    Assert-DevTest ((Invoke-DevTest $Applicant 'group').state -eq 'grouped') 'applicant committed'
}

function Test-DevGroup($A, $B, $C) {
    $null = Invoke-DevTest $A 'group/create' @{name='Studio'}
    $id = (Invoke-DevTest $A 'group').group_id
    Join-DevGroup $B $A 1
    $null = Invoke-DevTest $C 'group/discover' @{}
    $null = Invoke-DevTest $C 'group/join' @{group_id=$id}
    $null = Invoke-DevTest $C 'group/join/cancel' @{}
    Assert-DevTest ((Invoke-DevTest $C 'group').state -eq 'ungrouped') 'cancel is local and immediate'
    Wait-DevCondition { (Invoke-DevTest $A 'group').pending_requests.Count -eq 0 -and (Invoke-DevTest $B 'group').pending_requests.Count -eq 0 } 'cancel on all members'
    Join-DevGroup $C $B 2
    Wait-DevCondition { (Invoke-DevTest $A 'group').pending_requests.Count -eq 0 } 'non-founder approval propagated'
    Test-DevChatAccess $A $C $true
    Test-DevChatAccess $C $A $true
    return $id
}

function Get-TestPeer($Instance, $Other) {
    $rows = Invoke-DevTest $Instance 'peers'
    $peer = $rows | Where-Object id -eq $Other.ID
    Assert-DevTest ($null -ne $peer) 'member projection found'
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

function Test-DevMediaDecoderHDR($SourceNode, $TargetNode) {
    $PSNativeCommandUseErrorActionPreference = $false
    $executable = (Get-Process -Id $SourceNode.PID).Path
    $buildDir = Split-Path -Parent $executable
    Assert-DevTest (Test-Path -LiteralPath (Join-Path $buildDir 'AsterhandMediaDecoder.exe') -PathType Leaf) 'headless dev build includes AsterhandMediaDecoder.exe'
    Assert-DevTest (Test-Path -LiteralPath (Join-Path $buildDir 'media-decoder.json') -PathType Leaf) 'headless dev build includes media-decoder.json'

    $header = [Text.Encoding]::ASCII.GetBytes("#?RADIANCE`nFORMAT=32-bit_rle_rgbe`n`n-Y 1 +X 1`n")
    $pixel = [byte[]]@(128, 64, 32, 130)
    $rgbe = New-Object byte[] ($header.Length + $pixel.Length)
    [Array]::Copy($header, 0, $rgbe, 0, $header.Length)
    [Array]::Copy($pixel, 0, $rgbe, $header.Length, $pixel.Length)

    $opId = (& $executable automation new-id | ConvertFrom-Json).operation_id
    Assert-DevTest ($LASTEXITCODE -eq 0 -and $opId) 'generate operation id for HDR upload'

    $uploadReq = @{
        target_node_id = $TargetNode.ID
        role_id        = 'default'
        transfer       = @{
            name  = 'probe.hdr'
            final = $true
            data  = [Convert]::ToBase64String($rgbe)
        }
    } | ConvertTo-Json -Depth 6 -Compress
    $up = $uploadReq | & $executable automation node_chat_image_upload --home $SourceNode.Data --operation-id $opId --input - | ConvertFrom-Json
    Assert-DevTest ($LASTEXITCODE -eq 0 -and $up.data.done -and $up.data.id -and $up.data.image.format -ceq 'hdr' -and $up.data.image.hdr -and $up.data.image.width -eq 1 -and $up.data.image.height -eq 1) "headless HDR upload via isolated media decoder (exit $LASTEXITCODE)"

    $pickReq = @{
        target_node_id = $TargetNode.ID
        role_id        = 'default'
        action         = 'image_read'
        draft          = $true
        transfer       = @{
            id      = $up.data.id
            variant = 'pixel'
            x       = 0
            y       = 0
        }
    } | ConvertTo-Json -Depth 6 -Compress
    $px = $pickReq | & $executable automation node_chat_read --home $SourceNode.Data --input - | ConvertFrom-Json
    $rgba = @($px.data.media.rgba)
    Assert-DevTest ($LASTEXITCODE -eq 0 -and $px.data.media.sample_format -ceq 'float' -and $rgba.Count -eq 4 -and
        [Math]::Abs([double]$rgba[0] - 2.0) -lt 0.01 -and [Math]::Abs([double]$rgba[1] - 1.0) -lt 0.01 -and
        [Math]::Abs([double]$rgba[2] - 0.5) -lt 0.01 -and [Math]::Abs([double]$rgba[3] - 1.0) -lt 0.001) "headless HDR pixel pick via isolated media decoder (exit $LASTEXITCODE)"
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

function Test-DevBuildShapes {
    $ast = Read-ScriptAst $launcher
    . (Get-ScriptFunctionsBlock $ast @('Assert-DevPath','Get-DevHelperIdentity','Test-DevApplicationDigest',
        'Test-DevInputHost','Test-DevMediaDecoder','Get-DevCacheFiles'))
    $helpers = @(
        @('AsterhandInputHost.exe','input-host.json'),
        @('AsterhandRecorder.exe','recorder.json'),
        @('AsterhandMediaDecoder.exe','media-decoder.json'),
        @('AsterhandManagementHost.exe','management-host.json')
    )
    $shapes = @{headless4=@(2); legacy4=@(0); legacy6=@(0,1); desktop8=@(0,1,2); desktop10=@(0,1,2,3)}
    $digest = 'a' * 64
    foreach ($shape in $shapes.Keys) {
        $build = Join-Path $directory "shape-tests/$shape" $digest.Substring(0,16)
        $dir = [IO.Directory]::CreateDirectory($build)
        $exe = Join-Path $build 'asterhand.exe'
        Set-Content -LiteralPath $exe -Value 'test'
        Set-Content -LiteralPath (Join-Path $build 'application.sha256') -Value (Get-FileHash $exe).Hash
        foreach ($i in $shapes[$shape]) {
            $binary = Join-Path $build $helpers[$i][0]
            Set-Content -LiteralPath $binary -Value $shape
            @{schema=1;source_sha256=$digest;version='1.0.0';sha256=(Get-FileHash $binary).Hash.ToLowerInvariant()} |
                ConvertTo-Json | Set-Content -LiteralPath (Join-Path $build $helpers[$i][1])
        }
        $count = 2 + 2 * $shapes[$shape].Count
        Assert-DevTest (@(Get-DevCacheFiles $dir).Count -eq $count) "$shape recognized for cleanup"
        Assert-DevTest ((Test-DevInputHost $build '' -WithManagement) -eq ($shape -eq 'desktop10')) "$shape desktop reuse"
        if ($shape -eq 'desktop10') {
            Set-Content -LiteralPath (Join-Path $build 'AsterhandManagementHost.exe') -Value 'bad'
            Assert-DevTest (-not (Test-DevInputHost $build '' -WithManagement)) 'reject damaged management host'
            Assert-DevTest (@(Get-DevCacheFiles $dir).Count -eq 0) 'preserve damaged desktop cache'
        }
    }
}

Test-DevBuildShapes
$basePort = Get-TestPortRange
try {
    & $launcher @params -Count 3 -BasePort $basePort
    $a = Connect-DevTestNode 'A' $basePort
    $b = Connect-DevTestNode 'B' ($basePort+2)
    Assert-DevTest ($a.PID -ne $b.PID -and $a.ID -ne $b.ID) 'independent processes and node IDs'
    $certA = Get-FileHash -LiteralPath (Join-Path $a.Data 'node.crt')
    $certB = Get-FileHash -LiteralPath (Join-Path $b.Data 'node.crt')
    Assert-DevTest ($certA.Hash -ne $certB.Hash) 'independent certificates'
    $c = Connect-DevTestNode 'C' ($basePort+4)
    $certC = Get-FileHash -LiteralPath (Join-Path $c.Data 'node.crt')
    Assert-DevTest ($c.ID -notin @($a.ID,$b.ID) -and $c.PID -notin @($a.PID,$b.PID) -and $certC.Hash -notin @($certA.Hash,$certB.Hash)) 'C has independent identity'
    foreach ($instance in @($a, $b, $c)) {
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
        if ($LASTEXITCODE -ne 0) { throw 'Browser group check failed.' }
    }
    Test-DevWorkerAccess $a $b
    $id = Test-DevGroup $a $b $c
    Test-DevMediaDecoderHDR $a $b
    Test-DevPermissions $a $b
    $previous = $b
    & $launcher @params -Action Stop -Node B
    $null = Invoke-DevTest $C 'group/rename' @{group_id=$id; name='Renamed'}
    Wait-DevCondition { (Invoke-DevTest $a 'group').name -eq 'Renamed' } 'member rename'
    $null = Invoke-DevTest $C 'group/leave' @{group_id=$id}
    Wait-DevCondition { (Get-TestPeer $a $c).revoked } 'C left while B offline'
    Assert-DevTest ((Invoke-DevTest $a 'info').node_id -eq $a.ID) 'A continues while B is stopped'
    & $launcher @params -Action Start -Node B -UseRunningBuild
    $b = Connect-DevTestNode 'B' ($basePort+2)
    Assert-DevTest ($b.PID -ne $previous.PID -and $b.ID -eq $previous.ID) 'B retained its identity across restart'
    Wait-DevCondition { (Invoke-DevTest $b 'group').name -eq 'Renamed' -and (Get-TestPeer $b $c).revoked } 'B converges after restart'
    $worker = (Invoke-DevTest $b 'harnesses/status').harnesses | Where-Object id -eq 'claude-code'
    Assert-DevTest ($worker.collab_worker_enabled -and -not $worker.allow_workspace_write) 'B retained only its authorized Worker access'
    $peer = Get-TestPeer $b $a
    Assert-DevTest ($peer.online -and $peer.allow_chat -and -not $peer.allow_execute) 'B retained membership and policy across restart'
    Test-DevChatAccess $a $b $true
    $null = Invoke-DevTest $b 'group/remove' @{group_id=$id; id=$a.ID; revision=$peer.revision}
    Wait-DevCondition { (Invoke-DevTest $a 'group').state -eq 'ungrouped' } 'online removal delivered'
    Assert-DevTest ((Get-TestPeer $b $a).revoked) 'revocation persisted'
    Test-DevChatAccess $b $a $false
    Write-Host 'PASS: isolated profiles, Worker authorization and confirmation, shared browser, membership, inbound permissions, remote chat CLI, restart and revocation.'
} finally {
    if (Test-Path -LiteralPath (Join-Path $directory 'nodes.json')) {
        & $launcher @params -Action Stop
    }
}
