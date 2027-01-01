package devnodes

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A private launcher tree exercises the real PowerShell parser and status
// checks without reading a user's groups, invoking Go, or starting a node.
func runLauncherFixture(t *testing.T, script string) {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("PowerShell 7 required")
	}
	root := t.TempDir()
	if err = os.Mkdir(filepath.Join(root, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"dev-nodes.ps1", "build-media-decoder.ps1", "dependency-tools.ps1", "release-prepare.ps1"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", file))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "scripts", file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = root
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher: %v\n%s", err, data)
	}
}

func TestDevelopmentLauncherManifestAndInterruptedBuild(t *testing.T) {
	runLauncherFixture(t, `
$ErrorActionPreference='Stop'
$launcher='./scripts/dev-nodes.ps1'
$directory='out/dev-nodes/fixture'
$path="$directory/nodes.json"
[void][IO.Directory]::CreateDirectory("$directory/A/home")
$spec=@{schema=1; count=2; base_port=65532}
[IO.File]::WriteAllText($path, ($spec | ConvertTo-Json))
$runtime="$directory/A/home/runtime.json"
[IO.File]::WriteAllText($runtime, (@{development="A";address="127.0.0.1:65532";pid=$PID} | ConvertTo-Json))
[IO.File]::SetLastWriteTimeUtc($runtime, (Get-Process -Id $PID).StartTime.ToUniversalTime().AddSeconds(-20))
$status=(& $launcher -Group fixture -Action Status 6>&1) -join ' '
if ($status -notmatch 'A stopped.*B stopped') { throw 'stale PID was not ignored' }
$spec.extra=1
[IO.File]::WriteAllText($path, ($spec | ConvertTo-Json))
try { & $launcher -Group fixture -Action Status; throw 'unknown field accepted' }
catch { if ($_.Exception.Message -notlike 'Unexpected development group fields*') { throw } }
$spec.Remove('extra')
[IO.File]::WriteAllText($path, ($spec | ConvertTo-Json))
$env:GOOS='plan9'
$env:GOARCH='arm'
[Environment]::SetEnvironmentVariable('GOAMD64',[NullString]::Value)
function Invoke-FixtureBuild {
    if ($env:GOOS -ne 'windows' -or $env:GOARCH -ne 'amd64' -or $env:CGO_ENABLED -ne '0' -or $env:GOAMD64 -ne 'v1') {
        throw 'unexpected build environment'
    }
    throw 'fixture interrupted'
}
try { & $launcher -Group fixture -Headless -Go Invoke-FixtureBuild; throw 'build should have stopped' }
catch { if ($_.Exception.Message -ne 'fixture interrupted') { throw } }
if ($env:GOOS -ne 'plan9' -or $env:GOARCH -ne 'arm' -or $null -ne $env:GOAMD64) { throw 'caller environment changed' }
. $launcher -Group fixture -Action Status
[void][IO.Directory]::CreateDirectory('internal/buildinfo')
[IO.File]::WriteAllText('internal/buildinfo/buildinfo.go','const Version = "example"')
$digest='a'*64
$build=Join-Path $root ('builds/'+$digest.Substring(0,16))
[void][IO.Directory]::CreateDirectory($build)
$exe=Join-Path $build 'AsterhandInputHost.exe'
[IO.File]::WriteAllText($exe,'fixture')
$receipt=Join-Path $build 'input-host.json'
$bundle=@{schema=1;version='example';source_sha256=$digest;sha256=(Get-FileHash $exe).Hash.ToLowerInvariant()}
[IO.File]::WriteAllText($receipt, ($bundle | ConvertTo-Json))
if (Test-DevInputHost $build $digest) { throw 'missing recorder accepted' }
$recorder=Join-Path $build 'AsterhandRecorder.exe'
$record=Join-Path $build 'recorder.json'
[IO.File]::WriteAllText($recorder,'recording fixture')
$identity=$bundle.Clone()
$identity.sha256=(Get-FileHash $recorder).Hash.ToLowerInvariant()
[IO.File]::WriteAllText($record, ($identity | ConvertTo-Json))
if (Test-DevInputHost $build $digest) { throw 'missing media decoder accepted' }
$decoder=Join-Path $build 'AsterhandMediaDecoder.exe'
$decoderManifest=Join-Path $build 'media-decoder.json'
[IO.File]::WriteAllText($decoder,'decoder fixture')
$decoderIdentity=$bundle.Clone()
$decoderIdentity.sha256=(Get-FileHash $decoder).Hash.ToLowerInvariant()
[IO.File]::WriteAllText($decoderManifest, ($decoderIdentity | ConvertTo-Json))
if (-not (Test-DevMediaDecoder $build $digest)) { throw 'valid media decoder rejected' }
if (-not (Test-DevInputHost $build $digest)) { throw 'valid host rejected' }
$management=Join-Path $build 'AsterhandManagementHost.exe'
$managementManifest=Join-Path $build 'management-host.json'
[IO.File]::WriteAllText($management,'management fixture')
if (Test-DevInputHost $build $digest -WithManagement) { throw 'missing management manifest accepted' }
$managementIdentity=$bundle.Clone()
$managementIdentity.sha256=(Get-FileHash $management).Hash.ToLowerInvariant()
[IO.File]::WriteAllText($managementManifest, ($managementIdentity | ConvertTo-Json))
if (-not (Test-DevInputHost $build $digest -WithManagement)) { throw 'valid desktop bundle rejected' }
$managementIdentity.source_sha256=$digest.Substring(0,16)+('d'*48)
[IO.File]::WriteAllText($managementManifest, ($managementIdentity | ConvertTo-Json))
if (Test-DevInputHost $build '' -WithManagement) { throw 'mixed management host accepted' }
$managementIdentity.source_sha256=$digest
[IO.File]::WriteAllText($managementManifest, ($managementIdentity | ConvertTo-Json))
[IO.File]::Delete($management)
if (Test-DevInputHost $build '' -WithManagement) { throw 'missing management host accepted' }
[IO.File]::WriteAllText($decoder,'modified decoder')
if (Test-DevMediaDecoder $build '') { throw 'modified media decoder accepted standalone' }
if (Test-DevInputHost $build '') { throw 'modified media decoder accepted' }
[IO.File]::WriteAllText($decoder,'decoder fixture')
$decoderIdentity.source_sha256=$digest.Substring(0,16)+('c'*48)
[IO.File]::WriteAllText($decoderManifest, ($decoderIdentity | ConvertTo-Json))
if (Test-DevInputHost $build '') { throw 'mixed media decoder accepted' }
$decoderIdentity.source_sha256=$digest
[IO.File]::WriteAllText($decoderManifest, ($decoderIdentity | ConvertTo-Json))
[IO.File]::WriteAllText($recorder,'modified')
if (Test-DevInputHost $build '') { throw 'modified recording helper accepted' }
[IO.File]::WriteAllText($recorder,'recording fixture')
$identity.source_sha256=$digest.Substring(0,16)+('b'*48)
[IO.File]::WriteAllText($record, ($identity | ConvertTo-Json))
if (Test-DevInputHost $build '') { throw 'mixed recording helper accepted' }
$identity.source_sha256=$digest
[IO.File]::WriteAllText($record, ($identity | ConvertTo-Json))
$bundle.version='outdated'
[IO.File]::WriteAllText($receipt, ($bundle | ConvertTo-Json))
if (Test-DevInputHost $build $digest) { throw 'stale host version accepted' }
[IO.File]::WriteAllText($exe,'different')
if (Test-DevInputHost $build '') { throw 'modified running host accepted' }
exit 0
`)
}

