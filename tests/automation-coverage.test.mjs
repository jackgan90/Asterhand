import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile,readdir,access} from 'node:fs/promises';
const root=new URL('../',import.meta.url);
const text=p=>readFile(new URL(p,root),'utf8');
const manifest=JSON.parse(await text('contracts/automation-coverage.json'));

test('every UI endpoint and closed native action has an explicit coverage classification',async()=>{
  const known=new Set([...manifest.groups.map(g=>g.id),...Object.keys(manifest.exceptions)]);
  const endpoints=new Set();
  const methodRoutes=new Set();
  const normalizePath=raw=>raw.replace(/\?.*$/,'').replace(/\$\{[^}]+\}/g,'{id}');
  for(const file of await readdir(new URL('web/',root))){
    if(!/\.(mjs|js)$/.test(file))continue;
    const src=await text('web/'+file);
    for(const match of src.matchAll(/\b(api|post|patch|del)\(\s*(['"`])(\/api\/roles[^'"`]*)\2/g)){
      const fn=match[1],path=normalizePath(match[3]);
      const method=fn==='post'?'POST':fn==='patch'?'PATCH':fn==='del'?'DELETE':'GET';
      methodRoutes.add(`${method} ${path}`);
    }
    for(const match of src.matchAll(/['"`](\/api\/[a-zA-Z0-9_\/-]+)/g)){
      if(!match[1].startsWith('/api/roles'))endpoints.add(match[1]);
    }
  }
  const actual=[...endpoints,...methodRoutes].sort();
  assert.deepEqual(actual,Object.keys(manifest.web_endpoints).sort(),'Update the coverage map and prove equivalent CLI/MCP behavior for new UI operations.');
  for(const classification of Object.values(manifest.web_endpoints))assert.ok(known.has(classification));
  for(const [file,mapping] of Object.entries(manifest.native_actions)){
    const source=await text(file);
    const registryMatch=source.match(/var\s+actionRegistry\s*=\s*map\[string\]ActionMeta\{([\s\S]*?)\n\}/);
    const actions=registryMatch
      ? new Set([...registryMatch[1].matchAll(/\n\t"([^"]+)":\s*\{/g)].map(m=>m[1]))
      : new Set([...source.matchAll(/case ((?:"[^"\n]+"\s*,?\s*)+):/g)].flatMap(m=>[...m[1].matchAll(/"([^"]+)"/g)].map(x=>x[1])));
    assert.deepEqual([...actions].sort(),Object.keys(mapping).sort(),file);
    for(const classification of Object.values(mapping))assert.ok(known.has(classification));
  }
  for(const group of manifest.groups){
    assert.ok(group.ui&&group.operations.length&&group.tests.length,group.id);
    for(const file of group.tests)await access(new URL(file,root));
  }
});

test('group management is human-only and peer reads retain node automation', () => {
  const groups = Object.entries(manifest.web_endpoints).filter(([path]) => path.startsWith('/api/group'));
  assert.equal(groups.length, 9);
  for (const [path, classification] of groups) assert.equal(classification, 'human', path);
  assert.equal(manifest.web_endpoints['/api/peers'], 'node');
});

test('private platform bridge reuses existing public operations and preserves human approval', async () => {
  const plugin = JSON.parse(await text('internal/executor/workspaceplugin/openclaw.plugin.json'));
  const operationNames = new Set(manifest.groups.flatMap(group => group.operations));
  assert.equal(plugin.contracts.tools.length,26);
  assert.ok(plugin.contracts.tools.includes('materialize_attachment'));
  assert.ok(plugin.contracts.tools.includes('node_chat_send') && operationNames.has('node_chat_send'));
  for (const op of ['local_command_run','coding_worker_create','coding_worker_send','coding_worker_wait']) {
    assert.ok(plugin.contracts.tools.includes(op));
    assert.ok(!operationNames.has(op), op);
  }
  assert.ok(!plugin.contracts.tools.some(op => /node_task_|approve|resolve|settings|pair$|group/.test(op)));
  assert.match(await text('docs/automation/coverage.md'), /持续会话.*平台桥/);
});
