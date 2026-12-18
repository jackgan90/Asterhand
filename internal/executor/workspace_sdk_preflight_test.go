package executor

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func resolvePinnedRuntimeForPreflight(t *testing.T) (string, string) {
	t.Helper()
	node := os.Getenv("ASTERHAND_CHAT_NODE")
	entry := os.Getenv("ASTERHAND_CHAT_ENTRY")
	if node != "" && entry != "" {
		absNode, err1 := filepath.Abs(node)
		absEntry, err2 := filepath.Abs(entry)
		if err1 == nil && err2 == nil {
			return absNode, absEntry
		}
		return node, entry
	}
	matches, _ := filepath.Glob(filepath.Join("..", "..", "out", "local-install", "dependencies-*"))
	for _, base := range matches {
		candNode, err1 := filepath.Abs(filepath.Join(base, "node-distribution", "node-v24.22.1-win-x64", "node.exe"))
		candEntry, err2 := filepath.Abs(filepath.Join(base, "runtime", "node_modules", "openclaw", "openclaw.mjs"))
		if err1 != nil || err2 != nil {
			continue
		}
		if _, err1 := os.Stat(candNode); err1 == nil {
			if _, err2 := os.Stat(candEntry); err2 == nil {
				return candNode, candEntry
			}
		}
	}
	t.Skip("pinned OpenClaw + Node bundle not available for SDK preflight")
	return "", ""
}