const launcherFixture = `
$ErrorActionPreference='Stop'
$directory='out/dev-nodes/fixture'
[void][IO.Directory]::CreateDirectory("$directory/A/home")
[IO.File]::WriteAllText("$directory/nodes.json",'{"schema":1,"count":2,"base_port":26500}')
. ./scripts/dev-nodes.ps1 -Group fixture -Action Status
$ProgramDirectory=Join-Path $root 'no-installation'
$instanceA=@(Get-DevGroup)[0]
. ./scripts/dependency-tools.ps1
function New-FixtureBuild([string]$Digest) {
    $path=Join-Path $root ('builds/'+$Digest.Substring(0,16))
    [void][IO.Directory]::CreateDirectory($path)
    [IO.File]::WriteAllText("$path/asterhand.exe", $Digest)
    [IO.File]::WriteAllText("$path/application.sha256",(Get-FileHash "$path/asterhand.exe").Hash)
    return $path
}
`

func TestDevelopmentLauncherWaitsForFreshMetadata(t *testing.T) {
	runLauncherFixture(t, launcherFixture+`
$runtime=$instanceA.Record
[IO.File]::WriteAllText($runtime,'{')
[IO.File]::WriteAllText("$directory/A/home/config.json",'{"node_id":"fixture"}')
$lock=[IO.File]::Open("$directory/A/home/service.lock",'OpenOrCreate','ReadWrite','None')
try {
    $caught=$false
    try { Get-DevProcess $instanceA -ForStart } catch { $caught=$true }
    if (-not $caught) { throw 'cannot recover a damaged record for a locked home' }
} finally { $lock.Dispose() }
if (Get-DevProcess $instanceA -ForStart) { throw 'unexpected running node' }
$proc=[pscustomobject]@{Id=321;HasExited=$false;StartTime=[DateTime]::UtcNow.AddSeconds(-2);Path="$root/builds/1111111111111111/asterhand.exe"}
function Start-Process { return $proc }
function Get-Process { return $proc }
function Invoke-RestMethod { return @{pid=321;node_id='fixture'} }
$script:polls=0
function Start-Sleep {
    $script:polls++
    if ($script:polls -eq 2) {
        [IO.File]::WriteAllText($runtime,'{"development":"A","address":"127.0.0.1:26500","pid":321}')
    }
    if ($script:polls -gt 2) { throw 'fresh record not used' }
}
$ready=Start-DevNode $instanceA $proc.Path $null
if ($ready.Id -ne 321 -or $script:polls -ne 2) { throw 'startup did not wait for the verified process' }
`)
}

