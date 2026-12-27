//go:build windows

package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	wsexec "github.com/jackgan90/Asterhand/internal/workspace/exec"
)

type interceptSpawnBackend struct {
	inner   sandbox.Backend
	onStart func(spec sandbox.SpawnSpec)
	specs   []sandbox.SpawnSpec
}

func (b *interceptSpawnBackend) Supported() bool              { return b.inner.Supported() }
func (b *interceptSpawnBackend) Prepare(ws, tmp string) error { return b.inner.Prepare(ws, tmp) }
func (b *interceptSpawnBackend) CleanupTemp(tmp string) error {
	return b.inner.CleanupTemp(tmp)
}
func (b *interceptSpawnBackend) Start(ctx context.Context, spec sandbox.SpawnSpec) (sandbox.SessionProcess, error) {
	b.specs = append(b.specs, spec)
	if b.onStart != nil {
		b.onStart(spec)
	}
	return b.inner.Start(ctx, spec)
}

func TestExecEscalationReauditMultilineAndSubexprNotAutoAllowed(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	spy := &interceptSpawnBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(spy)

	toolDir := t.TempDir()
	toolPath := filepath.Join(toolDir, "mytool.cmd")
	if err := os.WriteFile(toolPath, []byte("@echo off\r\necho from-mytool:%1:%2\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var persisted []config.TrustRule
	s.SetTrustCallbacks(func(rules []config.TrustRule) error {
		persisted = append(persisted, rules...)
		return nil
	}, nil)

	res0 := runApprovedFlow(t, s, scope, "c-re-base", "allow_always", ExecStartRequest{
		CallID: "c-re-base", Command: "mytool ok", Escalated: true, EscalationReason: "Run harmless test tool",
	})
	if res0.Status != "completed" || len(persisted) != 1 {
		t.Fatalf("expected baseline rule allow_always, res=%+v persisted=%+v", res0, persisted)
	}
	s.ConfigureTrust(config.ExecutionModeStandard, "rev-reaudit-cmd", persisted)

	compoundInputs := []string{
		"mytool ok\nWrite-Output injected",
		"mytool ok\r\nWrite-Output injected",
		"mytool (Write-Output injected)",
		`mytool "$env:PATH"`,
		`mytool "a\" ; Write-Output injected #"`,
	}
	for i, cmd := range compoundInputs {
		cid := "c-re-cmp-" + string(rune('a'+i))
		testBeginTurnCall(t, s, scope, cid, "b-"+cid, 0, "exec_command", nil, "cmp", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: cid, Command: cmd, Escalated: true, EscalationReason: "Bypass probe",
		})
		if err != nil || res.Status != "approval_required" {
			t.Fatalf("case %d (%q): expected approval_required, got res=%+v err=%v", i, cmd, res, err)
		}
		_ = s.CancelCall(cid, "cancelled")
		_, _ = s.End(cid, "cancelled", "cancelled")
	}

	// Single benign direct invocation auto-approves and passes canonical DirectExe + DirectArgs.
	testBeginTurnCall(t, s, scope, "c-re-direct", "b-re-direct", 0, "exec_command", nil, "direct", 0)
	resDirect, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-direct", Command: `mytool --flag "hello world"`, Escalated: true,
	})
	_, _ = s.End("c-re-direct", "completed", "")
	if err != nil || resDirect.Status != "completed" || !strings.Contains(resDirect.Output, "from-mytool") {
		t.Fatalf("expected direct auto-approved execution, got res=%+v err=%v", resDirect, err)
	}
	last := spy.specs[len(spy.specs)-1]
	wantExe, _ := sandbox.CanonicalExistingPath(toolPath)
	if !wsexec.PathsEqualOS(last.DirectExe, wantExe) || !reflect.DeepEqual(last.DirectArgs, []string{"--flag", "hello world"}) {
		t.Fatalf("expected bound DirectExe=%q DirectArgs=[--flag hello world], got DirectExe=%q DirectArgs=%q",
			wantExe, last.DirectExe, last.DirectArgs)
	}
}

