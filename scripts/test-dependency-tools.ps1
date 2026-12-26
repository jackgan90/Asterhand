#requires -Version 7.0
[CmdletBinding()]
param([string]$OutputDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

. (Join-Path $PSScriptRoot 'test-helpers.ps1')
. (Join-Path $PSScriptRoot 'dependency-tools.ps1')
. (Join-Path $PSScriptRoot 'release-prepare.ps1')

$repo = Split-Path -Parent $PSScriptRoot
$ownsWorkspace = [string]::IsNullOrWhiteSpace($OutputDirectory)
$workDirectory = if ($ownsWorkspace) {
    New-TestTempDirectory 'dependency-contract'
} else {
    Initialize-TestOutputDirectory $OutputDirectory -ExistsMessage 'Choose a new dependency test directory.'
}

function Test-DependencyCatalogGuards([string]$RepositoryRoot, [string]$FixtureRoot) {
    $catalogPath = Join-Path $RepositoryRoot 'packaging\dependencies.json'
    $lockPath = Join-Path $RepositoryRoot 'packaging\runtime-lock.json'
    $catalog = Read-DependencyCatalog $catalogPath
    $null = Assert-DependencyLock $catalog $lockPath
    foreach ($fault in @('version', 'integrity', 'source')) {
        $bad = Read-DependencyCatalog $catalogPath
        $bad.components[0].$fault = 'invalid-contract-value'
        Expect-Failure { $null = Assert-DependencyLock $bad $lockPath } '' "Dependency guard accepted a mismatched $fault."
    }
    Write-Host 'Dependency catalog mismatch guards passed.'

    # Arbitrary component/runtime/provider names exercise the shared preparation path.
    $fixture = Read-DependencyCatalog $catalogPath
    $fixture.components = @([pscustomobject]@{id='fixture-agent';manager='npm';package='@fixture/agent';version='1.2.3';source='https://registry.npmjs.org/@fixture/agent/-/agent-1.2.3.tgz';integrity='sha512-fixture'})
    $fixture.bundle = [pscustomobject]@{default_target='fixture';targets=@([pscustomobject]@{id='fixture';runtime='arbitrary-agent';provider='arbitrary-model';model='model-x';credential_ref='fixture-key'})}
    $dependencies = Get-RuntimeDependencies $fixture
    Assert ($dependencies.Count -eq 1 -and $dependencies['@fixture/agent'] -eq '1.2.3') 'Dependency preparation assumes a concrete provider.'
    $fixtureDirectory = Join-Path $FixtureRoot 'provider-neutral'
    New-Item -ItemType Directory -Path $fixtureDirectory -Force | Out-Null
    $fixtureLock = Join-Path $fixtureDirectory 'package-lock.json'
    $lock = @{lockfileVersion=3;packages=@{''=@{dependencies=$dependencies};'node_modules/@fixture/agent'=@{version='1.2.3';resolved=$fixture.components[0].source;integrity=$fixture.components[0].integrity}}}
    $lock | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $fixtureLock -Encoding utf8NoBOM
    $null = Assert-DependencyLock $fixture $fixtureLock
    $lock.packages[''].dependencies['undeclared'] = '1.0.0'
    $lock | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $fixtureLock -Encoding utf8NoBOM
    Expect-Failure { $null = Assert-DependencyLock $fixture $fixtureLock } '' 'Undeclared direct package accepted.'
    foreach ($fault in @('manager', 'duplicate-component', 'missing-default', 'empty-targets')) {
        $bad = $fixture | ConvertTo-Json -Depth 12 | ConvertFrom-Json
        switch ($fault) {
            'manager' { $bad.components[0].manager = 'unknown' }
            'duplicate-component' { $bad.components += $bad.components[0] }
            'missing-default' { $bad.bundle.default_target = 'missing' }
            'empty-targets' { $bad.bundle.targets = @() }
        }
        Expect-Failure { $null = Get-RuntimeDependencies $bad } '' "Invalid description accepted: $fault"
    }
    Write-Host 'Provider-neutral preparation and bundle description contracts passed.'
}

function Test-ApplicationVersionHelper([string]$RepositoryRoot, [string]$FixtureRoot) {
    $version = Get-ApplicationVersion $RepositoryRoot
    Assert ($version -match '^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$') "Unexpected application version: $version"
    Assert ((Get-ReleaseVersion $RepositoryRoot) -ceq $version) 'Get-ReleaseVersion must delegate to Get-ApplicationVersion.'
    $badRepo = Join-Path $FixtureRoot 'missing-version-repo'
    $buildinfoDir = Join-Path $badRepo 'internal/buildinfo'
    New-Item -ItemType Directory -Path $buildinfoDir -Force | Out-Null
    Set-Content -LiteralPath (Join-Path $buildinfoDir 'buildinfo.go') -Value 'package buildinfo' -Encoding utf8NoBOM
    Expect-Failure { Get-ApplicationVersion $badRepo } 'Cannot resolve application version'
}

function Get-TopLevelParamDefault([string]$ScriptText, [string]$ParameterName) {
    $tokens = $null
    $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseInput($ScriptText, [ref]$tokens, [ref]$errors)
    Assert ($null -eq $errors -or $errors.Count -eq 0) 'Bound script must parse cleanly.'
    $param = @($ast.ParamBlock.Parameters | Where-Object { $_.Name.VariablePath.UserPath -eq $ParameterName })
    Assert ($param.Count -eq 1) "Expected single parameter $ParameterName in parsed script."
    return $param[0].DefaultValue.Value
}

function Test-ScriptParameterDefaultHelper([string]$RepositoryRoot) {
    $installerText = Get-Content -LiteralPath (Join-Path $RepositoryRoot 'install.ps1') -Raw
    $bound = Set-ScriptParameterDefault $installerText 'Repository' 'example-org/asterhand-fork'
    Assert ((Get-TopLevelParamDefault $bound 'Repository') -ceq 'example-org/asterhand-fork') 'Real install.ps1 $Repository default did not update.'
    $expected = $installerText.Replace("[string]`$Repository = 'jackgan90/Asterhand'", "[string]`$Repository = 'example-org/asterhand-fork'")
    Assert ($bound -ceq $expected) 'AST binding changed unexpected bytes in real install.ps1.'

    $variants = @(
        "param(`n[string]`$Repository = 'orig/repo'`n)`n",
        "param(`r`n  [string]`$Repository = 'orig/repo',`r`n  [string]`$Other = 'keep'`r`n)`r`n",
        "param(`n`t[ValidatePattern('.*')][string]`$Repository = 'orig/repo',`n`t[switch]`$Flag`n)`n",
        "param(`r`n        [string][ValidatePattern('.*')]`$Repository = 'orig/repo'`r`n)`r`n",
        "param(`n`$Repository = 'orig/repo'`n)`nfunction Inner { param([string]`$Repository = 'inner/repo') }`n"
    )
    foreach ($variant in $variants) {
        $updated = Set-ScriptParameterDefault $variant 'Repository' 'custom/target'
        Assert ((Get-TopLevelParamDefault $updated 'Repository') -ceq 'custom/target') 'Whitespace/attribute variant binding failed.'
        $expectedCrlf = $variant.Contains("`r`n")
        Assert ($updated.Contains("`r`n") -eq $expectedCrlf) 'Binding altered line-ending style.'
        if ($variant.Contains('inner/repo')) {
            Assert ($updated.Contains("`$Repository = 'inner/repo'")) 'Nested function parameter was unexpectedly modified.'
        }
    }

    $quoted = Set-ScriptParameterDefault "param([string]`$Repository = 'orig/repo')" 'Repository' "owner's/repo"
    Assert ((Get-TopLevelParamDefault $quoted 'Repository') -ceq "owner's/repo") 'Single-quote escaping failed.'

    Expect-Failure { Set-ScriptParameterDefault $installerText 'MissingParam' 'a/b' } 'Cannot bind installer default: MissingParam'
    Expect-Failure { Set-ScriptParameterDefault 'Write-Output 1' 'Repository' 'a/b' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault 'param([string]$Repository)' 'Repository' 'a/b' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault 'param([string]$Repository = "a/b")' 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault 'param([string]$Repository = "$env:USER/repo")' 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault 'param([string]$Repository = (Join-Path ''a'' ''b''))' 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault 'param([int]$Repository = 42)' 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    $hereStringScript = "param([string]`$Repository = @'`norig/repo`n'@)"
    Expect-Failure { Set-ScriptParameterDefault $hereStringScript 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault "param([string]`$Repository = 'a/b', [string]`$Repository = 'c/d')" 'Repository' 'e/f' } 'Cannot bind installer default: Repository'
    Expect-Failure { Set-ScriptParameterDefault "param([string]`$Repository = 'a/b'" 'Repository' 'c/d' } 'Cannot bind installer default: Repository'
    Write-Host 'Application version and AST parameter binding guards passed.'
}

$checks = New-Object 'System.Collections.Generic.List[string]'
$report = [ordered]@{status='running';powershell=$PSVersionTable.PSVersion.ToString();checks=$checks}
try {
    Test-DependencyCatalogGuards $repo $workDirectory
    $checks.Add('dependency-catalog-and-provider-neutral-lock-guards')
    Test-ApplicationVersionHelper $repo $workDirectory
    $checks.Add('application-version-and-release-version-delegation')
    Test-ScriptParameterDefaultHelper $repo
    $checks.Add('ast-script-parameter-default-binding-and-rejections')
    $report.status = 'passed'
} catch {
    $report.status = 'failed'
    $report.error = $_.Exception.Message
    throw
} finally {
    if ($ownsWorkspace) {
        if (Test-Path -LiteralPath $workDirectory) { Remove-Item -LiteralPath $workDirectory -Recurse -Force }
    } else {
        Write-TestReport $report (Join-Path $workDirectory 'dependency-tools.json') -Depth 6
    }
}