func TestDevelopmentLauncherRejectsChangedHostInputs(t *testing.T) {
	runLauncherFixture(t, launcherFixture+`
[void][IO.Directory]::CreateDirectory('internal/buildinfo')
[IO.File]::WriteAllText('internal/buildinfo/buildinfo.go','const Version = "example"')
[IO.File]::WriteAllText('scripts/build-media-decoder.ps1', @'
param($Go,$OutputDirectory,$SourceDigest)
$binary=Join-Path $OutputDirectory 'AsterhandMediaDecoder.exe'
[IO.File]::WriteAllText($binary,'fixture')
$bundle=@{schema=1;version='example';source_sha256=$SourceDigest;sha256=(Get-FileHash $binary).Hash.ToLowerInvariant()}
[IO.File]::WriteAllText("$OutputDirectory/media-decoder.json", ($bundle | ConvertTo-Json))
'@)
[IO.File]::WriteAllText('scripts/build-input-host.ps1', @'
param($Go,$OutputDirectory,$SourceDigest,[switch]$SkipMediaDecoder)
if (-not $SkipMediaDecoder) { throw 'dev-nodes desktop build should pass -SkipMediaDecoder' }
$binary=Join-Path $OutputDirectory 'AsterhandInputHost.exe'
[IO.File]::WriteAllText($binary,'fixture')
$bundle=@{schema=1;version='example';source_sha256=$SourceDigest;sha256=(Get-FileHash $binary).Hash.ToLowerInvariant()}
[IO.File]::WriteAllText("$OutputDirectory/input-host.json", ($bundle | ConvertTo-Json))
[IO.File]::WriteAllText("$OutputDirectory/AsterhandRecorder.exe",'fixture')
[IO.File]::WriteAllText("$OutputDirectory/recorder.json", ($bundle | ConvertTo-Json))
[IO.File]::WriteAllText('changed.txt','changed during host build')
'@)
[IO.File]::WriteAllText('scripts/build-management-host.ps1', @'
param($Go,$OutputDirectory,$SourceDigest)
$binary=Join-Path $OutputDirectory 'AsterhandManagementHost.exe'
[IO.File]::WriteAllText($binary,'management fixture')
$bundle=@{schema=1;version='example';source_sha256=$SourceDigest;sha256=(Get-FileHash $binary).Hash.ToLowerInvariant()}
[IO.File]::WriteAllText("$OutputDirectory/management-host.json", ($bundle | ConvertTo-Json))
'@)
$prior=New-FixtureBuild (Get-SourceFingerprint $repo)
try { Get-DevBuild; throw 'source change accepted' }
catch { if ($_.Exception.Message -notlike 'Source changed during the build*') { throw } }
if (-not (Test-Path -LiteralPath "$prior/AsterhandManagementHost.exe")) { throw 'management host build did not run' }
if (Test-Path -LiteralPath "$prior/management-host.json") { throw 'dirty management host record retained' }
if (Test-Path -LiteralPath "$prior/input-host.json") { throw 'dirty host record retained' }
if (Test-Path -LiteralPath "$prior/media-decoder.json") { throw 'dirty decoder record retained' }
if (-not (Test-Path -LiteralPath "$prior/application.sha256")) { throw 'valid application receipt removed' }
`)
}

