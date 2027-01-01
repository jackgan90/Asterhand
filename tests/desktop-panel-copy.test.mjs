import assert from "node:assert/strict";
import test from "node:test";
import {copyPanelText} from "../web/panel/desktop-panel-copy.mjs";

function dispatchCopy(doc, clipboardData) {
  const event = new Event("copy", {cancelable: true});
  event.clipboardData = clipboardData;
  doc.dispatchEvent(event);
  return event.defaultPrevented;
}

test("panel supplies only plain text during the click and leaves subsequent Ctrl+C alone", () => {
  const doc = new EventTarget();
  const writes = [];
  const transfer = {types: [], setData(kind, text) {
    this.types.push(kind);
    writes.push([kind, text]);
  }};
  doc.execCommand = command => command === "copy" && dispatchCopy(doc, transfer);
  const text = "  echo 'a | b'\n  echo '✅ 通过'";
  copyPanelText(doc, {get clipboard() { throw Error("blocked"); }}, text);
  assert.equal(dispatchCopy(doc, transfer), false);
  assert.deepEqual(writes, [["text/plain", text]]);
});

test("panel falls back to writeText when the copy command cannot deliver the payload", async () => {
  const text = "| A | B |\n|---|---|\n| 1 | 2 |";
  for (const command of [
    undefined,
    () => false,
    () => true, // Returns success without dispatching a copy event.
    () => { throw Error("denied"); },
    doc => dispatchCopy(doc, null),
    doc => dispatchCopy(doc, {types: [], setData() {}}),
    doc => dispatchCopy(doc, {setData() { throw Error("read-only"); }}),
  ]) {
    const doc = new EventTarget();
    if (command) doc.execCommand = () => command(doc);
    const writes = [];
    await copyPanelText(doc, {clipboard: {async writeText(value) { writes.push(value); }}}, text);
    assert.deepEqual(writes, [text]);
    assert.equal(dispatchCopy(doc, null), false);
  }
});

test("panel propagates failure when neither clipboard route works", async () => {
  const doc = new EventTarget();
  doc.execCommand = () => false;
  assert.throws(() => copyPanelText(doc, {}, "text"), /unavailable/);
  const nav = {clipboard: {async writeText() { throw Error("denied"); }}};
  await assert.rejects(copyPanelText(doc, nav, "text"), /denied/);
  assert.equal(dispatchCopy(doc, null), false);
});
