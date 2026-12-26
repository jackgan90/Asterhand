#requires -Version 5.1
# Shared PowerShell 5.1 / 7 test helpers. Keep every function Set-StrictMode safe.

function Assert([bool]$Condition, [string]$Message) {
    if (-not $Condition) { throw $Message }
}

function Expect-Failure {
    param(
        [Parameter(Mandatory)][scriptblock]$Action,
        [string]$Pattern = '',
        [string]$Message = ''
    )
    try {
        $null = & $Action
    } catch {
        if (-not $Pattern -or $_.Exception.Message -match $Pattern) { return }
        throw
    }
    if ($Message) { throw $Message }
    if ($Pattern) { throw "Expected failure matching: $Pattern" }
    throw 'Expected failure.'
}

function Resolve-TestPath([string]$Path) {
    return $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path)
}

function Initialize-TestOutputDirectory {
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$AllowExisting,
        [string]$ExistsMessage = 'Choose a new test output directory.'
    )
    $resolved = Resolve-TestPath $Path
    if (-not $AllowExisting -and (Test-Path -LiteralPath $resolved)) {
        throw $ExistsMessage
    }
    New-Item -ItemType Directory -Path $resolved -Force | Out-Null
    return $resolved
}

function New-TestTempDirectory([string]$Prefix = 'asterhand-test') {
    $directory = Join-Path ([IO.Path]::GetTempPath()) ($Prefix + '-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $directory -Force | Out-Null
    return $directory
}

function Write-TestReport {
    param(
        [Parameter(Mandatory)]$Report,
        [Parameter(Mandatory)][string]$Path,
        [int]$Depth = 8,
        [switch]$PassThru
    )
    $resolved = Resolve-TestPath $Path
    $json = $Report | ConvertTo-Json -Depth $Depth
    [IO.File]::WriteAllText($resolved, $json + [Environment]::NewLine, (New-Object System.Text.UTF8Encoding($false)))
    if ($PassThru) { return $json }
}

function Read-ScriptAst([string]$Path) {
    $resolved = Resolve-TestPath $Path
    $tokens = $null
    $parseErrors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseFile($resolved, [ref]$tokens, [ref]$parseErrors)
    if ($null -ne $parseErrors -and $parseErrors.Count -gt 0) {
        throw "Script syntax is invalid ($resolved): $($parseErrors[0].Message)"
    }
    return $ast
}

function Get-ScriptFunctionAst($Ast, [string]$Name) {
    $definitions = @($Ast.FindAll({
        param($node)
        $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $Name
    }, $true))
    if ($definitions.Count -ne 1) {
        throw "Expected exactly one function definition for '$Name', found $($definitions.Count)."
    }
    return $definitions[0]
}

function Get-ScriptFunctionsBlock($Ast, [string[]]$Names) {
    $blocks = New-Object 'System.Collections.Generic.List[string]'
    foreach ($name in $Names) {
        $definition = Get-ScriptFunctionAst $Ast $name
        $blocks.Add($definition.Extent.Text)
    }
    return [scriptblock]::Create(($blocks -join "`n"))
}