func TestDevelopmentLauncherHeadlessDecoderBuildAndReuse(t *testing.T) {
	runLauncherFixture(t, launcherFixture+`
[void][IO.Directory]::CreateDirectory('internal/buildinfo')
[IO.File]::WriteAllText('internal/buildinfo/buildinfo.go','const Version = "example"')
$Headless=$true
[IO.File]::WriteAllText('scripts/build-management-host.ps1', 'throw "headless build must never invoke build-management-host.ps1"')
[IO.File]::WriteAllText('scripts/build-input-host.ps1', 'throw "headless build must never invoke build-input-host.ps1 or MSVC"')
[IO.File]::WriteAllText('scripts/build-media-decoder.ps1', @'
param($Go,$OutputDirectory,$SourceDigest)
$binary=Join-Path $OutputDirectory 'AsterhandMediaDecoder.exe'
[IO.File]::WriteAllText($binary,'headless decoder')
$bundle=@{schema=1;version='example';source_sha256=$SourceDigest;sha256=(Get-FileHash $binary).Hash.ToLowerInvariant()}
[IO.File]::WriteAllText("$OutputDirectory/media-decoder.json", ($bundle | ConvertTo-Json))
'@)
$digest=Get-SourceFingerprint $repo
$build=New-FixtureBuild $digest
$got=Get-DevBuild
if ($got -ne (Join-Path $build 'asterhand.exe')) { throw "unexpected executable: $got" }
if (-not (Test-DevMediaDecoder $build $digest)) { throw 'headless build did not produce valid media decoder' }
foreach ($file in 'AsterhandInputHost.exe','input-host.json','AsterhandManagementHost.exe','management-host.json') {
    if (Test-Path -LiteralPath (Join-Path $build $file)) { throw "headless build unexpectedly created $file" }
}

# Corrupt media-decoder.json causes -UseRunningBuild to reject the running headless build.
$UseRunningBuild=$true
function Get-DevProcess($Instance) {
    if ($Instance.Name -eq 'A') { return [pscustomobject]@{Path="$build/asterhand.exe"} }
}
if ((Get-DevApplication) -ne "$build/asterhand.exe") { throw 'valid headless running build rejected' }
[IO.File]::WriteAllText("$build/media-decoder.json", '{"schema":1,"version":"example","source_sha256":"'+$digest+'","sha256":"'+('0'*64)+'"}')
$rejected=$false
try { $null = Get-DevApplication } catch { $rejected=$true }
if (-not $rejected) { throw 'corrupt media-decoder.json accepted for -UseRunningBuild in headless mode' }
`)
}

