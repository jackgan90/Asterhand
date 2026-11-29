package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (a *ClaudeAdapter) ProbeModels(ctx context.Context, spec ModelProbeSpec) (HarnessModelCatalog, error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return HarnessModelCatalog{}, errors.New("claude executable not found")
	}
	tmpDir, err := createIsolatedProbeDir("asterhand-claude-probe-")
	if err != nil {
		return HarnessModelCatalog{}, fmt.Errorf("create claude probe dir: %w", err)
	}
	defer removeTempDirWithRetry(tmpDir)

	args := buildClaudeModelProbeArgs()
	proc, err := a.spawnProbeProcess(spec, args, tmpDir)
	if err != nil {
		return HarnessModelCatalog{}, err
	}

	stderrBuf := newTailBuffer(4096)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, proc.Stderr())
	}()

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = proc.Kill()
		case <-stopWatch:
		}
	}()

	respCh := make(chan claudeInitProbeMsg, 1)
	go readClaudeProbeInitResponse(proc.Stdout(), respCh)

	writeErr := writeClaudeProbeInitialize(ctx, proc)
	var (
		initMsg  claudeInitProbeMsg
		waitErr  error
		hasInit  bool
	)
	if writeErr != nil {
		waitErr = writeErr
	} else {
		select {
		case <-ctx.Done():
			waitErr = ctx.Err()
		case initMsg = <-respCh:
			hasInit = true
		}
	}

	close(stopWatch)
	// When stdout hits EOF or errors before a valid success response, give the child's
	// stderr pipe a brief grace window to flush any trailing auth diagnostics before Kill closes pipes.
	if waitErr != nil || (hasInit && (initMsg.readErr != nil || initMsg.subtype == "error" || initMsg.errorText != "")) {
		select {
		case <-stderrDone:
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	killErr := proc.Kill()
	if errors.Is(killErr, ErrProcessStopUnconfirmed) {
		return HarnessModelCatalog{}, fmt.Errorf("claude probe stop unconfirmed: %w", killErr)
	}
	select {
	case <-stderrDone:
	case <-time.After(250 * time.Millisecond):
	}
	return classifyClaudeProbeInit(ctx, waitErr, hasInit, initMsg, stderrBuf)
}

func (a *ClaudeAdapter) spawnProbeProcess(spec ModelProbeSpec, args []string, workdir string) (workerProcess, error) {
	env := sanitizedWorkerEnv()
	if a.spawnAdmit != nil {
		return a.spawnAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
	}
	if a.spawn != nil {
		mp, err := a.spawn(spec.Executable, args, workdir, env)
		if err != nil {
			return nil, err
		}
		if spec.AdmitResume != nil {
			if aErr := spec.AdmitResume(mp, func() error { return nil }); aErr != nil {
				_ = mp.Kill()
				return nil, aErr
			}
		}
		return mp, nil
	}
	return defaultSpawnWorkerProcessWithAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
}

func buildClaudeModelProbeArgs() []string {
	return []string{
		"-p",
		"--verbose",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--no-chrome",
		"--strict-mcp-config",
		"--mcp-config", `{"mcpServers":{}}`,
		"--setting-sources", "user",
		"--disable-slash-commands",
		"--tools", "",
		"--settings", `{"disableAllHooks":true}`,
	}
}

type claudeInitProbeMsg struct {
	subtype           string
	errorText         string
	claudeCodeVersion string
	hasModels         bool
	models            []claudeProbeRawModel
	readErr           error
}

type claudeProbeRawModel struct {
	Value                 string   `json:"value"`
	ResolvedModel         string   `json:"resolvedModel"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
}

func writeClaudeProbeInitialize(ctx context.Context, proc workerProcess) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": "ctrl_probe_1",
		"request":    map[string]any{"subtype": "initialize"},
	})
	if err != nil {
		return err
	}
	_, err = proc.Stdin().Write(append(payload, '\n'))
	return err
}

func readClaudeProbeInitResponse(stdout io.Reader, ch chan<- claudeInitProbeMsg) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var outer struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string `json:"subtype"`
				RequestID string `json:"request_id"`
				Error     string `json:"error"`
				Body      struct {
					ClaudeCodeVersion string                 `json:"claude_code_version"`
					Models            *[]claudeProbeRawModel `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &outer) != nil || outer.Type != "control_response" {
			continue
		}
		if outer.Response.RequestID != "ctrl_probe_1" {
			continue
		}
		var models []claudeProbeRawModel
		hasModels := outer.Response.Body.Models != nil
		if hasModels {
			models = *outer.Response.Body.Models
		}
		ch <- claudeInitProbeMsg{
			subtype:           strings.TrimSpace(outer.Response.Subtype),
			errorText:         strings.TrimSpace(outer.Response.Error),
			claudeCodeVersion: strings.TrimSpace(outer.Response.Body.ClaudeCodeVersion),
			hasModels:         hasModels,
			models:            models,
		}
		return
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	ch <- claudeInitProbeMsg{readErr: err}
}

