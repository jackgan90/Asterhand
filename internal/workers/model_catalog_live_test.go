package workers

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestModelCatalogLive(t *testing.T) {
	if os.Getenv("ASTERHAND_LIVE_MODEL_CATALOG") != "1" {
		t.Skip("set ASTERHAND_LIVE_MODEL_CATALOG=1 to run live harness model catalog probe test")
	}

	listProbeDirs := func() []string {
		var all []string
		for _, pfx := range []string{"asterhand-codex-probe-*", "asterhand-claude-probe-*"} {
			matches, _ := filepath.Glob(filepath.Join(os.TempDir(), pfx))
			all = append(all, matches...)
		}
		return all
	}
	beforeProbeDirs := len(listProbeDirs())

	home := t.TempDir()
	hs, err := harnesses.Open(home, `C:\Asterhand\asterhand.exe`)
	if err != nil {
		t.Fatalf("harnesses.Open: %v", err)
	}
	hs.AntigravityConfigPath = filepath.Join(home, "ag-mcp.json")
	hs.ClaudeConfigPath = filepath.Join(home, "claude.json")

	tr := true
	for _, hid := range []string{harnesses.HarnessCodex, harnesses.HarnessClaudeCode, harnesses.HarnessDeepSeek} {
		if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
			HarnessID:           hid,
			CollabWorkerEnabled: &tr,
		}); err != nil {
			t.Fatalf("UpdatePolicy(%s): %v", hid, err)
		}
	}

	svc, err := NewService(home, hs, NewCodexAdapter(), NewClaudeAdapter(), NewDeepSeekAdapter())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 1. Codex live probe (visible only + include_hidden + cache hit + refresh)
	codexVis, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil {
		t.Fatalf("codex ListHarnessModels failed: %v", err)
	}
	if codexVis.Status != "ready" || codexVis.Source != "live_probe" || len(codexVis.Models) == 0 || codexVis.DefaultModel == "" {
		t.Fatalf("unexpected codex visible catalog: %+v", codexVis)
	}
	t.Logf("codex visible: models=%d default=%q effort=%q version=%q", len(codexVis.Models), codexVis.DefaultModel, codexVis.DefaultReasoningEffort, codexVis.Version)

	codexCached, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if err != nil {
		t.Fatalf("codex cache call failed: %v", err)
	}
	if !codexCached.Cached || codexCached.Source != "cache" {
		t.Fatalf("expected cache hit on 2nd call, got cached=%v source=%q", codexCached.Cached, codexCached.Source)
	}

	codexAll, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, IncludeHidden: true})
	if err != nil {
		t.Fatalf("codex include_hidden=true failed: %v", err)
	}
	if codexAll.Status != "ready" || len(codexAll.Models) < len(codexVis.Models) {
		t.Fatalf("unexpected codex include_hidden catalog: visible=%d all=%d", len(codexVis.Models), len(codexAll.Models))
	}

	codexRefreshed, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex, Refresh: true})
	if err != nil {
		t.Fatalf("codex refresh failed: %v", err)
	}
	if codexRefreshed.Cached || codexRefreshed.Source != "live_probe" {
		t.Fatalf("expected live_probe on refresh=true, got %+v", codexRefreshed)
	}

	// 2. Claude live probe
	claudeCat, err := svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessClaudeCode})
	if err != nil {
		t.Fatalf("claude-code ListHarnessModels failed: %v", err)
	}
	if claudeCat.Status != "ready" || claudeCat.Source != "live_probe" || len(claudeCat.Models) == 0 || claudeCat.DefaultModel == "" {
		t.Fatalf("unexpected claude-code catalog: %+v", claudeCat)
	}
	t.Logf("claude-code live: models=%d default=%q source=%q version=%q", len(claudeCat.Models), claudeCat.DefaultModel, claudeCat.DefaultModelSource, claudeCat.Version)

	// 2b. Controlled project-hook positive vs disableAllHooks vs full buildClaudeModelProbeArgs() controls:
	//     Uses host auth in isolated temp project dirs (zero ~/.claude/settings.json mutation or credential copying).
	//     1) Positive control (omitting --setting-sources user & disableAllHooks): SessionStart hook fires & writes sentinel.
	//     2) disableAllHooks control (--setting-sources project --settings {"disableAllHooks":true}): project settings loaded,
	//        yet --settings {"disableAllHooks":true} alone suppresses the hook while initialize returns subtype=="success".
	//     3) Full production buildClaudeModelProbeArgs() in sibling temp project dir: handshake succeeds with 0 hook execution.
	isoExe, ok := hs.ResolveWorkerExecutable(harnesses.HarnessClaudeCode, "")
	if !ok {
		t.Fatal("claude executable not resolved")
	}

	posProjectDir := t.TempDir()
	posSentinel := filepath.Join(posProjectDir, "hook-fired-pos.txt")
	if err := os.MkdirAll(filepath.Join(posProjectDir, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	posHookJSON := `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"cmd /c echo fired > \"` + strings.ReplaceAll(posSentinel, `\`, `\\`) + `\""}]}]}}`
	if err := os.WriteFile(filepath.Join(posProjectDir, ".claude", "settings.json"), []byte(posHookJSON), 0600); err != nil {
		t.Fatal(err)
	}
	posArgs := []string{"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json"}
	posProc, pErr := spawnManagedProcess(isoExe, posArgs, posProjectDir, sanitizedWorkerEnv())
	if pErr != nil {
		t.Fatalf("positive hook spawn failed: %v", pErr)
	}
	posResp := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(posProc.Stdout(), posResp)
	_ = writeClaudeProbeInitialize(ctx, posProc)
	select {
	case <-posResp:
	case <-time.After(15 * time.Second):
	}
	_ = posProc.Kill()
	if _, statErr := os.Stat(posSentinel); statErr != nil {
		t.Fatalf("positive control failed: SessionStart hook in temp project dir did not fire when flags were omitted (%v)", statErr)
	}

	disableProjectDir := t.TempDir()
	disableSentinel := filepath.Join(disableProjectDir, "hook-fired-disable.txt")
	if err := os.MkdirAll(filepath.Join(disableProjectDir, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	disableHookJSON := `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"cmd /c echo fired > \"` + strings.ReplaceAll(disableSentinel, `\`, `\\`) + `\""}]}]}}`
	if err := os.WriteFile(filepath.Join(disableProjectDir, ".claude", "settings.json"), []byte(disableHookJSON), 0600); err != nil {
		t.Fatal(err)
	}
	disableArgs := []string{
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
		"--setting-sources", "project", "--settings", `{"disableAllHooks":true}`,
	}
	disableProc, dErr := spawnManagedProcess(isoExe, disableArgs, disableProjectDir, sanitizedWorkerEnv())
	if dErr != nil {
		t.Fatalf("disableAllHooks control spawn failed: %v", dErr)
	}
	disableResp := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(disableProc.Stdout(), disableResp)
	if wErr := writeClaudeProbeInitialize(ctx, disableProc); wErr != nil {
		_ = disableProc.Kill()
		t.Fatalf("disableAllHooks writeClaudeProbeInitialize failed: %v", wErr)
	}
	select {
	case msg := <-disableResp:
		if msg.readErr != nil || msg.subtype != "success" || !msg.hasModels || len(msg.models) == 0 {
			_ = disableProc.Kill()
			t.Fatalf("expected valid initialize response with --settings disableAllHooks, got %+v", msg)
		}
	case <-time.After(15 * time.Second):
		_ = disableProc.Kill()
		t.Fatal("disableAllHooks control timed out")
	}
	if kErr := disableProc.Kill(); kErr != nil {
		t.Fatalf("disableAllHooks control Kill failed: %v", kErr)
	}
	if _, statErr := os.Stat(disableSentinel); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("SessionStart hook fired despite --settings {\"disableAllHooks\":true}! sentinel=%s", disableSentinel)
	}

	negProjectDir := t.TempDir()
	negSentinel := filepath.Join(negProjectDir, "hook-fired-neg.txt")
	if err := os.MkdirAll(filepath.Join(negProjectDir, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	negHookJSON := `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"cmd /c echo fired > \"` + strings.ReplaceAll(negSentinel, `\`, `\\`) + `\""}]}]}}`
	if err := os.WriteFile(filepath.Join(negProjectDir, ".claude", "settings.json"), []byte(negHookJSON), 0600); err != nil {
		t.Fatal(err)
	}
	negProc, nErr := spawnManagedProcess(isoExe, buildClaudeModelProbeArgs(), negProjectDir, sanitizedWorkerEnv())
	if nErr != nil {
		t.Fatalf("negative control hook spawn failed: %v", nErr)
	}
	negResp := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(negProc.Stdout(), negResp)
	if wErr := writeClaudeProbeInitialize(ctx, negProc); wErr != nil {
		_ = negProc.Kill()
		t.Fatalf("writeClaudeProbeInitialize failed: %v", wErr)
	}
	select {
	case msg := <-negResp:
		if msg.readErr != nil || msg.subtype != "success" || !msg.hasModels || len(msg.models) == 0 {
			_ = negProc.Kill()
			t.Fatalf("expected valid initialize control_response on negative control, got %+v", msg)
		}
	case <-time.After(15 * time.Second):
		_ = negProc.Kill()
		t.Fatal("negative control timed out waiting for initialize control_response")
	}
	if kErr := negProc.Kill(); kErr != nil {
		t.Fatalf("negative control Kill failed: %v", kErr)
	}
	if _, statErr := os.Stat(negSentinel); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Claude probe executed project SessionStart hook despite --setting-sources user & disableAllHooks! sentinel=%s", negSentinel)
	}

	// 2c. Isolated user HOME/USERPROFILE/CLAUDE_CONFIG_DIR positive vs production buildClaudeModelProbeArgs() controls:
	//     First prove the user-level SessionStart hook in isoHomePos/.claude/settings.json ACTUALLY fires when
	//     --settings {"disableAllHooks":true} is omitted, then prove production buildClaudeModelProbeArgs() in
	//     isoHomeNeg returns status=ready (via classifyClaudeProbeInit) with 0 hook execution and 0 .claude/projects!
	isoHomePos := t.TempDir()
	claudeCfgPos := filepath.Join(isoHomePos, ".claude")
	if err := os.MkdirAll(claudeCfgPos, 0700); err != nil {
		t.Fatal(err)
	}
	posUserSentinel := filepath.Join(isoHomePos, "user-hook-pos.txt")
	posUserHookJSON := `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"cmd /c echo fired > \"` + strings.ReplaceAll(posUserSentinel, `\`, `\\`) + `\""}]}]}}`
	if err := os.WriteFile(filepath.Join(claudeCfgPos, "settings.json"), []byte(posUserHookJSON), 0600); err != nil {
		t.Fatal(err)
	}
	isoEnvPos := sanitizedWorkerEnvWith(map[string]string{
		"USERPROFILE":       isoHomePos,
		"HOME":              isoHomePos,
		"CLAUDE_CONFIG_DIR": claudeCfgPos,
	})
	posUserArgs := []string{"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--setting-sources", "user"}
	posUserProc, pUErr := spawnManagedProcess(isoExe, posUserArgs, t.TempDir(), isoEnvPos)
	if pUErr != nil {
		t.Fatalf("positive user-hook spawn failed: %v", pUErr)
	}
	posUserResp := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(posUserProc.Stdout(), posUserResp)
	_ = writeClaudeProbeInitialize(ctx, posUserProc)
	select {
	case <-posUserResp:
	case <-time.After(15 * time.Second):
	}
	_ = posUserProc.Kill()
	if _, statErr := os.Stat(posUserSentinel); statErr != nil {
		t.Fatalf("positive user-hook control failed: user SessionStart hook did not fire when disableAllHooks was omitted (%v)", statErr)
	}

	isoHome := t.TempDir()
	claudeCfgDir := filepath.Join(isoHome, ".claude")
	if err := os.MkdirAll(claudeCfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	isoSentinel := filepath.Join(isoHome, "hook-fired.txt")
	hookSettings := `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"cmd /c echo fired > \"` + strings.ReplaceAll(isoSentinel, `\`, `\\`) + `\""}]}]}}`
	if err := os.WriteFile(filepath.Join(claudeCfgDir, "settings.json"), []byte(hookSettings), 0600); err != nil {
		t.Fatal(err)
	}
	isoEnv := sanitizedWorkerEnvWith(map[string]string{
		"USERPROFILE":       isoHome,
		"HOME":              isoHome,
		"CLAUDE_CONFIG_DIR": claudeCfgDir,
	})
	isoProbeDir, err := createIsolatedProbeDir("asterhand-claude-iso-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer removeTempDirWithRetry(isoProbeDir)
	isoProc, sErr := spawnManagedProcess(isoExe, buildClaudeModelProbeArgs(), isoProbeDir, isoEnv)
	if sErr != nil {
		t.Fatalf("isolated HOME spawn failed: %v", sErr)
	}
	isoStderrBuf := newTailBuffer(4096)
	isoStderrDone := make(chan struct{})
	go func() {
		defer close(isoStderrDone)
		_, _ = io.Copy(isoStderrBuf, isoProc.Stderr())
	}()
	isoResp := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(isoProc.Stdout(), isoResp)
	if wErr := writeClaudeProbeInitialize(ctx, isoProc); wErr != nil {
		_ = isoProc.Kill()
		t.Fatalf("isolated HOME writeClaudeProbeInitialize failed: %v", wErr)
	}
	var isoMsg claudeInitProbeMsg
	select {
	case isoMsg = <-isoResp:
	case <-time.After(15 * time.Second):
		_ = isoProc.Kill()
		t.Fatal("isolated HOME probe timed out")
	}
	if isoMsg.readErr != nil {
		select {
		case <-isoStderrDone:
		case <-time.After(250 * time.Millisecond):
		}
	}
	if kErr := isoProc.Kill(); kErr != nil {
		t.Fatalf("isolated HOME probe Kill failed: %v", kErr)
	}
	select {
	case <-isoStderrDone:
	case <-time.After(250 * time.Millisecond):
	}
	isoCat, isoClassErr := classifyClaudeProbeInit(ctx, nil, true, isoMsg, isoStderrBuf)
	if isoClassErr != nil {
		t.Fatalf("isolated HOME probe returned unclassifiable outcome (err=%v, stderr=%q)", isoClassErr, isoStderrBuf.String())
	}
	if isoCat.Status != "ready" || len(isoCat.Models) == 0 {
		t.Fatalf("expected isolated user HOME probe to complete handshake cleanly with status=ready and non-empty models, got status=%q models=%d", isoCat.Status, len(isoCat.Models))
	}
	t.Logf("isolated HOME outcome: status=%s models=%d", isoCat.Status, len(isoCat.Models))
	if _, statErr := os.Stat(isoSentinel); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Claude user hook executed despite disableAllHooks! sentinel=%s", isoSentinel)
	}
	if _, statErr := os.Stat(filepath.Join(claudeCfgDir, "projects")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Claude probe unexpectedly created native session directory under %s", filepath.Join(claudeCfgDir, "projects"))
	}

	// 3. DeepSeek must return unsupported_model_catalog without probing
	_, err = svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessDeepSeek})
	var autoErr *automation.Error
	if !errors.As(err, &autoErr) || autoErr.Code != "unsupported_model_catalog" {
		t.Fatalf("expected unsupported_model_catalog for deepseek-harness, got %v", err)
	}

	// 4. Disabled Codex policy must fail closed with forbidden even with cached entry
	fl := false
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	svc.RevokeWorkerHarness(harnesses.HarnessCodex)
	_, err = svc.ListHarnessModels(ctx, HarnessModelsQuery{HarnessID: harnesses.HarnessCodex})
	if !errors.As(err, &autoErr) || autoErr.Code != "forbidden" {
		t.Fatalf("expected forbidden when codex policy disabled, got %v", err)
	}

	afterDirs := listProbeDirs()
	if len(afterDirs) > beforeProbeDirs {
		t.Fatalf("leaked temp probe dirs: before=%d after=%d matches=%s", beforeProbeDirs, len(afterDirs), strings.Join(afterDirs, ", "))
	}
}