func TestExecEscalationReauditLargeDataFilesNotTreatedAsScripts(t *testing.T) {
	s, _, ws, scope := openEscalationTestService(t)
	extDir := t.TempDir()
	overLimit := int64(MaxVerifiableScriptBytes + 1)

	makeSparseFile := func(name string, size int64) string {
		p := filepath.Join(ws, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bigCSV := makeSparseFile("huge.csv", overLimit)
	bigZIP := makeSparseFile("archive.zip", overLimit)
	bigPS1 := makeSparseFile("huge.ps1", overLimit)

	// Pure data arguments >16 MiB must enter approval normally instead of failing with script_unverifiable.
	testBeginTurnCall(t, s, scope, "c-re-csv", "b-re-csv", 0, "exec_command", nil, "csv", 0)
	resData, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-csv", Command: `Get-Item "` + bigCSV + `" ; Get-Item "` + bigZIP + `"`,
		Escalated: true, EscalationReason: "Process large dataset", ExternalPaths: []string{extDir},
	})
	_ = s.CancelCall("c-re-csv", "cancelled")
	_, _ = s.End("c-re-csv", "cancelled", "cancelled")
	if err != nil || resData.Status != "approval_required" {
		t.Fatalf("expected large CSV/ZIP data args to pass preflight, got res=%+v err=%v", resData, err)
	}

	// Real >16 MiB script targets AND data files passed to an interpreter still reject with script_unverifiable.
	for i, cmd := range []string{
		`powershell -File "` + bigPS1 + `"`,
		`python "` + bigCSV + `"`,
	} {
		cid := "c-re-code-" + string(rune('a'+i))
		testBeginTurnCall(t, s, scope, cid, "b-"+cid, 0, "exec_command", nil, "code", 0)
		_, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: cid, Command: cmd, Escalated: true, EscalationReason: "Run oversized code", ExternalPaths: []string{extDir},
		})
		_, _ = s.End(cid, "failed", Code(err))
		if Code(err) != "script_unverifiable" {
			t.Fatalf("case %d (%q): expected script_unverifiable, got %v", i, cmd, err)
		}
	}
}

func TestExecEscalationReauditNearMaxMultilinePreflightLatency(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	extDir := t.TempDir()

	var b strings.Builder
	for i := 0; ; i++ {
		line := fmt.Sprintf("# benign multiline %04d throughput probe C:\\Temp\\ok\\data 'single_%04d'\n", i, i)
		if b.Len()+len(line)+32 >= MaxExecCommandBytes {
			break
		}
		b.WriteString(line)
	}
	b.WriteString(`Write-Output "fast-ok"`)
	bigCmd := b.String()

	startT1 := time.Now()
	testBeginTurnCall(t, s, scope, "c-re-perf-t1", "b-re-perf-t1", 0, "exec_command", nil, "perf1", 0)
	resT1, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-perf-t1", Command: bigCmd,
	})
	elapsedT1 := time.Since(startT1)
	_, _ = s.End("c-re-perf-t1", "completed", "")
	if err != nil || resT1.Status != "completed" || !strings.Contains(resT1.Output, "fast-ok") {
		t.Fatalf("Tier 1 near-max multiline run failed: res=%+v err=%v", resT1, err)
	}
	if elapsedT1 > 3*time.Second {
		t.Fatalf("Tier 1 near-max multiline execution unexpectedly slow: %v", elapsedT1)
	}

	startPreflight := time.Now()
	testBeginTurnCall(t, s, scope, "c-re-perf-t2", "b-re-perf-t2", 0, "exec_command", nil, "perf2", 0)
	resT2, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-re-perf-t2", Command: bigCmd, Escalated: true, EscalationReason: "Multiline latency check", ExternalPaths: []string{extDir},
	})
	elapsedPreflight := time.Since(startPreflight)
	_ = s.CancelCall("c-re-perf-t2", "cancelled")
	_, _ = s.End("c-re-perf-t2", "cancelled", "cancelled")
	if err != nil || resT2.Status != "approval_required" {
		t.Fatalf("Tier 2 near-max multiline StartExec failed: res=%+v err=%v", resT2, err)
	}
	if elapsedPreflight > 500*time.Millisecond {
		t.Fatalf("Tier 2 near-max multiline preflight took too long: %v (bytes=%d)", elapsedPreflight, len(bigCmd))
	}
	t.Logf("near-max multiline (%d bytes): Tier1=%v Tier2-preflight=%v", len(bigCmd), elapsedT1, elapsedPreflight)
}

