#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidateSet('Default', 'App1', 'App2')]
    [string]$Group
)
$ErrorActionPreference = 'Stop'

if ($Group -eq 'Default') {
    $packages = @(go list ./...)
    if ($LASTEXITCODE -ne 0) { throw 'Go package discovery failed' }
    $separate = @(go list ./internal/launch ./internal/app)
    if ($LASTEXITCODE -ne 0 -or $separate.Count -ne 2) { throw 'Expected the launcher and app packages' }
    $remaining = @($packages | Where-Object { $_ -cnotin $separate })
    if (!$remaining.Count -or $remaining.Count + 2 -ne $packages.Count) {
        throw 'The launcher and app must each appear once in go list ./...'
    }

    # Let both PowerShell hosts compile the installer helper without competing
    # with other packages. Keep the individual stage and process deadlines.
    go test -count=1 -v ./internal/launch
    if ($LASTEXITCODE -ne 0) { throw 'Launcher tests failed' }
    go test -count=1 @remaining
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed' }
    return
}

# Use the same inventory on both runners, including examples and fuzz seeds.
$listing = @(go test -count=1 -list '^(Test|Example|Fuzz)' ./internal/app)
if ($LASTEXITCODE -ne 0) { throw "Application test discovery failed: $listing" }
[string[]]$names = @($listing | Where-Object { $_ -cmatch '^(Test|Example|Fuzz)' })
[Array]::Sort($names, [StringComparer]::Ordinal)
$offset = if ($Group -eq 'App1') { 0 } else { 1 }
$expected = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
for ($i = $offset; $i -lt $names.Length; $i += 2) {
    if (!$expected.Add($names[$i])) { throw "Duplicate test name: $($names[$i])" }
}
if (!$expected.Count) { throw "No tests selected for $Group" }
Write-Host "$Group selected $($expected.Count) of $($names.Length) application tests"
$pattern = '^(' + ($expected -join '|') + ')$'

# Check top-level run events rather than counting PASS lines. Subtests are
# selected by their parent, and an explicit t.Skip still emits a run event.
go test -count=1 -json -run $pattern ./internal/app | ForEach-Object {
    $record = ConvertFrom-Json -InputObject $_ -AsHashtable
    if ($record.Output) { [Console]::Write($record.Output) }
    if ($record.Action -eq 'run' -and !$record.Test.Contains('/')) {
        if (!$expected.Remove($record.Test)) { throw "Unexpected or repeated test: $($record.Test)" }
    }
}
if ($LASTEXITCODE -ne 0) { throw "$Group failed" }
if ($expected.Count) { throw "Missing tests: $($expected -join ', ')" }
