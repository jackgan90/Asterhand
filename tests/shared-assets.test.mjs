import assert from "node:assert/strict";
import {createHash} from "node:crypto";
import {readFile} from "node:fs/promises";
import test from "node:test";
import {newUUID, sha256Hex} from "../web/sharedassets/crypto-fallback.mjs";
import {createListReconciler} from "../web/sharedassets/list-reconciler.mjs";
import {domFixture} from "./web-fixture.mjs";

test("custom schemes without subtle or randomUUID retain draft revisions and UUID v4", async () => {
  const source = {getRandomValues: crypto.getRandomValues.bind(crypto)};
  const uuid = newUUID(source);
  assert.match(uuid, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.throws(() => newUUID({}), /crypto_unavailable/);
  for (const input of ["", "星伴😀", "a".repeat(55), "b".repeat(56), "c".repeat(64), "abc".repeat(1 << 15)]) {
    const expected = createHash("sha256").update(input).digest("hex");
    assert.equal(await sha256Hex(input, source), expected);
    assert.equal(await sha256Hex(input), expected);
  }
});

test("reconciling a keyed list preserves edits and only moves changed rows", () => {
  const {document} = domFixture();
  const root = document.createElement("div");
  const removed = [];
  const reconcile = createListReconciler(root, {
    key: item => item.id,
    create: () => document.createElement("input"),
    update: (node, item) => { node.title = item.title; },
    dispose: node => removed.push(node),
  });
  reconcile([{id: 1}, {id: 2}, {id: 3}]);
  const [a, b, c] = root.children;
  b.value = "pending";
  reconcile([{id: 3}, {id: 2, title: "updated"}, {id: 4}]);
  assert.equal(root.children[0], c);
  assert.equal(root.children[1], b);
  assert.equal(b.title, "updated");
  assert.equal(b.value, "pending");
  assert.deepEqual(removed, [a]);
  root.insertBefore = () => assert.fail("unchanged list was reordered");
  reconcile([{id: 3}, {id: 2}, {id: 4}]);
  reconcile([]);
  assert.equal(root.children.length, 0);
  assert.equal(removed.length, 4);
});

test("reordering a list keeps the active input attached, with selection and scroll intact", () => {
  const {document} = domFixture();
  const root = document.createElement("div");
  root.ownerDocument = document;
  const reconcile = createListReconciler(root, {
    key: id => id,
    create(id) {
      const row = document.createElement("div");
      row.dataset.id = id;
      row.append(document.createElement("input"));
      Object.defineProperty(row, "nextElementSibling", {
        get: () => root.children[root.children.indexOf(row) + 1] ?? null,
      });
      return row;
    },
    update() {},
  });
  reconcile([1, 2, 3, 4]);
  const editor = root.children[2].children[0];
  editor.value = "draft";
  editor.focus();
  editor.setSelectionRange(1, 3);
  root.scrollTop = 102;
  root.scrollLeft = 42;
  const insert = root.insertBefore.bind(root);
  root.insertBefore = (row, before) => {
    assert.ok(!row.contains(editor), "the browser would dispatch blur on detaching the editor");
    insert(row, before);
    root.scrollTop = root.scrollLeft = 0;
  };
  for (const order of [[3, 1, 2, 4], [4, 1, 3, 2], [5, 3, 2]]) {
    reconcile(order);
    assert.deepEqual(root.children.map(row => row.dataset.id), order);
    assert.equal(document.activeElement, editor);
    assert.equal(root.children[order.indexOf(3)].children[0], editor);
    assert.deepEqual([editor.value, editor.selectionStart, editor.selectionEnd], ["draft", 1, 3]);
    assert.deepEqual([root.scrollTop, root.scrollLeft], [102, 42]);
  }
});

test("browser and capture share the frost background, with only local SVG URLs in base CSS", async () => {
  const read = path => readFile(new URL(path, import.meta.url), "utf8");
  const capture = "../internal/quickinput/assets/capture";
  assert.match(await read("../web/sharedassets/tokens.css"), /\[data-theme="frost"\]\s*{[^}]*--bg:\s*#f1f7ff/);
  for (const [page, stylesheet] of [["../web/index.html", "../web/style.css"], [capture + ".html", capture + ".css"]]) {
    assert.match(await read(page), /href="[^"]*sharedassets\/tokens\.css"/);
    const css = await read(stylesheet);
    assert.doesNotMatch(css, /--bg\s*:|data:image\/svg\+xml/);
    assert.match(css, /background:\s*var\(--bg\)/);
  }
  assert.match(await read("../web/style.css"), /url\("\.\/icons\/chevron\.svg"\)/);
  assert.match(await read("../web/icons/chevron.svg"), /^<svg /);
});