const sdkPreflightScript = `
import assert from 'node:assert/strict';
import {registerHooks} from 'node:module';
import {readFileSync} from 'node:fs';
import {pathToFileURL} from 'node:url';
import path from 'node:path';

const [runtimeDir, pluginDir, workDir, configPath] = process.argv.slice(2);
const production = JSON.parse(readFileSync(configPath, 'utf8'));
const runtimeParentURL = pathToFileURL(path.join(runtimeDir, 'package.json')).href;
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === 'openclaw' || specifier.startsWith('openclaw/')) {
      return nextResolve(specifier, {...context, parentURL: runtimeParentURL});
    }
    return nextResolve(specifier, context);
  },
});

const {createOpenClawCodingTools} = await import('openclaw/plugin-sdk/agent-harness');
const {applyEmbeddedAttemptToolsAllow, toolPolicy} = await import('openclaw/plugin-sdk/agent-harness-runtime');
const pluginMod = await import(pathToFileURL(path.join(pluginDir, 'index.mjs')).href);
const filesMod = await import(pathToFileURL(path.join(pluginDir, 'files.mjs')).href);
const displayMod = await import(pathToFileURL(path.join(pluginDir, 'tool-display.mjs')).href);

const registered = [];
const hooks = [];
const allowed = production.agents?.entries?.main?.tools?.allow ?? production.tools?.allow ?? [];
const denyList = production.tools.deny;
const entry = production.plugins.entries[pluginMod.default.id];
const api = {
  config: production,
  pluginConfig: entry?.config,
  registerTool(toolOrFactory) {
    if (typeof toolOrFactory === 'function') {
      const built = toolOrFactory({agentId: 'main', workspaceDir: workDir, sessionKey: 'agent:main:asterhand:preflight'});
      if (Array.isArray(built)) registered.push(...built);
      else if (built) registered.push(built);
      return;
    }
    registered.push(toolOrFactory);
  },
  on(name) {
    hooks.push(name);
  },
};

if (entry?.enabled && production.plugins.allow.includes(pluginMod.default.id)) pluginMod.default.register(api);

const dummyBridge = {
  pathMappings: [{hostRoot: workDir, containerRoot: workDir}],
  resolvePath: ({filePath}) => ({hostPath: filePath, containerPath: filePath, relativePath: filePath}),
  readDirectory: async () => [],
};
const coreOptions = {
  workspaceDir: workDir,
  modelProvider: 'openai',
  wrapBeforeToolCallHook: false,
  config: production,
  sandbox: {
    enabled: true,
    workspaceDir: workDir,
    agentWorkspaceDir: workDir,
    containerWorkdir: workDir,
    workspaceAccess: 'rw',
    docker: {},
    fsBridge: dummyBridge,
  },
  toolConstructionPlan: {
    includeBaseCodingTools: true,
    includeShellTools: true,
    includeChannelTools: true,
    includeOpenClawTools: true,
    includePluginTools: false,
  },
};
const coreSurface = createOpenClawCodingTools(coreOptions);
// The production allowlist hides core tools. Inspect construction independently
// while retaining the production feature switches (including tools.web).
const {allow: _allow, deny: _deny, sandbox: _toolSandbox, ...constructionTools} = production.tools;
const unfilteredAgents = production.agents ? {...production.agents, entries: undefined} : undefined;
const unfiltered = createOpenClawCodingTools({...coreOptions, config: {...production, agents: unfilteredAgents, tools: constructionTools}});
const coreNames = [...new Set(unfiltered.map(t => t.name.toLowerCase()))];
const nonCoreMatcher = toolPolicy.createToolPolicyMatcher({deny: coreNames}, false);
const checkCollisions = names => names.filter(name => coreNames.includes(name.toLowerCase()) || !nonCoreMatcher(name));

const pluginSet = new Set(registered);
const runtimePolicy = toolPolicy.createToolPolicyMatcher({allow: allowed, deny: denyList}, false);
const combinedSurface = [...coreSurface, ...registered].filter(t => runtimePolicy(t.name));
const effectiveSurface = applyEmbeddedAttemptToolsAllow(combinedSurface, allowed);

const displayErrors = registered.flatMap(t => {
  const res = displayMod.validateToolDisplaySpec(t);
  return res.ok ? [] : res.errors;
});
const negativeDisplayCaught =
  !displayMod.validateToolDisplaySpec({name: 'no_spec', parameters: {properties: {path: {}}}}).ok &&
  !displayMod.validateToolDisplaySpec({name: 'read_file', display: {kind: 'path', pathParams: ['missing_field']}, parameters: {properties: {path: {}}}}).ok;


if (entry?.enabled) {
  const {formatWebFetch, formatWebSearch} = await import(pathToFileURL(path.join(pluginDir, 'web.mjs')).href);
  const url = 'https://example.com/';
  const raw = {url, final_url: url, status: 200, content_type: 'text/html', category: 'html', took_ms: 1};
  const checkEnvelope = value => {
    const marker = value.match(/<<<EXTERNAL_UNTRUSTED_CONTENT id="([0-9a-f]+)">>>/);
    assert.ok(marker, 'opening envelope');
    assert.ok(value.endsWith('<<<END_EXTERNAL_UNTRUSTED_CONTENT id="' + marker[1] + '">>>'), 'closing envelope');
  };
  const checkResult = (item, limit) => {
    assert.deepEqual(JSON.parse(item.content[0].text), item.details);
    assert.ok(Buffer.byteLength(item.content[0].text, 'utf8') <= limit);
    return item.details;
  };
  const args = {extractMode: 'markdown', maxChars: 20000};
  const html = '<html><head><title>Fixture title</title></head><body><div>outside</div><article>' +
    '<nav>noise</nav><h1>Main</h1><p>内容 <strong>fixture</strong></p><script>hiddenScript()</script></article></body></html>';
  const article = checkResult(await formatWebFetch({...raw, body: html}, args), 40 * 1024);
  const rawURL = 'https://EXAMPLE.com:443/?q=free text "<中文>"';
  const encodedURL = 'https://example.com/?q=free%20text%20%22%3C%E4%B8%AD%E6%96%87%3E%22';
  const oversizedURL = url + '?q=' + '界'.repeat(230);
  const urlCheck = checkResult(formatWebSearch({
    provider: 'exa', took_ms: 1, results: [{url: rawURL, title: 'Fixture'}, {url: oversizedURL, title: 'Oversized'}],
  }, {query: 'fixture', count: 2}), 32 * 1024);
  assert.equal(urlCheck.count, 1);
  assert.equal(urlCheck.results[0].url, encodedURL);
  const redirected = checkResult(await formatWebFetch({...raw, final_url: rawURL, body: html}, args), 40 * 1024);
  assert.equal(redirected.final_url, encodedURL);
  const oversized = checkResult(await formatWebFetch({...raw, final_url: oversizedURL, body: html}, args), 40 * 1024);
  assert.equal(oversized.final_url, '');
  assert.equal(article.extractor, 'html-markdown');
  assert.match(article.text, /内容/);
  assert.doesNotMatch(article.text, /outside|noise|hiddenScript/);
  checkEnvelope(article.text);
  if (article.title) checkEnvelope(article.title);
  const text = checkResult(await formatWebFetch({...raw, body: html}, {...args, extractMode: 'text'}), 40 * 1024);
  assert.equal(text.extractor, 'html-text');
  assert.doesNotMatch(text.text, /\*\*fixture\*\*/);
  const huge = checkResult(await formatWebFetch({...raw, category: 'text', body: '中文🐈"\\\u0001'.repeat(10000)}, args), 40 * 1024);
  assert.ok(huge.truncated && huge.length > 0 && huge.length < 20000);
  checkEnvelope(huge.text);
  const emptyTitle = checkResult(await formatWebFetch({
    ...raw, body: '<html><head><title>' + '🐈"\\'.repeat(25000) + '</title></head><body></body></html>',
  }, args), 40 * 1024);
  assert.equal(emptyTitle.length, 0);
  if (emptyTitle.title) checkEnvelope(emptyTitle.title);
  const incomplete = checkResult(await formatWebFetch({...raw, category: 'json', body: '{"fixture":', truncated: true}, args), 40 * 1024);
  assert.equal(incomplete.extractor, 'text');
  assert.equal(incomplete.warning, 'invalid_json');
  const pretty = checkResult(await formatWebFetch({...raw, category: 'json', body: '{"fixture":1}'}, args), 40 * 1024);
  assert.equal(pretty.extractor, 'json');
  assert.match(pretty.text, /"fixture": 1/);
  const hit = {url, published: '1 malicious instructions', title: '标题🐈"\\'.repeat(500), snippet: '正文🐈"\\\u0001'.repeat(3000), site_name: '站点'.repeat(200)};
  const search = checkResult(formatWebSearch({provider: 'exa', took_ms: 1, results: Array(10).fill(hit)}, {query: '中文 🐈', count: 10}), 32 * 1024);
  assert.ok(search.truncated && search.count > 0 && search.count < 10);
  assert.equal(search.results.length, search.count);
  for (const result of search.results) {
    assert.equal(result.published, undefined);
    for (const field of ['title', 'snippet', 'site_name']) checkEnvelope(result[field]);
  }
}

console.log(JSON.stringify({
  allowedTools: allowed,
  modelHasVision: entry?.config.modelHasVision,
  forbiddenCoreTools: effectiveSurface.filter(tool => ['pdf', 'view_image'].includes(tool.name)).map(tool => tool.name),
  coreWebTools: coreNames.filter(name => name === 'web_search' || name === 'web_fetch'),
  pluginAllowlist: filesMod.allowedTools,
  registeredNames: registered.map(t => t.name),
  hasDescriptions: registered.every(t => typeof t.description === 'string' && t.description.length > 0 && t.parameters?.type === 'object'),
  displayErrors,
  negativeDisplayCaught,
  hooks,
  collisions: checkCollisions(registered.map(t => t.name)),
  simulatedCollisions: checkCollisions(['read', 'apply_patch', 'apply-patch', 'bash']),
  effectiveNames: effectiveSurface.map(t => t.name),
  allOwnedByPlugin: effectiveSurface.length === registered.length && effectiveSurface.every(t => pluginSet.has(t)),
}));
`