func TestExecEscalationRound2PowerShellNamedAndSwitchParams(t *testing.T) {
	s, _, ws, scope := openEscalationTestService(t)
	spy := &interceptSpawnBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(spy)

	scriptPath := filepath.Join(ws, "greeting.ps1")
	scriptBody := "param([Parameter(Mandatory=$true)][string]$Name, [switch]$Loud, [switch]$Keep = $true)\r\n" +
		"Write-Output (\"$Name|$($Loud.IsPresent)|$($Keep.IsPresent)\")\r\n"
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cid  string
		cmd  string
		want string
	}{
		{"c-r2-ps1-a", `./greeting.ps1 -Name Audit`, "Audit|False|True"},
		{"c-r2-ps1-b", `./greeting.ps1 -Name "Hello Audit" -Loud -Keep:$false`, "Hello Audit|True|False"},
		{"c-r2-ps1-c", `./greeting.ps1 -Name:"Colon Audit" -Loud:$true`, "Colon Audit|True|True"},
	}
	for _, tc := range cases {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "ps1", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: tc.cid, Command: tc.cmd,
		})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" || !strings.Contains(res.Output, tc.want) {
			t.Fatalf("%s (%q) failed: res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		last := spy.specs[len(spy.specs)-1]
		if last.DirectExe == "" {
			t.Fatalf("%s (%q) expected DirectExe binding, got empty", tc.cid, tc.cmd)
		}
	}
}

