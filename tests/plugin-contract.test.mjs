import assert from "node:assert/strict";
import { test } from "node:test";
import plugin from "../plugins/asterhand-tools/index.js";

test("only diagnostic probes can register a supervisor tool", () => {
  const registered = [];
  const api = {
    registerTool(tool, options) {
      registered.push(tool.name);
      assert.equal(options.workspaceAccess, false);
      assert.equal(tool.parameters.additionalProperties, false);
    },
  };
  process.env.ASTERHAND_MODE = "probe";
  plugin.register(api);
  assert.deepEqual(registered, ["asterhand_probe"]);
  for (const mode of ["unknown", "execute", "route"]) {
    process.env.ASTERHAND_MODE = mode;
    assert.throws(() => plugin.register(api), /Unsupported/);
  }
  assert.deepEqual(registered, ["asterhand_probe"]);
});

test("tool callback uses supervisor credentials and preserves call identity", async () => {
  process.env.ASTERHAND_MODE = "probe";
  process.env.ASTERHAND_CALLBACK = "http://127.0.0.1:17432/internal/tool";
  process.env.ASTERHAND_TOOL_TOKEN = "synthetic-token";
  let tool;
  plugin.register({
    registerTool(t) {
      if (t.name === "asterhand_probe") tool = t;
    },
  });
  const originalFetch = globalThis.fetch;
  try {
    globalThis.fetch = async (url, request) => {
      assert.equal(url, process.env.ASTERHAND_CALLBACK);
      assert.equal(request.headers.Authorization, "Bearer synthetic-token");
      assert.deepEqual(JSON.parse(request.body), {
        operation_id: "call-1",
        tool: "asterhand_probe",
        arguments: {},
      });
      return { ok: true, json: async () => ({ status: "ready" }) };
    };
    assert.deepEqual(
      (
        await tool.execute("call-1", {})
      ).details,
      { status: "ready" },
    );
    globalThis.fetch = async () => ({
      ok: false,
      json: async () => ({ error: "rejected" }),
    });
    await assert.rejects(tool.execute("call-2", {}), /rejected/);
    delete process.env.ASTERHAND_TOOL_TOKEN;
    await assert.rejects(tool.execute("call-3", {}), /supervisor/);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
