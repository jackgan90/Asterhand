#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$NodeHome,
    [Parameter(Mandatory)][string]$Address,
    [Parameter(Mandatory)][string]$ExpectedSourceDigest,
    [Parameter(Mandatory)][string]$OutputPath
)
$ErrorActionPreference = 'Stop'
Import-Module Microsoft.PowerShell.Utility
$uri = [uri]$Address
if ($uri.Scheme -ne 'http' -or $uri.Host -notin @('127.0.0.1','[::1]','::1') -or $uri.AbsolutePath -ne '/' -or $uri.UserInfo -or $uri.Query -or $uri.Fragment) {
    throw 'Live verification only accepts a local loopback Web address.'
}
$Address = $Address.TrimEnd('/')
$session = [Microsoft.PowerShell.Commands.WebRequestSession]::new()
$headers = @{Origin=$Address}
function Invoke-Local([string]$Path,[string]$Method='GET',$Body=$null) {
    $params = @{Uri=($Address+$Path);Method=$Method;WebSession=$session;Headers=$headers;TimeoutSec=20;MaximumRedirection=0;NoProxy=$true}
    if ($null -ne $Body) { $params.ContentType='application/json'; $params.Body=[Text.Encoding]::UTF8.GetBytes(($Body | ConvertTo-Json -Depth 12 -Compress)) }
    $response = Invoke-WebRequest @params
    return ConvertFrom-Json -InputObject $response.Content -AsHashtable
}
# Read only the local Web login token. The model key stays inside the node process.
$login = Invoke-Local '/api/login' 'POST' @{token=(Get-Content -LiteralPath (Join-Path $NodeHome 'web-login.token') -Raw).Trim()}
$headers['X-Asterhand-CSRF'] = $login.csrf
$info = Invoke-Local '/api/info'
if ($info.source_sha256 -ne $ExpectedSourceDigest) { throw 'The running node was built from different source; restart the candidate before validation.' }
$settings = Invoke-Local '/api/settings'
if (-not $settings.has_key) { throw 'Configure the local model credential in the Web settings first.' }
$report = [ordered]@{status='running';created_utc=[DateTime]::UtcNow.ToString('o');source_sha256=$info.source_sha256;bundle_identity=$info.bundle_identity;runtime=$settings.config.agent_runtime;model=$settings.config.llm;checks=@()}

try {
    Write-Host 'Real model: harmless tool probe...'
    $null = Invoke-Local '/api/probe' 'POST' @{}
    $deadline = [DateTime]::UtcNow.AddMinutes(4)
    do {
        Start-Sleep -Seconds 2
        $probe = Invoke-Local '/api/probe'
    } while ($probe.state -eq 'running' -and [DateTime]::UtcNow -lt $deadline)
    if ($probe.state -ne 'passed') { throw "Real probe failed: $($probe.error)" }
    $report.checks += @{kind='probe';status='passed'}
    $report.status='passed'
} catch {
    $report.status='failed'; $report.error=$_.Exception.Message
    throw
} finally {
    $report | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $OutputPath -Encoding utf8NoBOM
}
Write-Host "Real model verification passed; evidence: $OutputPath"
