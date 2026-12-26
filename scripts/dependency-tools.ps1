#requires -Version 7.0
Set-StrictMode -Version Latest

function Get-ApplicationVersion([string]$RepositoryRoot) {
    $source = Get-Content -LiteralPath (Join-Path $RepositoryRoot 'internal/buildinfo/buildinfo.go') -Raw
    if ($source -notmatch 'const Version = "([^"]+)"') { throw 'Cannot resolve application version.' }
    return $Matches[1]
}

function Set-ScriptParameterDefault([string]$ScriptText, [string]$ParameterName, [string]$Value) {
    if ([string]::IsNullOrEmpty($ScriptText) -or [string]::IsNullOrWhiteSpace($ParameterName)) {
        throw "Cannot bind installer default: $ParameterName"
    }
    $tokens = $null
    $parseErrors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseInput($ScriptText, [ref]$tokens, [ref]$parseErrors)
    if ($null -eq $ast -or ($null -ne $parseErrors -and $parseErrors.Count -gt 0)) {
        $detail = if ($null -ne $parseErrors -and $parseErrors.Count -gt 0) { $parseErrors[0].Message } else { 'unknown parse error' }
        throw "Cannot bind installer default: $ParameterName (script parse error: $detail)"
    }
    if ($null -eq $ast.ParamBlock -or $null -eq $ast.ParamBlock.Parameters) {
        throw "Cannot bind installer default: $ParameterName"
    }
    $matched = @($ast.ParamBlock.Parameters | Where-Object {
        $_.Name.VariablePath.UserPath -eq $ParameterName
    })
    if ($matched.Count -ne 1) {
        throw "Cannot bind installer default: $ParameterName"
    }
    $defaultValue = $matched[0].DefaultValue
    if ($null -eq $defaultValue -or
        $defaultValue -isnot [System.Management.Automation.Language.StringConstantExpressionAst] -or
        $defaultValue.StringConstantType -ne [System.Management.Automation.Language.StringConstantType]::SingleQuoted) {
        throw "Cannot bind installer default: $ParameterName"
    }
    $literal = "'" + $Value.Replace("'", "''") + "'"
    $updated = $ScriptText.Substring(0, $defaultValue.Extent.StartOffset) + $literal + $ScriptText.Substring($defaultValue.Extent.EndOffset)
    $verifyTokens = $null
    $verifyErrors = $null
    $null = [System.Management.Automation.Language.Parser]::ParseInput($updated, [ref]$verifyTokens, [ref]$verifyErrors)
    if ($null -ne $verifyErrors -and $verifyErrors.Count -gt 0) {
        throw "Cannot bind installer default: $ParameterName (resulting script parse error: $($verifyErrors[0].Message))"
    }
    return $updated
}

