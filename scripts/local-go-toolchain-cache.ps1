#requires -Version 7.0
. (Join-Path $PSScriptRoot 'local-dev-tool.ps1')

function Resolve-LegacyRepositoryRoots([string]$Repository) {
    $res = Invoke-AsterhandDevTool -Arguments @('cache', 'legacy-roots', '--repo', $Repository)
    return @($res.roots)
}

function Test-LocalGoVersion([string]$Executable, [string]$ExpectedVersion) {
    if ($Executable.EndsWith('.ps1', [StringComparison]::OrdinalIgnoreCase)) {
        $savedToolchain = $env:GOTOOLCHAIN
        try {
            $env:GOTOOLCHAIN = 'local'
            $ver = & $Executable version 2>$null
            return ($LASTEXITCODE -eq 0 -and ($ver -join "`n") -match ('go' + [regex]::Escape($ExpectedVersion) + '\s'))
        } catch { return $false }
        finally { $env:GOTOOLCHAIN = $savedToolchain }
    }
    $res = Invoke-AsterhandDevTool -Arguments @('cache', 'go-test-version', '--go', $Executable, '--version', $ExpectedVersion)
    return [bool]$res.ok
}

function Write-LocalGoToolchainReceipt([string]$ToolchainDir, $Catalog) {
    $null = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'go-write-receipt',
        '--dir', $ToolchainDir,
        '--version', [string]$Catalog.go.version,
        '--sha256', [string]$Catalog.go.windows_amd64_sha256
    )
}

function Test-LocalGoToolchain([string]$Workspace, $Catalog) {
    $res = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'go-find',
        '--workspace', $Workspace,
        '--version', [string]$Catalog.go.version,
        '--sha256', [string]$Catalog.go.windows_amd64_sha256
    )
    if ($res.found) { return [string]$res.executable }
    return $null
}

function Import-LegacyLocalGo($Catalog, [string]$Workspace, [string[]]$LegacyRoots) {
    $rootsJson = ConvertTo-Json -InputObject @($LegacyRoots) -Compress
    $res = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'go-import-legacy',
        '--workspace', $Workspace,
        '--version', [string]$Catalog.go.version,
        '--sha256', [string]$Catalog.go.windows_amd64_sha256,
        '--legacy-roots-json', $rootsJson
    )
    foreach ($warning in @($res.warnings)) {
        if ($warning) { Write-Host $warning }
    }
    if ($res.imported) {
        Write-Host "Imported verified Go $($Catalog.go.version) archive into shared local build cache from '$($res.source_zip)'; old out/local-install was preserved and can be removed manually."
        return [string]$res.executable
    }
    return $null
}

function Import-LegacyGoCache([string]$Workspace, [string]$RelativeTarget, [string]$RelativeLegacyPath, [string[]]$LegacyRoots, [string]$Label) {
    $rootsJson = ConvertTo-Json -InputObject @($LegacyRoots) -Compress
    $res = Invoke-AsterhandDevTool -Arguments @(
        'cache', 'go-import-cache',
        '--workspace', $Workspace,
        '--target-sub', $RelativeTarget,
        '--legacy-rel', $RelativeLegacyPath,
        '--legacy-roots-json', $rootsJson,
        '--label', $Label
    ) -ProgressLabel ("Importing legacy $Label")
    foreach ($warning in @($res.warnings)) {
        if ($warning) { Write-Host $warning }
    }
    if ($res.imported) {
        Write-Host "Imported legacy $Label into shared local build cache from '$($res.source)'; old out/cache was preserved and can be removed manually."
        return $true
    }
    return $false
}