func TestExecEscalationRound3PowerShellLocalizedAndTypedParams(t *testing.T) {
	s, _, ws, scope := openEscalationTestService(t)
	spy := &interceptSpawnBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(spy)

	locPath := filepath.Join(ws, "localized.ps1")
	locBody := "param([Parameter(Mandatory=$true)][string]$名称)\r\nWrite-Output (\"Name:$名称\")\r\n"
	typedPath := filepath.Join(ws, "typed.ps1")
	typedBody := "param([Parameter(Position=0)][object]$Pos, [object]$Value, [switch]$Keep = $true)\r\n" +
		"Write-Output (\"$($Pos.GetType().Name)|$Pos|$($Value.GetType().Name)|$Value|$($Keep.IsPresent)\")\r\n"
	if err := os.WriteFile(locPath, []byte(locBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(typedPath, []byte(typedBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cid        string
		cmd        string
		want       string
		wantDirect bool
	}{
		{"c-r3-loc", `./localized.ps1 -名称 Audit`, "Name:Audit", true},
		{"c-r3-loc-colon", `./localized.ps1 -名称:"Colon 中文"`, "Name:Colon 中文", true},
		{"c-r3-typed", `./typed.ps1 42 -Value:'$false' -Keep:$false`, "Int32|42|String|$false|False", true},
		{"c-r3-bool-pos", `./typed.ps1 $true -Value:'$false'`, "Boolean|True|String|$false|True", true},
		{"c-r3-expr-t1", `./typed.ps1 (40 + 2) -Value:'ok'`, "Int32|42|String|ok|True", false},
	}
	for _, tc := range cases {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "ps1", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: tc.cid, Command: tc.cmd})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" || !strings.Contains(res.Output, tc.want) {
			t.Fatalf("%s (%q) failed: res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		last := spy.specs[len(spy.specs)-1]
		if tc.wantDirect && last.DirectExe == "" {
			t.Fatalf("%s (%q) expected DirectExe binding, got empty", tc.cid, tc.cmd)
		}
		if !tc.wantDirect && last.DirectExe != "" {
			t.Fatalf("%s (%q) expected native fallback DirectExe=\"\", got %q", tc.cid, tc.cmd, last.DirectExe)
		}
	}
	verifyRound3Tier2CommandBoundary(t, s, scope)
}

func verifyRound3Tier2CommandBoundary(t *testing.T, s *Service, scope Scope) {
	t.Helper()
	toolDir := t.TempDir()
	toolPath := filepath.Join(toolDir, "r3tool.cmd")
	if err := os.WriteFile(toolPath, []byte("@echo off\r\necho r3-tool-%*\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var persisted []config.TrustRule
	s.SetTrustCallbacks(func(rules []config.TrustRule) error {
		persisted = append(persisted, rules...)
		return nil
	}, nil)
	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if res := runApprovedFlow(t, s, scope, "c-r3-allow", "allow_always", ExecStartRequest{
		CallID: "c-r3-allow", Command: "r3tool", Escalated: true, EscalationReason: "Approve test tool",
	}); res.Status != "completed" {
		t.Fatalf("approve r3tool failed: %+v", res)
	}
	s.ConfigureTrust(config.ExecutionModeStandard, "rev-r3-cmd", persisted)

	testBeginTurnCall(t, s, scope, "c-r3-auto", "b-r3-auto", 0, "exec_command", nil, "auto", 0)
	autoRes, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r3-auto", Command: "r3tool ping", Escalated: true, EscalationReason: "Direct arg auto",
	})
	_, _ = s.End("c-r3-auto", "completed", "")
	if err != nil || autoRes.Status != "completed" || !strings.Contains(autoRes.Output, "r3-tool-ping") {
		t.Fatalf("expected approved direct call auto-allowed, got res=%+v err=%v", autoRes, err)
	}

	for _, tc := range []struct{ cid, cmd string }{
		{"c-r3-expr-t2", "r3tool (40 + 2)"},
		{"c-r3-bracket", "r3tool [int]42"},
		{"c-r3-emdash", "r3tool \u2014Name Audit"},
	} {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "ask", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: tc.cid, Command: tc.cmd, Escalated: true, EscalationReason: "Non-direct falls back to approval",
		})
		if err != nil || res.Status != "approval_required" {
			t.Fatalf("%s (%q) expected approval_required, got res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		_ = s.CancelCall(tc.cid, "cancelled")
		_, _ = s.End(tc.cid, "cancelled", "cancelled")
	}
}

func TestExecEscalationRound4QuotedLiteralAndCurlyApostrophePath(t *testing.T) {
	s, _, ws, scope := openEscalationTestService(t)
	spy := &interceptSpawnBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(spy)

	markerPath := filepath.Join(ws, "literal-executed.txt")
	scriptPath := filepath.Join(ws, "literal.ps1")
	scriptBody := "param([string]$Name = 'default')\r\n" +
		"Set-Content -LiteralPath '" + strings.ReplaceAll(markerPath, "'", "''") + "' -Value $Name -NoNewline\r\n" +
		"Write-Output (\"fixture-script-executed:$Name\")\r\n"
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Standalone quoted strings & expression literals in PowerShell evaluate as values, not commands.
	exprCases := []struct {
		cid, cmd, want string
	}{
		{"c-r4-sq", `'./literal.ps1'`, `./literal.ps1`},
		{"c-r4-dq", `"./literal.ps1"`, `./literal.ps1`},
		{"c-r4-num", `42`, `42`},
		{"c-r4-bool", `$true`, `True`},
	}
	for _, tc := range exprCases {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "expr", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: tc.cid, Command: tc.cmd})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" || !strings.Contains(res.Output, tc.want) || strings.Contains(res.Output, "fixture-script-executed") {
			t.Fatalf("%s (%q) expected pure literal %q without execution, got res=%+v err=%v", tc.cid, tc.cmd, tc.want, res, err)
		}
		if spy.specs[len(spy.specs)-1].DirectExe != "" {
			t.Fatalf("%s (%q) must not set DirectExe on expression head, got %q", tc.cid, tc.cmd, spy.specs[len(spy.specs)-1].DirectExe)
		}
		if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
			t.Fatalf("%s (%q) must not execute script marker", tc.cid, tc.cmd)
		}
	}

	// Unquoted command heads and explicit `&` invocations DO bind DirectExe and execute.
	execCases := []struct {
		cid, cmd, want string
	}{
		{"c-r4-unquoted", `./literal.ps1`, "fixture-script-executed:default"},
		{"c-r4-call-sq", `& './literal.ps1'`, "fixture-script-executed:default"},
		{"c-r4-call-arg", `& './literal.ps1' -Name Audit`, "fixture-script-executed:Audit"},
	}
	for _, tc := range execCases {
		_ = os.Remove(markerPath)
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "call", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{CallID: tc.cid, Command: tc.cmd})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" || !strings.Contains(res.Output, tc.want) {
			t.Fatalf("%s (%q) failed: res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		if spy.specs[len(spy.specs)-1].DirectExe == "" {
			t.Fatalf("%s (%q) expected DirectExe binding, got empty", tc.cid, tc.cmd)
		}
	}
	verifyRound4CurlyApostrophePATH(t, s, scope, spy)
}