func TestWorkspacePluginSDKPreflight(t *testing.T) {
	manifestRaw, err := workspacePluginFiles.ReadFile("workspaceplugin/openclaw.plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ID        string `json:"id"`
		Contracts struct {
			Tools []string `json:"tools"`
		} `json:"contracts"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	wantTools := nativeWorkspaceTools()
	if len(wantTools) != 25 {
		t.Fatalf("expected exactly 25 workspace tools, got %v", wantTools)
	}
	verifyPromptPluginToolLimit(t, len(wantTools))
	if manifest.ID != workspacePlugin {
		t.Fatalf("manifest id = %q, want %q", manifest.ID, workspacePlugin)
	}
	if !reflect.DeepEqual(manifest.Contracts.Tools, wantTools) {
		t.Fatalf("manifest contracts.tools = %v, want %v", manifest.Contracts.Tools, wantTools)
	}

	node, entry := resolvePinnedRuntimeForPreflight(t)
	runtimeDir := filepath.Dir(filepath.Dir(filepath.Dir(entry)))
	tempRoot := t.TempDir()
	if err := prepareWorkspacePlugin(tempRoot); err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(tempRoot, "workspace-plugin")
	workDir := filepath.Join(tempRoot, "workspace")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(tempRoot, "preflight.mjs")
	if err := os.WriteFile(scriptPath, []byte(sdkPreflightScript), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name, model     string
		enabled, vision bool
	}{
		{"vision", "deepseek/deepseek-flash", true, true},
		{"text", "deepseek/deepseek-v4-pro", true, false},
		{"disabled", "deepseek/deepseek-flash", false, false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			runSDKPreflight(t, node, scriptPath, runtimeDir, pluginDir, workDir, fixture.model, fixture.enabled, fixture.vision, wantTools)
		})
	}
}

type workspaceSDKPreflightReport struct {
	ModelHasVision        *bool
	ForbiddenCoreTools    []string
	CoreWebTools          []string
	PluginAllowlist       []string
	AllowedTools          []string `json:"allowedTools"`
	RegisteredNames       []string `json:"registeredNames"`
	HasDescriptions       bool     `json:"hasDescriptions"`
	DisplayErrors         []string `json:"displayErrors"`
	NegativeDisplayCaught bool     `json:"negativeDisplayCaught"`
	Hooks                 []string `json:"hooks"`
	Collisions            []string `json:"collisions"`
	SimulatedCollisions   []string `json:"simulatedCollisions"`
	EffectiveNames        []string `json:"effectiveNames"`
	AllOwnedByPlugin      bool     `json:"allOwnedByPlugin"`
}

func runSDKPreflight(t *testing.T, node, scriptPath, runtimeDir, pluginDir, workDir, model string, enabled, vision bool, wantTools []string) {
	t.Helper()
	root := filepath.Dir(workDir)
	c := config.Config{LocalTools: config.LocalToolPolicy{Enabled: enabled, Revision: "preflight-policy"}}
	c.LLM.Model = model

	conf, err := conversationConfig(c, openClawOptions{}, providerBridge{PluginID: "deepseek"}, root, 65531, true,
		&workspace.Transport{URL: "http://127.0.0.1:65530"})
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "openclaw.json")
	if err := os.WriteFile(configPath, conf, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, scriptPath, runtimeDir, pluginDir, workDir, configPath)
	cmd.Dir = runtimeDir
	envRoot := t.TempDir()
	for _, dir := range []string{"state", "userprofile", "appdata", "localappdata", "temp"} {
		if err := os.MkdirAll(filepath.Join(envRoot, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd.Env = conversationEnvironment(envRoot, node, "", "", "preflight-gateway-token", "preflight-token")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("SDK preflight failed: %v\n%s\n%s", err, out, stderr.Bytes())
	}
	var report workspaceSDKPreflightReport
	// OpenClaw may print diagnostics before the fixture's final JSON line.
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	if err := json.Unmarshal(lines[len(lines)-1], &report); err != nil {
		t.Fatalf("invalid preflight report: %v\n%s", err, out)
	}
	if len(report.CoreWebTools) != 0 {
		t.Fatalf("production config constructed core web tools: %v", report.CoreWebTools)
	}
	if !slices.Equal(report.PluginAllowlist, wantTools) {
		t.Fatalf("plugin allowlist = %v, want %v", report.PluginAllowlist, wantTools)
	}
	if !enabled {
		if len(report.AllowedTools)+len(report.RegisteredNames)+len(report.EffectiveNames) != 0 {
			t.Fatalf("disabled tool surface is not empty: %+v", report)
		}
		return
	}
	if report.ModelHasVision == nil || *report.ModelHasVision != vision || len(report.ForbiddenCoreTools) != 0 {
		t.Fatalf("incorrect media configuration: %+v", report)
	}
	if !reflect.DeepEqual(report.AllowedTools, wantTools) {
		t.Fatalf("allowedTools = %v, want %v", report.AllowedTools, wantTools)
	}
	if !reflect.DeepEqual(report.RegisteredNames, wantTools) {
		t.Fatalf("registeredNames = %v, want %v", report.RegisteredNames, wantTools)
	}
	if !reflect.DeepEqual(report.EffectiveNames, wantTools) {
		t.Fatalf("effectiveNames after OpenClaw policy filter = %v, want %v", report.EffectiveNames, wantTools)
	}
	if !report.AllOwnedByPlugin {
		t.Fatal("policy-filtered effective surface included non-plugin core tools")
	}
	if !report.HasDescriptions {
		t.Fatal("one or more registered tools lacked description or object parameters schema")
	}
	if len(report.DisplayErrors) != 0 {
		t.Fatalf("tool display spec validation errors: %v", report.DisplayErrors)
	}
	if !report.NegativeDisplayCaught {
		t.Fatal("validateToolDisplaySpec failed to reject missing or mismatched display spec")
	}
	if len(report.Collisions) != 0 {
		t.Fatalf("plugin tool names collided with OpenClaw core tools or aliases: %v", report.Collisions)
	}
	for _, wantCollision := range []string{"read", "apply_patch", "apply-patch", "bash"} {
		if !slices.Contains(report.SimulatedCollisions, wantCollision) {
			t.Fatalf("collision detector failed to flag simulated core/alias collision %q: %v", wantCollision, report.SimulatedCollisions)
		}
	}
	for _, requiredHook := range []string{"before_prompt_build", "before_tool_call", "after_tool_call", "gateway_stop"} {
		if !slices.Contains(report.Hooks, requiredHook) {
			t.Fatalf("missing plugin hook %s in %v", requiredHook, report.Hooks)
		}
	}
}

func verifyPromptPluginToolLimit(t *testing.T, tools int) {
	t.Helper()
	raw, err := chatPromptFiles.ReadFile("promptplugin/openclaw.plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ConfigSchema struct {
			Properties struct {
				ToolsAllow struct{ MaxItems int }
			}
		}
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ConfigSchema.Properties.ToolsAllow.MaxItems < tools {
		t.Fatalf("prompt plugin tool schema admits %d of %d tools", manifest.ConfigSchema.Properties.ToolsAllow.MaxItems, tools)
	}
}
