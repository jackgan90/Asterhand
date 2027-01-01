import test from "node:test";
import assert from "node:assert/strict";

function installMiniDOM() {
  class FakeElement {
    constructor(tag) {
      this.tagName = tag.toUpperCase();
      this.className = "";
      this.dataset = {};
      this.children = [];
      this._text = "";
    }
    set textContent(v) {
      this._text = String(v ?? "");
      this.children = [];
    }
    get textContent() {
      if (this.children.length) return this.children.map(c => c.textContent).join("");
      return this._text;
    }
    append(...nodes) {
      for (const n of nodes) {
        if (n !== null && n !== undefined) this.children.push(n);
      }
    }
  }
  globalThis.document = {
    createElement: tag => new FakeElement(tag),
    querySelector: () => null,
    documentElement: {lang: "zh-CN"},
  };
}

test("workers-context renders all five persistent states cleanly in zh-CN and en-US without raw body", async () => {
  installMiniDOM();
  const {setLocale} = await import("../web/sharedweb/i18n.mjs");
  const {contextBadgeNode, contextMetaNode, contextSnapshotSignature} = await import("../web/sharedweb/workers-context.mjs");

  const cases = [
    {status: "pending", zh: "上下文已冻结 · 待投递", en: "Context frozen · pending", tone: undefined},
    {status: "dispatched", zh: "上下文投递确认中", en: "Context delivery confirming", tone: "warn"},
    {status: "delivered", zh: "已共享上下文 · codex", en: "Shared context · codex", tone: "ok"},
    {status: "delivery_uncertain", zh: "上下文交付待核对", en: "Context delivery uncertain", tone: "warn"},
    {status: "expired", zh: "上下文快照已过期", en: "Context snapshot expired", tone: "error"},
  ];

  for (const locale of ["zh-CN", "en-US"]) {
    setLocale(locale);
    for (const tc of cases) {
      const snap = {
        snapshot_id: "snap_1",
        status: tc.status,
        source_harness: "codex",
        source_windows: 2,
        turns_included: 5,
        byte_len: tc.status === "expired" ? 0 : 12288,
        body_purged: tc.status === "expired" || tc.status === "delivery_uncertain",
        truncated: true,
        source_turns_expired: true,
        warnings: ["codex_encrypted_notes_omitted", "worker_secret_turns_omitted"],
        body: "RAW_SECRET_BODY_MUST_NEVER_RENDER",
      };
      const badge = contextBadgeNode(snap);
      assert.ok(badge, `expected badge for ${tc.status}`);
      assert.equal(badge.textContent, locale === "zh-CN" ? tc.zh : tc.en);
      assert.equal(badge.dataset.contextStatus, tc.status);
      assert.equal(badge.dataset.tone, tc.tone);

      const meta = contextMetaNode(snap);
      assert.ok(meta, `expected meta summary for ${tc.status}`);
      assert.doesNotMatch(meta.textContent, /RAW_SECRET_BODY_MUST_NEVER_RENDER/);
      assert.match(meta.textContent, locale === "zh-CN" ? /未包含 Codex 远端加密笔记/ : /Codex remote encrypted history notes were omitted/);
      assert.match(meta.textContent, locale === "zh-CN" ? /已跳过包含敏感输入的源轮次/ : /Source turns containing secret inputs were omitted/);
      if (tc.status === "delivery_uncertain") {
        assert.match(meta.textContent, locale === "zh-CN" ? /无共享新会话/ : /fresh session without shared context/);
      }
    }
  }

  // Signature must change when status transitions pending -> delivered.
  const sigA = contextSnapshotSignature({snapshot_id: "s1", status: "pending", byte_len: 4096});
  const sigB = contextSnapshotSignature({snapshot_id: "s1", status: "delivered", byte_len: 4096});
  assert.notEqual(sigA, sigB);
});