func verifyRound4CurlyApostrophePATH(t *testing.T, s *Service, scope Scope, spy *interceptSpawnBackend) {
	t.Helper()
	oneilDir := filepath.Join(t.TempDir(), "O\u2019Neil")
	if err := os.MkdirAll(oneilDir, 0o700); err != nil {
		t.Fatal(err)
	}
	toolPath := filepath.Join(oneilDir, "r4tool.cmd")
	if err := os.WriteFile(toolPath, []byte("@echo off\r\necho from-oneil-%*\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", oneilDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	canonicalTool, err := filepath.EvalSymlinks(toolPath)
	if err != nil {
		t.Fatal(err)
	}

	var persisted []config.TrustRule
	s.SetTrustCallbacks(func(rules []config.TrustRule) error {
		persisted = append(persisted, rules...)
		return nil
	}, nil)

	if res := runApprovedFlow(t, s, scope, "c-r4-allow", "allow_always", ExecStartRequest{
		CallID: "c-r4-allow", Command: "r4tool allow", Escalated: true, EscalationReason: "Approve O'Neil tool",
	}); res.Status != "completed" || !strings.Contains(res.Output, "from-oneil-allow") {
		t.Fatalf("expected O\u2019Neil tool initial run to succeed, got %+v", res)
	}
	s.ConfigureTrust(config.ExecutionModeStandard, "rev-r4-oneil", persisted)

	for _, tc := range []struct{ cid, cmd string }{
		{"c-r4-oneil-plain", "r4tool ping"},
		{"c-r4-oneil-call", "& 'r4tool' ping"},
	} {
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "auto", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: tc.cid, Command: tc.cmd, Escalated: true, EscalationReason: "Auto-allow bound tool",
		})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" || !strings.Contains(res.Output, "from-oneil-ping") {
			t.Fatalf("%s (%q) expected bound auto-allowed execution, got res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		if !wsexec.PathsEqualOS(spy.specs[len(spy.specs)-1].DirectExe, canonicalTool) {
			t.Fatalf("%s DirectExe mismatch: got %q want %q", tc.cid, spy.specs[len(spy.specs)-1].DirectExe, canonicalTool)
		}
	}

	testBeginTurnCall(t, s, scope, "c-r4-quoted-ask", "b-r4-quoted-ask", 0, "exec_command", nil, "ask", 0)
	askRes, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-r4-quoted-ask", Command: `"r4tool"`, Escalated: true, EscalationReason: "Quoted head without &",
	})
	if err != nil || askRes.Status != "approval_required" {
		t.Fatalf("quoted head without & must exit command auto-allow, got res=%+v err=%v", askRes, err)
	}
	_ = s.CancelCall("c-r4-quoted-ask", "cancelled")
	_, _ = s.End("c-r4-quoted-ask", "cancelled", "cancelled")
}