func classifyClaudeProbeInit(ctx context.Context, waitErr error, hasInit bool, msg claudeInitProbeMsg, stderrBuf *tailBuffer) (HarnessModelCatalog, error) {
	if ctx != nil && ctx.Err() != nil {
		return HarnessModelCatalog{}, ctx.Err()
	}
	stderrText := ""
	if stderrBuf != nil {
		stderrText = stderrBuf.String()
	}
	if waitErr != nil {
		if isClaudeUnauthenticatedSignal(stderrText) {
			return claudeLoginRequiredCatalog(""), nil
		}
		return HarnessModelCatalog{}, waitErr
	}
	if !hasInit {
		if isClaudeUnauthenticatedSignal(stderrText) {
			return claudeLoginRequiredCatalog(""), nil
		}
		return HarnessModelCatalog{}, errors.New("claude probe missing initialize response")
	}
	if msg.readErr != nil {
		if isClaudeUnauthenticatedSignal(stderrText) {
			return claudeLoginRequiredCatalog(""), nil
		}
		return HarnessModelCatalog{}, fmt.Errorf("claude probe failed: %w", msg.readErr)
	}
	if msg.subtype == "error" || msg.errorText != "" {
		if isClaudeUnauthenticatedSignal(msg.errorText) || isClaudeUnauthenticatedSignal(stderrText) {
			return claudeLoginRequiredCatalog(msg.claudeCodeVersion), nil
		}
		return HarnessModelCatalog{}, errors.New("claude initialize control_response error")
	}
	if msg.subtype != "success" || !msg.hasModels {
		return HarnessModelCatalog{}, errors.New("invalid claude initialize control_response")
	}
	return buildClaudeModelCatalog(msg.claudeCodeVersion, msg.models)
}

func isClaudeUnauthenticatedSignal(raw string) bool {
	lower := strings.ToLower(raw)
	for _, marker := range []string{
		"not logged in",
		"please run /login",
		"authentication_error",
		"unauthorized",
		"oauth token has expired",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func claudeLoginRequiredCatalog(version string) HarnessModelCatalog {
	return HarnessModelCatalog{
		HarnessID:       harnesses.HarnessClaudeCode,
		Version:         version,
		Status:          "login_required",
		Message:         "Claude Code is not signed in. Sign in to Claude Code natively on this machine, then retry.",
		MayBeIncomplete: true,
		Models:          []HarnessModelInfo{},
		NextStep:        "Ask the user to run `claude auth login` (or `/login` in Claude Code) on this machine, then call harnesses_models(harness_id=\"claude-code\", refresh=true).",
	}
}

func buildClaudeModelCatalog(version string, raw []claudeProbeRawModel) (HarnessModelCatalog, error) {
	limit := len(raw)
	upstreamTruncated := false
	if limit > maxModelProbeItems {
		limit = maxModelProbeItems
		upstreamTruncated = true
	}
	models := make([]HarnessModelInfo, 0, limit)
	var defModel, defSource string
	for i := 0; i < limit; i++ {
		item := raw[i]
		val := strings.TrimSpace(item.Value)
		if val == "" {
			return HarnessModelCatalog{}, errors.New("invalid claude model entry: missing value")
		}
		resolved := strings.TrimSpace(item.ResolvedModel)
		var efforts []string
		for _, e := range item.SupportedEffortLevels {
			if v := strings.ToLower(strings.TrimSpace(e)); v != "" {
				efforts = append(efforts, v)
			}
		}
		isDefaultAlias := val == "default"
		var aliases []string
		if !isDefaultAlias && resolved != "" && resolved != val {
			aliases = []string{resolved}
		}
		info := HarnessModelInfo{
			ID:                        val,
			Aliases:                   aliases,
			ResolvedModel:             resolved,
			DisplayName:               strings.TrimSpace(item.DisplayName),
			Description:               truncateModelCatalogText(item.Description, maxModelDescBytes),
			IsDefault:                 isDefaultAlias,
			IsDefaultAlias:            isDefaultAlias,
			ReasoningEffortsKnown:     item.SupportsEffort || len(efforts) > 0,
			SupportedReasoningEfforts: efforts,
		}
		models = append(models, info)
		if isDefaultAlias && defModel == "" {
			if resolved != "" {
				defModel = resolved
			} else {
				defModel = val
			}
			defSource = "native_alias"
		}
	}
	var warnings []string
	if upstreamTruncated {
		warnings = append(warnings, "Upstream Claude model list exceeded 256 entries; trailing entries were omitted.")
	}
	cat := HarnessModelCatalog{
		HarnessID:         harnesses.HarnessClaudeCode,
		Version:           version,
		Status:            "ready",
		Source:            "live_probe",
		DefaultModel:      defModel,
		DefaultModelSource: defSource,
		MayBeIncomplete:   true,
		UpstreamTruncated: upstreamTruncated,
		TotalModels:       len(raw),
		Models:            models,
		Warnings:          warnings,
		NextStep:          "\"default\" is a native inheritance sentinel, not a recommended literal model ID: omit model in workers_create to inherit Claude Code's native default, or pass a specific alias (e.g. sonnet, opus, haiku) or resolved_model when creating or overriding a worker.",
	}
	return cat, nil
}