function Get-SourceFingerprint([string]$Repository) {
    $files = [Collections.Generic.List[IO.FileInfo]]::new()
    # Reserve generated/local-state directories, but include every first-party
    # directory and root file so newly imported packages and embeds invalidate it.
    $excluded = @('.git','.codex','.agents','.gemini','.claude','.cursor','.aws','.idea','.vscode','.playwright-cli',
        'bin','dist','out','work','coverage','test-results','playwright-report','output/playwright',
        'node_modules','web/node_modules','web/dist','local','data','artifacts','secrets')
    $pending = [Collections.Generic.Stack[IO.DirectoryInfo]]::new()
    $pending.Push([IO.DirectoryInfo]::new($Repository))
    while ($pending.Count) {
        foreach ($entry in $pending.Pop().EnumerateFileSystemInfos()) {
            $relative = [IO.Path]::GetRelativePath($Repository, $entry.FullName).Replace('\','/')
            if ($relative -in $excluded -or ($relative -match '^\.env(?:\..*)?$' -and $relative -ne '.env.example')) { continue }
            if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Build input cannot be a reparse point: $relative" }
            if ($entry -is [IO.DirectoryInfo]) { $pending.Push($entry) }
            else { $files.Add($entry) }
        }
    }
    # Local replacements can change outside this input tree. Release/local builds
    # use the module's pinned dependencies rather than external source workspaces.
    if ((Get-Content -LiteralPath (Join-Path $Repository 'go.mod') -Raw) -match '=>\s*(?:["'']?(?:\.{1,2}[/\\]|[/\\]|[A-Za-z]:))') {
        throw 'Local Go replacements are not supported by reproducible application builds.'
    }
    $lines = foreach ($file in ($files | Sort-Object FullName)) {
        [IO.Path]::GetRelativePath($Repository,$file.FullName).Replace('\','/') + ':' + (Get-FileHash -LiteralPath $file.FullName).Hash.ToLowerInvariant()
    }
    return [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes(($lines -join "`n")))).ToLowerInvariant()
}

function Read-DependencyCatalog([string]$Path) {
    $catalog = Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json
    if ($catalog.schema -ne 2) { throw 'Unsupported dependency catalog schema.' }
    foreach ($name in @('go','node','tailscale')) {
        if ($catalog.$name.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$') {
            throw "Use an exact version for $name."
        }
    }
    if ($catalog.vc_runtime.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$') { throw 'Use an exact four-part VC++ runtime version.' }
    foreach ($name in @('go','node','tailscale','vc_runtime')) {
        $uri = [uri]$catalog.$name.windows_amd64_url
        if ($uri.Scheme -ne 'https' -or $uri.UserInfo -or $catalog.$name.windows_amd64_sha256 -notmatch '^[a-fA-F0-9]{64}$') {
            throw "Invalid download metadata for $name."
        }
    }
    if (@($catalog.windows_native_modules).Count -eq 0) { throw 'Windows native component checks are required.' }
    if ($catalog.PSObject.Properties['webview2']) {
        $wv = $catalog.webview2
        if ($wv.version -notmatch '^\d+\.\d+\.\d+\.\d+$' -or $wv.minimum_runtime_version -notmatch '^\d+\.\d+\.\d+\.\d+$' -or
            $wv.windows_amd64_url -notmatch '^https://msedge\.[a-z.]+/filestreamingservice/files/[a-f0-9-]+/MicrosoftEdgeWebView2RuntimeInstallerX64\.exe$' -or
            $wv.windows_amd64_sha256 -notmatch '^[a-fA-F0-9]{64}$') { throw 'WebView2 requires fixed official installer metadata and a minimum Runtime version.' }
    }
    foreach ($module in $catalog.windows_native_modules) {
        if ($module -notmatch '^runtime/node_modules/[A-Za-z0-9@_./-]+\.node$' -or $module -match '(^|/)\.\.(/|$)') { throw 'Invalid Windows native component check path.' }
    }
    Assert-BundleDescription $catalog
    return $catalog
}

function Assert-BundleDescription($Catalog) {
    if (@($Catalog.components).Count -eq 0 -or @($Catalog.bundle.targets).Count -eq 0) { throw 'Bundle components and targets are required.' }
    $ids = @{}; $packages = @{}
    foreach ($component in $Catalog.components) {
        if ($component.id -notmatch '^[a-z][a-z0-9_-]*$' -or $ids.ContainsKey($component.id) -or
            $component.manager -ne 'npm' -or $component.package -notmatch '^(@[a-z0-9_-]+/)?[a-z0-9_.-]+$' -or
            $packages.ContainsKey($component.package) -or $component.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$') {
            throw 'Invalid, duplicate or unsupported bundle component.'
        }
        $ids[$component.id] = $true; $packages[$component.package] = $true
    }
    $targets = @{}
    foreach ($target in $Catalog.bundle.targets) {
        if ($target.id -notmatch '^[a-z][a-z0-9_-]*$' -or $targets.ContainsKey($target.id) -or
            -not $target.runtime -or -not $target.provider -or -not $target.model -or
            $target.credential_ref -notmatch '^[a-z][a-z0-9_-]{0,63}$') { throw 'Invalid or duplicate bundle target.' }
        $targets[$target.id] = $true
    }
    if (-not $targets.ContainsKey($Catalog.bundle.default_target)) { throw 'Bundle default target is not declared.' }
}

function Get-RuntimeDependencies($Catalog) {
    Assert-BundleDescription $Catalog
    $dependencies = [ordered]@{}
    foreach ($component in $Catalog.components) { $dependencies[$component.package] = $component.version }
    return $dependencies
}

function Assert-DependencyLock($Catalog, [string]$LockPath) {
    $expected = Get-RuntimeDependencies $Catalog
    $lock = Get-Content -LiteralPath $LockPath -Raw | ConvertFrom-Json -AsHashtable
    if ($lock.lockfileVersion -ne 3) { throw 'Expected npm lockfileVersion 3.' }
    if ($lock.packages[''].dependencies.Count -ne $expected.Count) { throw 'Lock contains missing or undeclared direct dependencies.' }
    foreach ($component in $Catalog.components) {
        $name = $component.package
        if ($lock.packages[''].dependencies[$name] -ne $component.version -or
            $lock.packages["node_modules/$name"].version -ne $component.version) {
            throw "Catalog / lock version mismatch: $name"
        }
        $package = $lock.packages["node_modules/$name"]
        if ($package.resolved -ne $component.source -or $package.integrity -ne $component.integrity) {
            throw "Catalog / lock source or integrity mismatch: $name"
        }
    }
    foreach ($entry in $lock.packages.GetEnumerator()) {
        if ($entry.Key -eq '') { continue }
        if ($entry.Value['link'] -eq $true) { throw "Linked runtime dependency is not reproducible: $($entry.Key)" }
        if ($entry.Value['inBundle'] -eq $true) {
            # npm-bundled children inherit their enclosing tarball's integrity.
            $parent = $entry.Key
            do {
                $index = $parent.LastIndexOf('/node_modules/')
                if ($index -lt 0) { throw "Bundled dependency has no locked parent: $($entry.Key)" }
                $parent = $parent.Substring(0,$index)
            } while (-not $lock.packages[$parent]['integrity'])
            continue
        }
        if ($entry.Value['resolved'] -notlike 'https://registry.npmjs.org/*' -or $entry.Value['integrity'] -notmatch '^sha(256|384|512)-') {
            throw "Unpinned runtime dependency: $($entry.Key)"
        }
    }
    return $lock
}

function Assert-PreparedDependencies([string]$Repository, [string]$NodeDistribution, [string]$RuntimeRoot, [string]$Go) {
    $catalog = Read-DependencyCatalog (Join-Path $Repository 'packaging\dependencies.json')
    $lockPath = Join-Path $Repository 'packaging\runtime-lock.json'
    $lock = Assert-DependencyLock $catalog $lockPath
    if ((Get-FileHash $lockPath).Hash -ne (Get-FileHash (Join-Path $RuntimeRoot 'package-lock.json')).Hash) {
        throw 'Runtime dependency lock differs from packaging/runtime-lock.json.'
    }
    $node = Join-Path $NodeDistribution 'node.exe'
    if ((& $node --version) -ne ('v' + $catalog.node.version) -or $LASTEXITCODE -ne 0) { throw 'Node version mismatch.' }
    $goVersion = & $Go version
    if ($LASTEXITCODE -ne 0 -or $goVersion -notmatch ('go' + [regex]::Escape($catalog.go.version) + '\s')) { throw 'Go compiler version mismatch.' }
    # Check every installed package present in the lock. Platform-specific optional
    # packages may be absent; installed copies must always match their locked version.
    foreach ($entry in $lock.packages.GetEnumerator()) {
        if ($entry.Key -eq '') { continue }
        $packagePath = Join-Path $RuntimeRoot ($entry.Key + '/package.json')
        if (-not (Test-Path -LiteralPath $packagePath)) {
            if ($entry.Value['optional'] -eq $true) { continue }
            throw "Missing locked runtime package: $($entry.Key)"
        }
        $package = Get-Content -LiteralPath $packagePath -Raw | ConvertFrom-Json
        if ($package.version -ne $entry.Value.version) { throw "Installed dependency version mismatch: $($entry.Key)" }
    }
    return $catalog
}