func TestExecFileURICaseSensitivityKeepsTier1Baseline(t *testing.T) {
	s, _, _, scope := openEscalationTestService(t)
	spy := &interceptSpawnBackend{inner: s.exec.Backend()}
	s.exec.SetBackend(spy)

	extAllow := t.TempDir()
	extDeny := t.TempDir()
	s.ConfigureTrust(config.ExecutionModeStandard, "rev-file-uri-case", []config.TrustRule{
		{ID: "rule-allow-ext", Kind: "folder", Action: "allow", Pattern: extAllow, Label: extAllow},
		{ID: "rule-deny-ext", Kind: "folder", Action: "deny", Pattern: extDeny, Label: extDeny},
	})

	allowSlash := filepath.ToSlash(filepath.Join(extAllow, "note.txt"))
	denySlash := filepath.ToSlash(filepath.Join(extDeny, "secret.txt"))

	// Uppercase FILE:/// and mixed-case File:/// must remain Tier 1 restricted
	// execution (neither auto-escalating to Tier 2 nor triggering policy_denied).
	tier1Cases := []struct {
		cid string
		cmd string
	}{
		{"c-uri-allow-upper", "Write-Output 'FILE:///" + allowSlash + "'"},
		{"c-uri-allow-mixed", "Write-Output 'File:///" + allowSlash + "'"},
		{"c-uri-deny-upper", "Write-Output 'FILE:///" + denySlash + "'"},
		{"c-uri-deny-mixed", "Write-Output 'File:///" + denySlash + "'"},
	}
	for _, tc := range tier1Cases {
		before := len(spy.specs)
		testBeginTurnCall(t, s, scope, tc.cid, "b-"+tc.cid, 0, "exec_command", nil, "uri-tier1", 0)
		res, err := s.StartExec(context.Background(), ExecStartRequest{
			CallID: tc.cid, Command: tc.cmd,
		})
		_, _ = s.End(tc.cid, "completed", "")
		if err != nil || res.Status != "completed" {
			t.Fatalf("%s (%q): expected Tier 1 completed, got res=%+v err=%v", tc.cid, tc.cmd, res, err)
		}
		if len(spy.specs) != before+1 || spy.specs[len(spy.specs)-1].Escalated {
			t.Fatalf("%s (%q): expected Tier 1 (Escalated=false), got specs=%+v", tc.cid, tc.cmd, spy.specs[before:])
		}
	}

	// Lowercase file:/// still matches allow rule (auto-escalates to Tier 2).
	beforeAllow := len(spy.specs)
	testBeginTurnCall(t, s, scope, "c-uri-allow-lower", "b-uri-allow-lower", 0, "exec_command", nil, "uri-allow", 0)
	resAllow, err := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-uri-allow-lower", Command: "Write-Output 'file:///" + allowSlash + "'",
	})
	_, _ = s.End("c-uri-allow-lower", "completed", "")
	if err != nil || resAllow.Status != "completed" {
		t.Fatalf("lowercase allow file:/// failed: res=%+v err=%v", resAllow, err)
	}
	if len(spy.specs) != beforeAllow+1 || !spy.specs[len(spy.specs)-1].Escalated {
		t.Fatalf("expected lowercase file:/// against allow rule to run Escalated=true, got %+v", spy.specs[beforeAllow:])
	}

	// Lowercase file:/// still matches deny rule (policy_denied, without spawning).
	beforeDeny := len(spy.specs)
	testBeginTurnCall(t, s, scope, "c-uri-deny-lower", "b-uri-deny-lower", 0, "exec_command", nil, "uri-deny", 0)
	resDeny, errDeny := s.StartExec(context.Background(), ExecStartRequest{
		CallID: "c-uri-deny-lower", Command: "Write-Output 'file:///" + denySlash + "'",
	})
	_, _ = s.End("c-uri-deny-lower", "completed", "")
	if errDeny != nil || resDeny.Status != "policy_denied" || !resDeny.EscalationDenied {
		t.Fatalf("expected lowercase file:/// against deny rule to return policy_denied, got res=%+v err=%v", resDeny, errDeny)
	}
	if len(spy.specs) != beforeDeny {
		t.Fatalf("expected policy_denied not to spawn backend, got %d extra specs", len(spy.specs)-beforeDeny)
	}
}