func TestDevelopmentLauncherCleanOnlyKnownIdleBuilds(t *testing.T) {
	runLauncherFixture(t, launcherFixture+`
$current=New-FixtureBuild (Get-SourceFingerprint $repo)
$old=New-FixtureBuild ('1'*64)
$headless4=New-FixtureBuild ('9'*64)
$legacy6=New-FixtureBuild ('8'*64)
$legacy=New-FixtureBuild ('7'*64)
$h4Bundle=@{schema=1;version='example';source_sha256=('9'*64);sha256=(Get-FileHash "$headless4/asterhand.exe").Hash.ToLowerInvariant()}
[IO.File]::WriteAllText("$headless4/AsterhandMediaDecoder.exe",'9'*64)
[IO.File]::WriteAllText("$headless4/media-decoder.json",($h4Bundle | ConvertTo-Json))
foreach ($build in @($old,$legacy6,$legacy)) {
    $digest=[IO.File]::ReadAllText("$build/asterhand.exe")
    $bundle=@{schema=1;version='example';source_sha256=$digest;sha256=(Get-FileHash "$build/asterhand.exe").Hash.ToLowerInvariant()}
    [IO.File]::WriteAllText("$build/AsterhandInputHost.exe",$digest)
    [IO.File]::WriteAllText("$build/input-host.json",($bundle | ConvertTo-Json))
}
[IO.File]::WriteAllText("$legacy6/AsterhandRecorder.exe",'8'*64)
[IO.File]::WriteAllText("$legacy6/recorder.json",[IO.File]::ReadAllText("$legacy6/input-host.json"))
[IO.File]::WriteAllText("$old/AsterhandRecorder.exe",'1'*64)
[IO.File]::WriteAllText("$old/recorder.json",[IO.File]::ReadAllText("$old/input-host.json"))
[IO.File]::WriteAllText("$old/AsterhandMediaDecoder.exe",'1'*64)
[IO.File]::WriteAllText("$old/media-decoder.json",[IO.File]::ReadAllText("$old/input-host.json"))
$desktop10=New-FixtureBuild ('a'*64)
$desktopBundle=@{schema=1;version='example';source_sha256=('a'*64);sha256=(Get-FileHash "$desktop10/asterhand.exe").Hash.ToLowerInvariant()}
foreach ($helper in 'InputHost','ManagementHost','Recorder','MediaDecoder') {
    [IO.File]::WriteAllText("$desktop10/Asterhand$helper.exe",'a'*64)
}
foreach ($manifest in 'input-host','management-host','recorder','media-decoder') {
    [IO.File]::WriteAllText("$desktop10/$manifest.json",($desktopBundle | ConvertTo-Json))
}
$pinned=New-FixtureBuild ('2'*64)
$extra=New-FixtureBuild ('3'*64)
$invalid=New-FixtureBuild ('4'*64)
[IO.File]::WriteAllText("$extra/user-note.txt",'keep')
[IO.File]::WriteAllText("$invalid/asterhand.exe",'changed')
$recent=New-FixtureBuild ('5'*64)
$newest=New-FixtureBuild ('6'*64)
[IO.Directory]::SetLastWriteTimeUtc($recent,[DateTime]::UtcNow.AddSeconds(5))
[IO.Directory]::SetLastWriteTimeUtc($newest,[DateTime]::UtcNow.AddSeconds(10))
$open=[IO.File]::Open("$pinned/asterhand.exe",'Open','Read','Read')
try {
    $lock=[IO.File]::Open("$directory/A/home/service.lock",'OpenOrCreate','ReadWrite','None')
    try {
        $caught=$false
        try { & ./scripts/dev-nodes.ps1 -Group fixture -Action Clean } catch { $caught=$true }
        if (-not $caught -or -not (Test-Path $old)) { throw 'cleaned a locked group' }
    } finally { $lock.Dispose() }
    & ./scripts/dev-nodes.ps1 -Group fixture -Action Clean
    foreach ($path in @($desktop10,$old,$headless4,$legacy6,$legacy)) {
        if (Test-Path $path) { throw "old build not cleared: $path" }
    }
    foreach ($path in @($current,$pinned,$extra,$invalid,$recent,$newest)) {
        if (-not (Test-Path "$path/asterhand.exe") -or -not (Test-Path "$path/application.sha256")) {
            throw "removed protected build $path"
        }
    }
} finally { $open.Dispose() }
`)
}
